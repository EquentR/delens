// 测试辅助：按 “METHOD /path” 路由的 fetch mock，并记录每次调用。
import { vi } from 'vitest'

/** 一次被记录的请求。 */
export interface RecordedCall {
  method: string
  path: string
  headers: Headers
  body: unknown
}

/** 路由返回值：状态码与 JSON 体（204 时 body 为空）。 */
export interface MockReply {
  status?: number
  body?: unknown
}

export type MockHandler = (call: RecordedCall) => MockReply | Promise<MockReply>

/** 构造一个标准的服务端错误响应 {error:{code,message}}。 */
export function errorReply(status: number, code: string, message: string): MockReply {
  return { status, body: { error: { code, message } } }
}

/**
 * 安装 fetch mock。routes 的键形如 "GET /api/me"，值是回复或回复工厂；
 * 未登记的请求会让测试失败，避免误打真实网络。
 */
export function mockApi(routes: Record<string, MockReply | MockHandler>) {
  const calls: RecordedCall[] = []
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const method = (init?.method ?? 'GET').toUpperCase()
    const path = String(input)
    const call: RecordedCall = {
      method,
      path,
      headers: new Headers(init?.headers),
      body: typeof init?.body === 'string' ? JSON.parse(init.body) : undefined,
    }
    calls.push(call)
    const route = routes[`${method} ${path}`]
    if (route === undefined) throw new Error(`测试中未登记的请求：${method} ${path}`)
    const reply = typeof route === 'function' ? await route(call) : route
    const status = reply.status ?? 200
    if (status === 204 || reply.body === undefined) return new Response(null, { status })
    return new Response(JSON.stringify(reply.body), {
      status,
      headers: { 'Content-Type': 'application/json' },
    })
  })
  vi.stubGlobal('fetch', fetchMock)
  return {
    calls,
    fetchMock,
    /** 某个路由被调用的次数。 */
    count: (key: string) => calls.filter((c) => `${c.method} ${c.path}` === key).length,
  }
}

/** 一个标准的用户 JSON（形状见后端 auth.User）。 */
export function userJson(overrides: Record<string, unknown> = {}) {
  return {
    id: 1,
    subject: 'admin-1',
    username: 'admin-1',
    email: 'admin@example.test',
    display_name: '示例管理员',
    is_admin: true,
    status: 'active',
    created_at: '2026-11-28T08:00:00Z',
    last_login_at: '2026-11-28T09:00:00Z',
    ...overrides,
  }
}

/** GET /api/init/status 的响应体：默认已有用户、OIDC 未配置。 */
export function initStatusJson(overrides: Record<string, unknown> = {}) {
  return { state: 'unconfigured', has_users: true, ...overrides }
}

/** GET /api/me 的成功响应体。 */
export function meJson(userOverrides: Record<string, unknown> = {}) {
  return {
    user: userJson(userOverrides),
    session: { expires_at: '2026-11-28T17:00:00Z', recently_authenticated: false },
  }
}