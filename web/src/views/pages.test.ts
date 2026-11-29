import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { useSessionStore } from '../stores/session'
import { errorReply, initStatusJson, mockApi, userJson } from '../test/mockApi'
import ErrorView from './ErrorView.vue'
import HomeView from './HomeView.vue'
import PendingView from './PendingView.vue'
import PlaceholderView from './PlaceholderView.vue'

let wrapper: VueWrapper | undefined

// 不安装守卫的路由器：只测页面本身。
// HomeView 挂载时会请求 /api/overview；为它准备默认的空响应，避免干扰与页面无关的断言。
const overviewReply = { 'GET /api/overview': { body: { generated_at: '2026-11-28T10:00:00Z' } } }

async function mountPage(component: object, user: Record<string, unknown> | null, extraRoutes: Record<string, unknown> = {}) {
  const api = mockApi({ ...overviewReply, ...extraRoutes })
  const pinia = createPinia()
  setActivePinia(pinia)
  if (user) useSessionStore().user = userJson(user) as never
  const router = createRouter({ history: createMemoryHistory(), routes })
  await router.push('/login')
  wrapper = mount(component, { global: { plugins: [pinia, router] }, attachTo: document.body })
  await flushPromises()
  return { router, session: useSessionStore(), api }
}

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('待授权提示页', () => {
  it('显示“等待管理员授权”', async () => {
    await mountPage(PendingView, { is_admin: false, status: 'pending' })

    expect(wrapper!.text()).toContain('等待管理员授权')
  })
})

describe('首页与导航骨架', () => {
  it('管理员的侧边导航包含五个分组：总览/配置/接入/审计/系统', async () => {
    await mountPage(HomeView, { is_admin: true })
    const nav = wrapper!.get('nav[aria-label="主导航"]')
    for (const label of ['总览', '配置', '接入', '审计', '系统']) {
      expect(nav.text()).toContain(label)
    }
  })

  it('普通用户看不到管理分组（配置/接入/系统）', async () => {
    await mountPage(HomeView, { is_admin: false })
    const nav = wrapper!.get('nav[aria-label="主导航"]')
    expect(nav.text()).toContain('总览')
    expect(nav.text()).toContain('审计')
    expect(nav.text()).not.toContain('配置')
    expect(nav.text()).not.toContain('系统')
  })

  it('管理员的配置下有四个二级菜单，当前页高亮', async () => {
    const { router } = await mountPage(HomeView, { is_admin: true })
    const nav = wrapper!.get('nav[aria-label="主导航"]')
    for (const label of ['配置导入导出', '规则', '分类', '问题档案']) {
      expect(nav.text()).toContain(label)
    }
    await router.push('/config/rules')
    await flushPromises()
    expect(nav.get('.el-menu-item.is-active').text()).toBe('规则')
  })

  it('普通用户看不到配置的二级菜单', async () => {
    await mountPage(HomeView, { is_admin: false })
    const nav = wrapper!.get('nav[aria-label="主导航"]')
    for (const label of ['配置导入导出', '规则', '问题档案']) {
      expect(nav.text()).not.toContain(label)
    }
  })

  it('占位页显示建设中', async () => {
    await mountPage(PlaceholderView, { is_admin: true })
    expect(wrapper!.text()).toContain('建设中')
  })
})

describe('退出登录', () => {
  it('通过用户菜单退出：带 CSRF 头请求 /auth/logout，清空本地用户并回到登录页', async () => {
    const { router, session, api } = await mountPage(HomeView, { is_admin: false }, { 'POST /auth/logout': { status: 204 } })
    await router.push('/')

    await wrapper!.get('[data-testid="user-menu-button"]').trigger('click')
    await flushPromises()
    const item = wrapper!.findAll('[role="menuitem"]').find((el) => el.text() === '退出登录')
    await item!.trigger('click')
    await flushPromises()

    const logoutCall = api.calls.find((c) => c.path === '/auth/logout')!
    expect(logoutCall.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(session.user).toBeNull()
    expect(router.currentRoute.value.name).toBe('login')
  })

  it('退出失败时显示中文错误，保留登录态', async () => {
    const { session } = await mountPage(HomeView, { is_admin: false }, { 'POST /auth/logout': errorReply(500, 'internal_error', '服务内部错误') })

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
    session.init = initStatusJson() as never
    await flushPromises()
    expect(wrapper!.get('[role="alert"]').text()).toContain('服务内部错误')

    await wrapper!.get('[data-testid="retry-button"]').trigger('click')
    await flushPromises()

    expect(session.init).toBeNull()
    expect(session.loadError).toBeNull()
    expect(router.currentRoute.value.path).toBe('/')
  })
})
