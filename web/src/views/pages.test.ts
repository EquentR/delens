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

  it('总览页在调用方密钥上方展示最近命中阈值 Top 10 审计表格及跳转链接', async () => {
    await mountPage(
      HomeView,
      { is_admin: true },
      {
        'GET /api/api-keys': { body: { api_keys: [] } },
        'GET /api/audit-events?triggered_only=true&limit=10': {
          body: {
            audit_events: [
              {
                id: 9,
                created_at: '2026-12-01T02:00:00Z',
                trace_id: 'trace-top10',
                protocol: 'systemone',
                route_state: 'HIT_UPSTREAM',
                route_reason: '',
                matched_rule_ids: ['r1'],
                matched_rule_patterns: ['诱导转账'],
                category_codes: ['fraud_risk'],
                question_results: [
                  { code: 'fraud_risk', kind: 'binary', probability: 0.91, triggered: true, degraded: false },
                  { code: 'safe_cat', kind: 'binary', probability: 0.05, triggered: false, degraded: false },
                ],
                upstream_model: 'm',
                latency_ms: 20,
                fallback: false,
                retention_tier: 'long',
              },
            ],
            has_more: false,
            offset: 0,
            limit: 10,
          },
        },
        'GET /api/categories': {
          body: { categories: [{ code: 'fraud_risk', name: '欺诈风险', kind: 'binary', question: {} }] },
        },
      },
    )
    const card = wrapper!.get('[data-testid="overview-triggered-audit"]')
    expect(card.text()).toContain('trace-top10')
    expect(card.text()).toContain('诱导转账')
    expect(card.text()).toContain('欺诈风险')
    expect(card.text()).toContain('91.0%')
    expect(card.text()).not.toContain('safe_cat')
    expect(card.get('[data-testid="overview-audit-link"]').attributes('href')).toContain('/audit')
  })

  it('上游账号池卡片展示协议池可用数与熔断数', async () => {
    await mountPage(
      HomeView,
      { is_admin: false },
      {
        'GET /api/overview': {
          body: {
            generated_at: '2026-12-06T12:00:00Z',
            upstreams: [
              {
                protocol: 'systemone',
                configured: true,
                has_credential: true,
                total_accounts: 2,
                enabled_accounts: 2,
                usable_accounts: 1,
                open_breakers: 1,
                half_open_breakers: 0,
              },
              {
                protocol: 'decisions',
                configured: false,
                has_credential: false,
                total_accounts: 0,
                enabled_accounts: 0,
                usable_accounts: 0,
                open_breakers: 0,
                half_open_breakers: 0,
              },
            ],
          },
        },
        'GET /api/audit-events': { body: { events: [], has_more: false, offset: 0, limit: 10 } },
        'GET /api/categories': { body: { categories: [] } },
      },
    )
    const upCard = wrapper!.get('[data-testid="overview-upstreams"]')
    expect(upCard.text()).toContain('可用 1/2')
    expect(upCard.text()).toContain('熔断 1')
    expect(upCard.text()).toContain('未配置')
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
