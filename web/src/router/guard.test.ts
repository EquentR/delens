import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory } from 'vue-router'
import { errorReply, meJson, mockApi, type MockReply } from '../test/mockApi'
import { createAppRouter } from './index'

const STATUS = 'GET /api/init/status'
const ME = 'GET /api/me'

const unauthenticated = errorReply(401, 'unauthenticated', '未登录或会话已失效，请重新登录')

// 在给定后端状态下访问 path，返回最终落到的路由名。
async function visit(path: string, routes: Record<string, MockReply>) {
  const api = mockApi(routes)
  setActivePinia(createPinia())
  const router = createAppRouter(createMemoryHistory())
  await router.push(path)
  await router.isReady()
  return { name: router.currentRoute.value.name, api, router }
}

beforeEach(() => {
  setActivePinia(createPinia())
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('路由守卫：未初始化', () => {
  for (const state of ['uninitialized', 'configured_unverified']) {
    it(`${state} 时任何页面都重定向到 /init，且不查询登录态`, async () => {
      for (const path of ['/', '/login', '/users', '/pending']) {
        const { name, api } = await visit(path, { [STATUS]: { body: { state } } })
        expect(name, path).toBe('init')
        expect(api.count(ME)).toBe(0)
      }
    })

    it(`${state} 时可以停留在 /init`, async () => {
      const { name } = await visit('/init', { [STATUS]: { body: { state } } })
      expect(name).toBe('init')
    })
  }
})

describe('路由守卫：已初始化', () => {
  const active = { [STATUS]: { body: { state: 'active' } } }

  it('未登录访问 /init 被重定向，最终进入登录页', async () => {
    const { name } = await visit('/init', { ...active, [ME]: unauthenticated })
    expect(name).toBe('login')
  })

  it('已登录用户访问 /init 被重定向到首页', async () => {
    const { name } = await visit('/init', { ...active, [ME]: { body: meJson() } })
    expect(name).toBe('home')
  })

  it('未登录时受保护页面一律进入登录页，登录页可停留', async () => {
    for (const path of ['/', '/users', '/pending']) {
      const { name } = await visit(path, { ...active, [ME]: unauthenticated })
      expect(name, path).toBe('login')
    }
    const { name } = await visit('/login', { ...active, [ME]: unauthenticated })
    expect(name).toBe('login')
  })

  it('pending 用户只能看到等待授权页', async () => {
    const me = { body: meJson({ is_admin: false, status: 'pending' }) }
    for (const path of ['/', '/users', '/login']) {
      const { name } = await visit(path, { ...active, [ME]: me })
      expect(name, path).toBe('pending')
    }
    const { name } = await visit('/pending', { ...active, [ME]: me })
    expect(name).toBe('pending')
  })

  it('已授权的普通用户可进首页，不能进用户管理，也不再停留在登录/待授权页', async () => {
    const me = { body: meJson({ is_admin: false, status: 'active' }) }
    expect((await visit('/', { ...active, [ME]: me })).name).toBe('home')
    for (const path of ['/users', '/login', '/pending']) {
      const { name } = await visit(path, { ...active, [ME]: me })
      expect(name, path).toBe('home')
    }
  })

  it('管理员可以进入用户管理', async () => {
    const { name } = await visit('/users', { ...active, [ME]: { body: meJson() } })
    expect(name).toBe('users')
  })

  it('已撤销的用户视同未登录', async () => {
    const me = { body: meJson({ is_admin: false, status: 'revoked' }) }
    const { name } = await visit('/', { ...active, [ME]: me })
    expect(name).toBe('login')
  })

  it('初始化已完成后只查询一次状态，每次导航重新确认登录态', async () => {
    const api = mockApi({ ...active, [ME]: { body: meJson() } })
    const router = createAppRouter(createMemoryHistory())
    await router.push('/')
    await router.push('/users')

    expect(api.count(STATUS)).toBe(1)
    expect(api.count(ME)).toBe(2)
  })
})

describe('路由守卫：后端异常', () => {
  it('初始化状态查询失败时进入错误页', async () => {
    const { name } = await visit('/', { [STATUS]: errorReply(500, 'internal_error', '服务内部错误') })
    expect(name).toBe('error')
  })

  it('/api/me 返回 5xx 时进入错误页，而不是误判为未登录', async () => {
    const { name } = await visit('/', {
      [STATUS]: { body: { state: 'active' } },
      [ME]: errorReply(500, 'internal_error', '服务内部错误'),
    })
    expect(name).toBe('error')
  })
})

describe('路由守卫与 Web Storage', () => {
  it('守卫流程不使用 localStorage，sessionStorage 中只可能有 vue-router 自己的滚动位置', async () => {
    // vue-router 5 会把滚动位置（不含任何令牌或业务数据）写入 sessionStorage['vue-router:scroll']，
    // 属于框架行为；这里确认应用代码没有写入其他任何键。
    const localGetter = vi.spyOn(window, 'localStorage', 'get')
    await visit('/', { [STATUS]: { body: { state: 'active' } }, [ME]: { body: meJson() } })

    expect(localGetter).not.toHaveBeenCalled()
    const keys = Object.keys(sessionStorage)
    expect(keys.filter((k) => k !== 'vue-router:scroll')).toEqual([])
  })
})