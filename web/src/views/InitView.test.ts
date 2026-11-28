import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { useSessionStore } from '../stores/session'
import { errorReply, mockApi, type MockReply } from '../test/mockApi'
import InitView from './InitView.vue'

// 视图中跳转到身份提供方的动作被替换为间谍，避免 jsdom 真正导航。
const redirectTo = vi.hoisted(() => vi.fn())
vi.mock('../utils/navigation', () => ({ redirectTo }))

const SECRET = 'sentinel-secret-值-9f3a'
const SUBMIT = 'POST /api/init/oidc'
const VERIFY = 'POST /api/init/verify'

function mountInit(state: 'uninitialized' | 'configured_unverified' = 'uninitialized') {
  const pinia = createPinia()
  setActivePinia(pinia)
  useSessionStore().initState = state
  // 不安装守卫：本文件只测视图本身，避免守卫的状态查询请求干扰断言。
  const router = createRouter({ history: createMemoryHistory(), routes })
  return mount(InitView, { global: { plugins: [pinia, router] }, attachTo: document.body })
}

// 读取某个输入框；字段以 name 区分。
function input(w: VueWrapper, name: string) {
  return w.get<HTMLInputElement>(`input[name="${name}"]`)
}

async function fillForm(w: VueWrapper, overrides: Record<string, string> = {}) {
  const values: Record<string, string> = {
    issuer: 'https://idp.example.test',
    client_id: 'delens-client',
    client_secret: SECRET,
    tenant_constraint: 'email_domain=example.test',
    init_token: 'init-token-placeholder',
    ...overrides,
  }
  for (const [name, value] of Object.entries(values)) await input(w, name).setValue(value)
}

let wrapper: VueWrapper | undefined

