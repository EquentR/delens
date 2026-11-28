import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { errorReply, mockApi } from '../test/mockApi'
import InitView from './InitView.vue'

const REGISTER = 'POST /api/init/register'

function mountInit() {
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({ history: createMemoryHistory(), routes })
  return {
    wrapper: mount(InitView, { global: { plugins: [pinia, router] }, attachTo: document.body }),
    router,
  }
}

function input(w: VueWrapper, name: string) {
  return w.get<HTMLInputElement>(`input[name="${name}"]`)
}

async function fillForm(w: VueWrapper, overrides: Record<string, string> = {}) {
  const values: Record<string, string> = {
    username: 'admin-1',
    password: 'correct-horse-9f3a',
    confirm: 'correct-horse-9f3a',
    ...overrides,
  }
  for (const [name, value] of Object.entries(values)) await input(w, name).setValue(value)
}

let wrapper: VueWrapper | undefined

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('注册表单：校验', () => {
  it('必填项为空时给出中文提示，并且不发请求', async () => {
    const api = mockApi({})
    const mounted = mountInit()
    wrapper = mounted.wrapper

    await wrapper.get('form').trigger('submit')

    expect(wrapper.get('[data-error-for="username"]').text()).toContain('不能为空')
    expect(wrapper.get('[data-error-for="password"]').text()).toContain('不能为空')
    expect(api.calls).toHaveLength(0)
  })

  it('用户名格式非法、密码太短、两次密码不一致时提示且不发请求', async () => {
    const api = mockApi({})
    const mounted = mountInit()
    wrapper = mounted.wrapper

    await fillForm(wrapper, { username: 'a', confirm: 'different-pw-99' })
    await wrapper.get('form').trigger('submit')
    expect(wrapper.get('[data-error-for="username"]').text()).toContain('3–64')
    expect(wrapper.get('[data-error-for="confirm"]').text()).toContain('不一致')
    expect(api.calls).toHaveLength(0)

    await fillForm(wrapper, { username: 'admin-1', password: 'short', confirm: 'short' })
    await wrapper.get('form').trigger('submit')
    expect(wrapper.get('[data-error-for="password"]').text()).toContain('12')
    expect(api.calls).toHaveLength(0)
  })

  it('密码超过 72 字节时提示（bcrypt 上限，前后端一致）', async () => {
    const api = mockApi({})
    const mounted = mountInit()
    wrapper = mounted.wrapper
    const long = 'x'.repeat(73)
    await fillForm(wrapper, { password: long, confirm: long })

    await wrapper.get('form').trigger('submit')

    expect(wrapper.get('[data-error-for="password"]').text()).toContain('72')
    expect(api.calls).toHaveLength(0)
  })
})

describe('注册表单：提交', () => {
  it('带 CSRF 头提交 JSON；成功后跳转到登录页', async () => {
    const api = mockApi({ [REGISTER]: { status: 201, body: { user: {} } } })
    const mounted = mountInit()
    wrapper = mounted.wrapper
    await fillForm(wrapper)

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    const call = api.calls[0]!
    expect(call.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(call.headers.get('Content-Type')).toBe('application/json')
    expect(call.body).toEqual({ username: 'admin-1', password: 'correct-horse-9f3a' })
    expect(mounted.router.currentRoute.value.name).toBe('login')
  })

  it('提交后立即清空密码输入，页面任何位置都不回显密码', async () => {
    mockApi({ [REGISTER]: { status: 201, body: { user: {} } } })
    const mounted = mountInit()
    wrapper = mounted.wrapper
    await fillForm(wrapper)

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(input(wrapper, 'password').element.value).toBe('')
    expect(input(wrapper, 'confirm').element.value).toBe('')
    expect(document.body.innerHTML).not.toContain('correct-horse-9f3a')
  })

  it('服务端 404（注册入口已关闭）：跳转到登录页', async () => {
    mockApi({ [REGISTER]: errorReply(404, 'not_found', '资源不存在') })
    const mounted = mountInit()
    wrapper = mounted.wrapper
    await fillForm(wrapper)

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(mounted.router.currentRoute.value.name).toBe('login')
  })

  it('服务端校验失败时显示中文错误，其余字段保留便于修改', async () => {
    mockApi({ [REGISTER]: errorReply(400, 'invalid_config', '密码长度须至少 12 个字符') })
    const mounted = mountInit()
    wrapper = mounted.wrapper
    await fillForm(wrapper)

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain('密码长度须至少 12 个字符')
    expect(input(wrapper, 'username').element.value).toBe('admin-1')
    expect(mounted.router.currentRoute.value.name).not.toBe('login')
  })

  it('提交期间禁用提交按钮，防止重复提交', async () => {
    let release: (reply: object) => void = () => {}
    const pending = new Promise<object>((resolve) => (release = resolve))
    const api = mockApi({ [REGISTER]: () => pending as never })
    const mounted = mountInit()
    wrapper = mounted.wrapper
    await fillForm(wrapper)

    await wrapper.get('form').trigger('submit')
    expect(wrapper.get('[data-testid="register-submit"]').attributes('disabled')).toBeDefined()
    await wrapper.get('form').trigger('submit')
    expect(api.count(REGISTER)).toBe(1)

    release({ status: 201, body: { user: {} } })
    await flushPromises()
  })
})

describe('注册页：Web Storage', () => {
  it('注册流程不读写任何 Web Storage，密码不进入 URL', async () => {
    mockApi({ [REGISTER]: { status: 201, body: { user: {} } } })
    const mounted = mountInit()
    wrapper = mounted.wrapper
    await flushPromises()
    const methods = [
      vi.spyOn(Storage.prototype, 'getItem'),
      vi.spyOn(Storage.prototype, 'setItem'),
      vi.spyOn(Storage.prototype, 'removeItem'),
    ]
    const before = window.location.href
    await fillForm(wrapper)

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    for (const spy of methods) expect(spy).not.toHaveBeenCalled()
    expect(window.location.href).toBe(before)
  })
})
