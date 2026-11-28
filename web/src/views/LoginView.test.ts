import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { useSessionStore } from '../stores/session'
import { errorReply, initStatusJson, mockApi, userJson } from '../test/mockApi'
import LoginView from './LoginView.vue'

const LOGIN = 'POST /api/auth/login'

// mountLogin 挂载登录页；oidcActive 控制 store 中 OIDC 是否可用。
async function mountLogin(oidcActive: boolean) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const session = useSessionStore()
  session.init = initStatusJson({ state: oidcActive ? 'active' : 'unconfigured' }) as never
  const router = createRouter({ history: createMemoryHistory(), routes })
  await router.push('/login')
  const wrapper = mount(LoginView, { global: { plugins: [pinia, router] }, attachTo: document.body })
  await flushPromises()
  return { wrapper, router, session }
}

function input(w: VueWrapper, name: string) {
  return w.get<HTMLInputElement>(`input[name="${name}"]`)
}

let wrapper: VueWrapper | undefined

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('登录页：OIDC 入口的可见性', () => {
  it('OIDC active 时展示单点登录入口', async () => {
    mockApi({})
    const mounted = await mountLogin(true)
    wrapper = mounted.wrapper

    expect(wrapper.get('[data-testid="oidc-login-link"]').attributes('href')).toBe('/auth/login')
  })

  it('OIDC 未配置时隐藏单点登录入口', async () => {
    mockApi({})
    const mounted = await mountLogin(false)
    wrapper = mounted.wrapper

    expect(wrapper.find('[data-testid="oidc-login-link"]').exists()).toBe(false)
  })
})

describe('登录页：本地登录表单', () => {
  it('空字段校验给出中文提示，不发请求', async () => {
    const api = mockApi({})
    const mounted = await mountLogin(false)
    wrapper = mounted.wrapper

    await wrapper.get('form').trigger('submit')

    expect(wrapper.get('[data-error-for="username"]').text()).toContain('不能为空')
    expect(wrapper.get('[data-error-for="password"]').text()).toContain('不能为空')
    expect(api.calls).toHaveLength(0)
  })

  it('登录成功：带 CSRF 头提交，进入首页并写入用户状态', async () => {
    const user = userJson()
    const api = mockApi({ [LOGIN]: { body: { user } } })
    const mounted = await mountLogin(false)
    wrapper = mounted.wrapper
    await input(wrapper, 'username').setValue('admin-1')
    await input(wrapper, 'password').setValue('correct-horse-9f3a')

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    const call = api.calls[0]!
    expect(call.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(call.body).toEqual({ username: 'admin-1', password: 'correct-horse-9f3a' })
    expect(mounted.session.user?.username).toBe('admin-1')
    expect(mounted.router.currentRoute.value.name).toBe('home')
  })

  it('提交后立即清空密码输入', async () => {
    mockApi({ [LOGIN]: { body: { user: userJson() } } })
    const mounted = await mountLogin(false)
    wrapper = mounted.wrapper
    await input(wrapper, 'username').setValue('admin-1')
    await input(wrapper, 'password').setValue('correct-horse-9f3a')

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(input(wrapper, 'password').element.value).toBe('')
    expect(document.body.innerHTML).not.toContain('correct-horse-9f3a')
  })

  it('pending 用户登录成功后进入待授权页', async () => {
    mockApi({ [LOGIN]: { body: { user: userJson({ is_admin: false, status: 'pending' }) } } })
    const mounted = await mountLogin(false)
    wrapper = mounted.wrapper
    await input(wrapper, 'username').setValue('user-2')
    await input(wrapper, 'password').setValue('correct-horse-9f3a')

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(mounted.router.currentRoute.value.name).toBe('pending')
  })

  it('凭证错误：显示服务端中文提示，不跳转', async () => {
    mockApi({ [LOGIN]: errorReply(401, 'invalid_credentials', '用户名或密码错误') })
    const mounted = await mountLogin(false)
    wrapper = mounted.wrapper
    await input(wrapper, 'username').setValue('admin-1')
    await input(wrapper, 'password').setValue('correct-horse-9f3a')

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain('用户名或密码错误')
    expect(mounted.session.user).toBeNull()
  })
})
