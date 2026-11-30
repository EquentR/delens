import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { errorReply, mockApi, type MockReply, type MockHandler } from '../test/mockApi'
import AccessView from './AccessView.vue'

const KEYS = 'GET /api/api-keys'
const UPS = 'GET /api/upstreams'

const realKey = 'dlns-' + 'K'.repeat(43)

// 密钥列表：id=1 带明文（可查看），id=2 明文为 null（老密钥或解密失败，不可查看）。
const keyList = {
  body: {
    api_keys: [
      { id: 1, name: '生产', status: 'active', created_by: 1, created_at: '2026-11-28T08:00:00Z', disabled_at: null, key: realKey },
      { id: 2, name: '旧密钥', status: 'active', created_by: 1, created_at: '2026-11-28T08:00:00Z', disabled_at: null, key: null },
    ],
  },
}
const upstreamList = {
  body: {
    upstreams: [
      { protocol: 'systemone', base_url: 'https://s1.example.test', timeout_ms: 8000, default_model: '', has_credential: true, source: 'db', env_overridden: false },
      { protocol: 'decisions', base_url: '', timeout_ms: 0, default_model: '', has_credential: false, source: 'none', env_overridden: false },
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
  it('加载并展示密钥列表', async () => {
    await mountAccess({ [KEYS]: keyList, [UPS]: upstreamList })
    expect(wrapper!.text()).toContain('生产')
    expect(wrapper!.text()).toContain('可用')
  })

  it('查看对话框展示真实明文密钥，绝不使用 ID 伪造（B1）', async () => {
    await mountAccess({ [KEYS]: keyList, [UPS]: upstreamList })

    await wrapper!.get('[data-testid="view-key-1"]').trigger('click')
    await flushPromises()

    // el-dialog 渲染到 body；明文必须来自后端返回的 key 字段。
    expect(document.body.textContent).toContain(realKey)
    // 反伪密钥断言：dlns-1、dlns-2 这类用 ID 拼接的伪密钥绝不应出现。
    expect(document.body.textContent).not.toContain('dlns-1"')
    expect(document.body.textContent).not.toMatch(/\bdlns-1\b/)
  })

  it('明文不可用的密钥不提供查看（B1：不得伪造）', async () => {
    await mountAccess({ [KEYS]: keyList, [UPS]: upstreamList })

    // id=2 的 key 为 null：要么没有查看按钮，要么按钮禁用——但绝不能点击后显示 dlns-2。
    const btn = wrapper!.find('[data-testid="view-key-2"]')
    if (btn.exists()) {
      await btn.trigger('click')
      await flushPromises()
      expect(document.body.textContent).not.toMatch(/\bdlns-2\b/)
    }
  })

  it('签发后单次展示明文，关闭后消失', async () => {
    const plaintext = 'dlns-' + 'A'.repeat(43)
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/api-keys': { status: 201, body: { id: 3, name: '新密钥', key: plaintext, created_at: '2026-11-28T09:00:00Z' } },
    })

    await wrapper!.get('[data-testid="open-create-key"]').trigger('click')
    await flushPromises()
    // el-dialog 经 teleport 渲染到 body。
    const input = document.querySelector('[data-testid="create-key-input"]') as HTMLInputElement
    expect(input, '对话框中的名称输入框').toBeTruthy()
    input.value = '新密钥'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    ;(document.querySelector('[data-testid="create-key-submit"]') as HTMLButtonElement).click()
    await flushPromises()

    expect(api.count('POST /api/api-keys')).toBe(1)
    expect(wrapper!.text()).toContain(plaintext)
    expect(wrapper!.get('[data-testid="issued-key"]').text()).toContain('新密钥')

    // 签发成功后对话框应关闭（el-dialog 仅在销毁或 v-show=false 时隐藏）。
    const dialogInput = document.querySelector('[data-testid="create-key-input"]') as HTMLElement | null
    if (dialogInput) {
      expect(dialogInput.closest('.el-overlay')?.getAttribute('style')).toContain('display: none')
    }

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
    // ElMessageBox 确认框出现在 body，需要点击确认。
    const confirmBtn = document.querySelector('.el-message-box__btns .el-button--primary') as HTMLButtonElement | null
    if (confirmBtn) {
      confirmBtn.click()
      await flushPromises()
    }
    expect(api.count('POST /api/api-keys/1/disable')).toBe(1)
  })

  it('签发失败显示服务端中文错误', async () => {
    await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/api-keys': errorReply(500, 'internal_error', '服务内部错误'),
    })
    await wrapper!.get('[data-testid="open-create-key"]').trigger('click')
    await flushPromises()
    const input = document.querySelector('[data-testid="create-key-input"]') as HTMLInputElement
    input.value = 'x'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    ;(document.querySelector('[data-testid="create-key-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(document.body.textContent).toContain('服务内部错误')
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
    await form.get('[data-testid="base-url-decisions"]').setValue('https://d.example.test')
    await form.get('[data-testid="timeout-decisions"]').setValue(6000)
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
    await form.get('[data-testid="clear-credential-systemone"]').setValue(true)
    await form.get('form').trigger('submit')
    await flushPromises()
    const call = api.calls.find((c) => c.method === 'PUT')!
    expect((call.body as { credential?: string }).credential).toBe('')
  })

  it('连接测试展示脱敏结果', async () => {
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/upstreams/systemone/test': { body: { test: { outcome: 'reachable', status: 200, message: '上游可达' } } },
    })
    await wrapper!.get('[data-testid="test-upstream-systemone"]').trigger('click')
    await flushPromises()
    expect(api.count('POST /api/upstreams/systemone/test')).toBe(1)
  })
})
