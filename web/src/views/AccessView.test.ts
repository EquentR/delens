import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { errorReply, mockApi, type MockReply, type MockHandler } from '../test/mockApi'
import AccessView from './AccessView.vue'

const KEYS = 'GET /api/api-keys'
const UPS = 'GET /api/upstreams'

const keyList = {
  body: {
    api_keys: [
      { id: 1, name: '生产', status: 'active', created_by: 1, created_at: '2026-11-28T08:00:00Z', disabled_at: null },
    ],
  },
}
const upstreamList = {
  body: {
    upstreams: [
      { protocol: 'systemone', base_url: 'https://s1.example.test', timeout_ms: 8000, has_credential: true, source: 'db', env_overridden: false },
      { protocol: 'decisions', base_url: '', timeout_ms: 0, has_credential: false, source: 'none', env_overridden: false },
    ],
  },
}

let wrapper: VueWrapper | undefined

async function mountAccess(routesMap: Record<string, MockReply | MockHandler>) {
  const api = mockApi(routesMap)
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({ history: createMemoryHistory(), routes })
  wrapper = mount(AccessView, { global: { plugins: [pinia, router] }, attachTo: document.body })
  await flushPromises()
  return api
}

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('接入页：API Key', () => {
  it('加载并展示密钥列表（不含明文）', async () => {
    await mountAccess({ [KEYS]: keyList, [UPS]: upstreamList })
    expect(wrapper!.get('[data-testid="key-row-1"]').text()).toContain('生产')
    expect(wrapper!.get('[data-testid="key-row-1"]').text()).toContain('可用')
  })

  it('签发后单次展示明文，关闭后消失', async () => {
    const plaintext = 'dlns-' + 'A'.repeat(43)
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/api-keys': { status: 201, body: { id: 2, name: '新密钥', key: plaintext, created_at: '2026-11-28T09:00:00Z' } },
    })

    await wrapper!.get('[data-testid="create-key-form"] input').setValue('新密钥')
    await wrapper!.get('[data-testid="create-key-form"]').trigger('submit')
    await flushPromises()

    expect(api.count('POST /api/api-keys')).toBe(1)
    const issued = wrapper!.get('[data-testid="issued-key"]')
    expect(issued.text()).toContain(plaintext)
    expect(issued.text()).toContain('仅此一次')

    const call = api.calls.find((c) => c.method === 'POST')!
    expect(call.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(call.body).toEqual({ name: '新密钥' })
  })

  it('禁用密钥后刷新列表', async () => {
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/api-keys/1/disable': { body: { api_key: { id: 1, status: 'disabled' } } },
    })
    await wrapper!.get('[data-testid="disable-key-1"]').trigger('click')
    await flushPromises()
    expect(api.count('POST /api/api-keys/1/disable')).toBe(1)
  })

  it('签发失败显示服务端中文错误', async () => {
    await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/api-keys': errorReply(500, 'internal_error', '服务内部错误'),
    })
    await wrapper!.get('[data-testid="create-key-form"] input').setValue('x')
    await wrapper!.get('[data-testid="create-key-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper!.get('[role="alert"]').text()).toContain('服务内部错误')
  })
})

describe('接入页：上游配置', () => {
  it('展示协议、来源与凭证状态（脱敏）', async () => {
    await mountAccess({ [KEYS]: keyList, [UPS]: upstreamList })
    const s1 = wrapper!.get('[data-testid="upstream-systemone"]')
    expect(s1.text()).toContain('System One')
    expect(s1.text()).toContain('数据库')
    expect(s1.text()).toContain('已配置凭证')
    expect(s1.text()).not.toContain('secret')
  })

  it('保存上游配置带 CSRF 头，凭证留空不提交该字段', async () => {
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'PUT /api/upstreams/decisions': { body: { protocol: 'decisions', saved: true } },
    })
    const form = wrapper!.get('[data-testid="upstream-decisions"]')
    await form.get('input[type="text"]').setValue('https://d.example.test')
    await form.get('input[type="number"]').setValue(6000)
    await form.get('form').trigger('submit')
    await flushPromises()

    expect(api.count('PUT /api/upstreams/decisions')).toBe(1)
    const call = api.calls.find((c) => c.method === 'PUT')!
    expect(call.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(call.body).toEqual({ base_url: 'https://d.example.test', timeout_ms: 6000, default_model: '' })
  })

  it('勾选清除凭证时提交空字符串', async () => {
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'PUT /api/upstreams/systemone': { body: { saved: true } },
    })
    const form = wrapper!.get('[data-testid="upstream-systemone"]')
    await form.get('input[type="checkbox"]').setValue(true)
    await form.get('form').trigger('submit')
    await flushPromises()
    const call = api.calls.find((c) => c.method === 'PUT')!
    expect((call.body as { credential?: string }).credential).toBe('')
  })

  it('连接测试展示脱敏结果', async () => {
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/upstreams/systemone/test': { body: { test: { outcome: 'reachable', status: 401, message: '上游可达' } } },
    })
    const card = wrapper!.get('[data-testid="upstream-systemone"]')
    const buttons = card.findAll('button').filter((b) => b.text().includes('连接测试'))
    await buttons[0]!.trigger('click')
    await flushPromises()
    expect(api.count('POST /api/upstreams/systemone/test')).toBe(1)
    expect(wrapper!.get('[data-testid="test-result-systemone"]').text()).toContain('可达')
  })
})
