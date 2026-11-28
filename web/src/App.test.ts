import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory } from 'vue-router'
import App from './App.vue'
import { createAppRouter } from './router'
import { errorReply, initStatusJson, meJson, mockApi } from './test/mockApi'

afterEach(() => {
  vi.unstubAllGlobals()
})

// 带守卫的完整应用：从 / 进入，返回渲染文本与最终路由名。
async function openApp(routes: Parameters<typeof mockApi>[0]) {
  mockApi(routes)
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createAppRouter(createMemoryHistory())
  router.push('/')
  await router.isReady()
  const wrapper = mount(App, { global: { plugins: [pinia, router] } })
  await flushPromises()
  return { wrapper, router }
}

describe('App（含路由守卫）', () => {
  it('无用户时进入注册页', async () => {
    const { wrapper, router } = await openApp({
      'GET /api/init/status': { body: initStatusJson({ has_users: false }) },
    })

    expect(router.currentRoute.value.name).toBe('init')
    expect(wrapper.text()).toContain('DeLens 初始化')
    expect(wrapper.text()).toContain('注册首个管理员')
  })

  it('已有用户但未登录时进入登录页', async () => {
    const { wrapper, router } = await openApp({
      'GET /api/init/status': { body: initStatusJson() },
      'GET /api/me': errorReply(401, 'unauthenticated', '未登录或会话已失效，请重新登录'),
    })

    expect(router.currentRoute.value.name).toBe('login')
    expect(wrapper.text()).toContain('用户名')
    expect(wrapper.text()).toContain('密码')
  })

  it('已登录的管理员进入首页', async () => {
    const { wrapper, router } = await openApp({
      'GET /api/init/status': { body: initStatusJson() },
      'GET /api/me': { body: meJson() },
    })

    expect(router.currentRoute.value.name).toBe('home')
    expect(wrapper.text()).toContain('DeLens / 决镜')
    expect(wrapper.text()).toContain('系统')
  })
})
