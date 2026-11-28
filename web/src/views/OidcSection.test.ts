import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { errorReply, mockApi, type MockReply, type MockHandler } from '../test/mockApi'
import OidcSection from './OidcSection.vue'

const GET = 'GET /api/oidc'
const configured = {
  body: {
    oidc: {
      state: 'active',
      issuer: 'https://idp.example.test',
      client_id: 'cid',
      redirect_uri: 'http://localhost/auth/callback',
      tenant_constraint: '',
      has_secret: true,
    },
  },
}

let wrapper: VueWrapper | undefined

async function mountOidc(extra: Record<string, MockReply | MockHandler>) {
  const api = mockApi(extra)
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({ history: createMemoryHistory(), routes })
  wrapper = mount(OidcSection, { global: { plugins: [pinia, router] }, attachTo: document.body })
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

describe('OIDC 设置', () => {
  it('加载并展示脱敏配置（不含 secret）', async () => {
    await mountOidc({ [GET]: configured })
    expect(wrapper!.get('[data-testid="oidc-status"]').text()).toContain('已启用')
    expect(wrapper!.get('[data-testid="oidc-status"]').text()).toContain('已保存 client secret')
    expect(wrapper!.text()).not.toContain('client-secret-value')
  })

  it('保存配置带 CSRF 头，secret 留空沿用', async () => {
    const api = await mountOidc({
      [GET]: configured,
      'PUT /api/oidc': { body: { state: 'active', config_epoch: 2 } },
    })
    await wrapper!.get('[data-testid="oidc-save"]').trigger('submit')
    // 触发表单提交
    await wrapper!.get('[data-testid="oidc-form"]').trigger('submit')
    await flushPromises()
    expect(api.count('PUT /api/oidc')).toBeGreaterThan(0)
    const call = api.calls.find((c) => c.method === 'PUT')!
    expect(call.headers.get('X-DeLens-CSRF')).toBe('1')
    expect((call.body as { client_secret?: string }).client_secret).toBe('')
  })

  it('保存失败显示服务端中文错误', async () => {
    await mountOidc({
      [GET]: configured,
      'PUT /api/oidc': errorReply(400, 'invalid_config', 'discovery 校验失败'),
    })
    await wrapper!.get('[data-testid="oidc-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper!.get('[role="alert"]').text()).toContain('discovery 校验失败')
  })

  it('清除需二次确认', async () => {
    const api = await mountOidc({
      [GET]: configured,
      'DELETE /api/oidc': { body: { state: 'unconfigured' } },
    })
    expect(api.count('DELETE /api/oidc')).toBe(0)
    await wrapper!.get('[data-testid="oidc-clear"]').trigger('click')
    await flushPromises()
    await wrapper!.get('[data-testid="oidc-clear-confirm"]').trigger('click')
    await flushPromises()
    expect(api.count('DELETE /api/oidc')).toBe(1)
  })
})
