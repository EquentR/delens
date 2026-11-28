import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { useSessionStore } from '../stores/session'
import { errorReply, mockApi, userJson } from '../test/mockApi'
import ErrorView from './ErrorView.vue'
import HomeView from './HomeView.vue'
import LoginView from './LoginView.vue'
import PendingView from './PendingView.vue'

let wrapper: VueWrapper | undefined

// 不安装守卫的路由器：只测页面本身。
async function mountPage(component: object, user: Record<string, unknown> | null) {
  const pinia = createPinia()
  setActivePinia(pinia)
  if (user) useSessionStore().user = userJson(user) as never
  const router = createRouter({ history: createMemoryHistory(), routes })
  await router.push('/login')
  wrapper = mount(component, { global: { plugins: [pinia, router] }, attachTo: document.body })
  await flushPromises()
  return { router, session: useSessionStore() }
}

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('登录页', () => {
  it('提供跳转到 /auth/login 的入口，不发起任何请求', async () => {
    const api = mockApi({})
    await mountPage(LoginView, null)

    expect(wrapper!.get('[data-testid="login-link"]').attributes('href')).toBe('/auth/login')
    expect(api.calls).toHaveLength(0)
  })
})

describe('待授权提示页', () => {
  it('显示“等待管理员授权”', async () => {
    await mountPage(PendingView, { is_admin: false, status: 'pending' })

    expect(wrapper!.text()).toContain('等待管理员授权')
  })
})

describe('首页', () => {
  it('管理员能看到用户管理入口，普通用户看不到', async () => {
    await mountPage(HomeView, { is_admin: true })
    expect(wrapper!.text()).toContain('用户管理')
    wrapper!.unmount()

    await mountPage(HomeView, { is_admin: false })
    expect(wrapper!.text()).not.toContain('用户管理')
  })
})

describe('退出登录', () => {
  it('通过用户菜单退出：带 CSRF 头请求 /auth/logout，清空本地用户并回到登录页', async () => {
    const api = mockApi({ 'POST /auth/logout': { status: 204 } })
    const { router, session } = await mountPage(HomeView, { is_admin: false })
    await router.push('/')

    await wrapper!.get('[data-testid="user-menu-button"]').trigger('click')
    await flushPromises()
    const item = wrapper!.findAll('[role="menuitem"]').find((el) => el.text() === '退出登录')
    await item!.trigger('click')
    await flushPromises()

    expect(api.calls[0]!.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(session.user).toBeNull()
    expect(router.currentRoute.value.name).toBe('login')
  })

  it('退出失败时显示中文错误，保留登录态', async () => {
    mockApi({ 'POST /auth/logout': errorReply(500, 'internal_error', '服务内部错误') })
    const { session } = await mountPage(HomeView, { is_admin: false })

    await wrapper!.get('[data-testid="user-menu-button"]').trigger('click')
    await flushPromises()
    await wrapper!.findAll('[role="menuitem"]')[0]!.trigger('click')
    await flushPromises()

    expect(wrapper!.get('[role="alert"]').text()).toContain('服务内部错误')
    expect(session.user).not.toBeNull()
  })
})

describe('错误页', () => {
  it('显示后端错误消息，点击重试会清空缓存并回到根路径', async () => {
    const { router, session } = await mountPage(ErrorView, null)
    session.loadError = '服务内部错误'
    session.initState = 'active'
    await flushPromises()
    expect(wrapper!.get('[role="alert"]').text()).toContain('服务内部错误')

    await wrapper!.get('[data-testid="retry-button"]').trigger('click')
    await flushPromises()

    expect(session.initState).toBeNull()
    expect(session.loadError).toBeNull()
    expect(router.currentRoute.value.path).toBe('/')
  })
})