beforeEach(() => {
  redirectTo.mockReset()
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('初始化表单：字段与预填', () => {
  it('redirect URI 预填当前站点的 /auth/callback', () => {
    wrapper = mountInit()

    expect(input(wrapper, 'redirect_uri').element.value).toBe(`${window.location.origin}/auth/callback`)
  })

  it('client secret 使用密码输入框，且禁止浏览器自动填充记忆', () => {
    wrapper = mountInit()

    const secret = input(wrapper, 'client_secret')
    expect(secret.attributes('type')).toBe('password')
    expect(secret.attributes('autocomplete')).toBe('off')
  })
})

describe('初始化表单：校验', () => {
  it('必填项为空时给出中文提示，并且不发请求', async () => {
    const api = mockApi({})
    wrapper = mountInit()

    await wrapper.get('form').trigger('submit')

    for (const name of ['issuer', 'client_id', 'client_secret', 'init_token']) {
      expect(wrapper.get(`[data-error-for="${name}"]`).text(), name).toMatch(/不能为空/)
    }
    expect(api.calls).toHaveLength(0)
  })

  it('issuer 不是有效的 http(s) 地址时提示，不发请求', async () => {
    const api = mockApi({})
    wrapper = mountInit()
    await fillForm(wrapper, { issuer: 'idp.example.test' })

    await wrapper.get('form').trigger('submit')

    expect(wrapper.get('[data-error-for="issuer"]').text()).toContain('有效的')
    expect(api.calls).toHaveLength(0)
  })

  it('租户/域约束格式错误时提示，不发请求；留空允许', async () => {
    const api = mockApi({ [SUBMIT]: { body: { state: 'configured_unverified' } } })
    wrapper = mountInit()
    await fillForm(wrapper, { tenant_constraint: 'email_domain' })

    await wrapper.get('form').trigger('submit')
    expect(wrapper.get('[data-error-for="tenant_constraint"]').text()).toContain('名称=值1|值2')
    expect(api.calls).toHaveLength(0)

    await input(wrapper, 'tenant_constraint').setValue('')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(api.count(SUBMIT)).toBe(1)
  })
})

describe('初始化表单：提交', () => {
  it('提交时带初始化令牌与 CSRF 头，请求体含配置；成功后展示验证登录步骤', async () => {
    const api = mockApi({ [SUBMIT]: { body: { state: 'configured_unverified' } } })
    wrapper = mountInit()
    await fillForm(wrapper)

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    const call = api.calls[0]!
    expect(call.headers.get('X-Init-Token')).toBe('init-token-placeholder')
    expect(call.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(call.body).toEqual({
      issuer: 'https://idp.example.test',
      client_id: 'delens-client',
      client_secret: SECRET,
      redirect_uri: `${window.location.origin}/auth/callback`,
      tenant_constraint: 'email_domain=example.test',
    })
    expect(wrapper.find('[data-testid="verify-panel"]').exists()).toBe(true)
    expect(useSessionStore().initState).toBe('configured_unverified')
  })

  it('成功后 secret 输入框被清空，页面任何位置都不回显 secret', async () => {
    mockApi({ [SUBMIT]: { body: { state: 'configured_unverified' } } })
    wrapper = mountInit()
    await fillForm(wrapper)

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(input(wrapper, 'client_secret').element.value).toBe('')
    expect(wrapper.html()).not.toContain(SECRET)
    expect(document.body.innerHTML).not.toContain(SECRET)
  })

  it('提交后立即清空 secret：不等服务端响应', async () => {
    let release: (reply: MockReply) => void = () => {}
    const pending = new Promise<MockReply>((resolve) => (release = resolve))
    mockApi({ [SUBMIT]: () => pending })
    wrapper = mountInit()
    await fillForm(wrapper)

    await wrapper.get('form').trigger('submit')

    expect(input(wrapper, 'client_secret').element.value).toBe('')
    release({ body: { state: 'configured_unverified' } })
    await flushPromises()
  })

  it('服务端校验失败（discovery 失败）：显示中文错误，secret 仍被清空，其余字段保留便于修改', async () => {
    mockApi({
      [SUBMIT]: errorReply(400, 'invalid_config', 'discovery 获取失败：连接被拒绝'),
    })
    wrapper = mountInit()
    await fillForm(wrapper)

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain('discovery 获取失败：连接被拒绝')
    expect(input(wrapper, 'client_secret').element.value).toBe('')
    expect(input(wrapper, 'issuer').element.value).toBe('https://idp.example.test')
    expect(wrapper.html()).not.toContain(SECRET)
    expect(wrapper.find('[data-testid="verify-panel"]').exists()).toBe(false)
  })

  it('初始化令牌错误、被限速、网络错误时都显示服务端或通用中文提示', async () => {
    const cases: Array<[MockReply | 'network', string]> = [
      [errorReply(401, 'invalid_init_token', '初始化令牌无效'), '初始化令牌无效'],
      [errorReply(429, 'rate_limited', '错误令牌尝试过多，请稍后再试'), '错误令牌尝试过多'],
      ['network', '网络错误，请检查连接后重试'],
    ]
    for (const [reply, expected] of cases) {
      if (reply === 'network') vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('x')))
      else mockApi({ [SUBMIT]: reply })
      wrapper = mountInit()
      await fillForm(wrapper)

      await wrapper.get('form').trigger('submit')
      await flushPromises()

      expect(wrapper.get('[role="alert"]').text()).toContain(expected)
      wrapper.unmount()
    }
    wrapper = undefined
  })

  it('提交期间禁用提交按钮，防止重复提交', async () => {
    let release: (reply: MockReply) => void = () => {}
    const pending = new Promise<MockReply>((resolve) => (release = resolve))
    const api = mockApi({ [SUBMIT]: () => pending })
    wrapper = mountInit()
    await fillForm(wrapper)

    await wrapper.get('form').trigger('submit')
    expect(wrapper.get('button[type="submit"]').attributes('disabled')).toBeDefined()
    await wrapper.get('form').trigger('submit')
    expect(api.count(SUBMIT)).toBe(1)

    release({ body: { state: 'configured_unverified' } })
    await flushPromises()
  })
})

describe('初始化页：验证登录', () => {
  it('已提交配置（configured_unverified）时直接展示验证步骤', () => {
    wrapper = mountInit('configured_unverified')

    expect(wrapper.find('[data-testid="verify-panel"]').exists()).toBe(true)
  })

  it('点击开始验证：带令牌请求授权地址并跳转', async () => {
    const api = mockApi({
      [VERIFY]: { body: { authorization_url: 'https://idp.example.test/authorize?state=abc' } },
    })
    wrapper = mountInit('configured_unverified')
    await input(wrapper, 'init_token').setValue('init-token-placeholder')

    await wrapper.get('[data-testid="verify-button"]').trigger('click')
    await flushPromises()

    expect(api.calls[0]!.headers.get('X-Init-Token')).toBe('init-token-placeholder')
    expect(api.calls[0]!.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(redirectTo).toHaveBeenCalledWith('https://idp.example.test/authorize?state=abc')
  })

  it('未填写令牌时提示并且不请求', async () => {
    const api = mockApi({})
    wrapper = mountInit('configured_unverified')

    await wrapper.get('[data-testid="verify-button"]').trigger('click')

    expect(wrapper.get('[data-error-for="init_token"]').text()).toContain('不能为空')
    expect(api.calls).toHaveLength(0)
  })

  it('授权地址不是 http(s) 时拒绝跳转', async () => {
    mockApi({ [VERIFY]: { body: { authorization_url: 'javascript:alert(1)' } } })
    wrapper = mountInit('configured_unverified')
    await input(wrapper, 'init_token').setValue('init-token-placeholder')

    await wrapper.get('[data-testid="verify-button"]').trigger('click')
    await flushPromises()

    expect(redirectTo).not.toHaveBeenCalled()
    expect(wrapper.get('[role="alert"]').text()).toContain('授权地址无效')
  })

  it('服务端拒绝时显示中文错误', async () => {
    mockApi({ [VERIFY]: errorReply(401, 'invalid_init_token', '初始化令牌无效') })
    wrapper = mountInit('configured_unverified')
    await input(wrapper, 'init_token').setValue('wrong')

    await wrapper.get('[data-testid="verify-button"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain('初始化令牌无效')
    expect(redirectTo).not.toHaveBeenCalled()
  })
})

describe('初始化页：Web Storage 与 URL', () => {
  it('完整提交与验证流程不读写任何 Web Storage，secret 与令牌不进入 URL', async () => {
    mockApi({
      [SUBMIT]: { body: { state: 'configured_unverified' } },
      [VERIFY]: { body: { authorization_url: 'https://idp.example.test/authorize' } },
    })
    wrapper = mountInit()
    // 等路由器完成初始导航：vue-router 自身会在 sessionStorage 记录滚动位置，不属于应用代码。
    await flushPromises()
    const getters = [
      vi.spyOn(window, 'localStorage', 'get'),
      vi.spyOn(window, 'sessionStorage', 'get'),
    ]
    const methods = [
      vi.spyOn(Storage.prototype, 'getItem'),
      vi.spyOn(Storage.prototype, 'setItem'),
      vi.spyOn(Storage.prototype, 'removeItem'),
    ]
    const before = window.location.href
    await fillForm(wrapper)

    await wrapper.get('form').trigger('submit')
    await flushPromises()
    await wrapper.get('[data-testid="verify-button"]').trigger('click')
    await flushPromises()

    for (const spy of [...getters, ...methods]) expect(spy).not.toHaveBeenCalled()
    expect(window.location.href).toBe(before)
    expect(redirectTo).toHaveBeenCalledTimes(1)
  })
})