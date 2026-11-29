import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError, api } from './client'

// 构造一个 JSON 响应。
function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('api.get', () => {
  it('成功时返回解析后的 JSON，并使用同源凭证', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({ status: 'ok' }))
    vi.stubGlobal('fetch', fetchMock)

    const result = await api.get<{ status: string }>('/api/ping')

    expect(result).toEqual({ status: 'ok' })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/api/ping')
    expect(init.method).toBe('GET')
    expect(init.credentials).toBe('same-origin')
  })
})

describe('api.post', () => {
  it('把 body 序列化为 JSON 并声明 Content-Type', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({ id: 7 }, 201))
    vi.stubGlobal('fetch', fetchMock)

    const result = await api.post<{ id: number }>('/api/things', { body: { name: '示例' } })

    expect(result).toEqual({ id: 7 })
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(init.method).toBe('POST')
    expect(init.body).toBe('{"name":"示例"}')
    expect(new Headers(init.headers).get('Content-Type')).toBe('application/json')
  })
})


describe('api.post rawBody', () => {
  // B5：配置导入需要提交原始 JSON 文本（已是 JSON，不能再序列化）。
  it('rawBody 原样发送文本，不做 JSON.stringify 二次包装', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({ dry_run: true }))
    vi.stubGlobal('fetch', fetchMock)

    await api.post('/api/config/import?dry_run=true', { rawBody: '{"rules":[]}' })

    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(init.body).toBe('{"rules":[]}')
    expect(new Headers(init.headers).get('Content-Type')).toBe('application/json')
    expect(new Headers(init.headers).get('X-DeLens-CSRF')).toBe('1')
  })

  it('rawBody 路径的错误同样归一化为 ApiError 并透传 problems', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        jsonResponse({ error: { code: 'invalid_config_file', message: '配置文件未通过格式校验' }, problems: ['rules：键重复'] }, 400),
      ),
    )

    const err = await api.post('/api/config/import', { rawBody: '{}' }).catch((e: unknown) => e)

    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 400, code: 'invalid_config_file', problems: ['rules：键重复'] })
  })
})

describe('错误归一化', () => {
  it('4xx 时读取服务端 {error:{code,message}} 并抛出 ApiError', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        jsonResponse({ error: { code: 'invalid_credentials', message: '用户名或密码错误' } }, 401),
      ),
    )

    const err = await api.post('/auth/login', { body: {} }).catch((e: unknown) => e)

    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 401, code: 'invalid_credentials', message: '用户名或密码错误' })
  })

  it('错误响应不是约定的 JSON 时，退化为带状态码的中文通用消息', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(new Response('<html>Bad Gateway</html>', { status: 502 })),
    )

    const err = await api.get('/api/ping').catch((e: unknown) => e)

    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 502, code: 'http_error', message: '请求失败（HTTP 502）' })
  })

  it('网络错误归一化为 status 为 0 的 ApiError', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')))

    const err = await api.get('/api/ping').catch((e: unknown) => e)

    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 0, code: 'network_error', message: '网络错误，请检查连接后重试' })
  })
})

describe('特殊响应', () => {
  it('204 无内容时返回 undefined', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(null, { status: 204 })))

    await expect(api.delete('/api/things/7')).resolves.toBeUndefined()
  })

  it('成功响应的 JSON 无法解析时抛出 ApiError', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('not json', { status: 200 })))

    const err = await api.get('/api/ping').catch((e: unknown) => e)

    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 200, code: 'invalid_response' })
  })
})

describe('Web Storage', () => {
  it('成功、失败与网络错误路径都不读写 localStorage / sessionStorage', async () => {
    const localGetter = vi.spyOn(window, 'localStorage', 'get')
    const sessionGetter = vi.spyOn(window, 'sessionStorage', 'get')
    const storageCalls = [
      vi.spyOn(Storage.prototype, 'getItem'),
      vi.spyOn(Storage.prototype, 'setItem'),
      vi.spyOn(Storage.prototype, 'removeItem'),
    ]
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse({ ok: true }))
      .mockResolvedValueOnce(jsonResponse({ error: { code: 'forbidden', message: '无权限' } }, 403))
      .mockRejectedValueOnce(new TypeError('Failed to fetch'))
    vi.stubGlobal('fetch', fetchMock)

    await api.post('/auth/login', { body: { username: 'a', password: 'b' } })
    await api.get('/api/me').catch(() => undefined)
    await api.get('/api/me').catch(() => undefined)

    expect(fetchMock).toHaveBeenCalledTimes(3)
    expect(localGetter).not.toHaveBeenCalled()
    expect(sessionGetter).not.toHaveBeenCalled()
    for (const spy of storageCalls) expect(spy).not.toHaveBeenCalled()
  })
})

describe('CSRF 防护头', () => {
  const writeCases: Array<[string, (p: string) => Promise<unknown>]> = [
    ['POST', (p) => api.post(p)],
    ['PUT', (p) => api.put(p, { body: { a: 1 } })],
    ['PATCH', (p) => api.patch(p, { body: { a: 1 } })],
    ['DELETE', (p) => api.delete(p)],
  ]

  for (const [method, call] of writeCases) {
    it(`${method} 请求带 X-DeLens-CSRF: 1 与 application/json（即使没有请求体）`, async () => {
      const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
      vi.stubGlobal('fetch', fetchMock)

      await call('/api/things/1')

      const [, init] = fetchMock.mock.calls[0] as [string, RequestInit]
      const headers = new Headers(init.headers)
      expect(init.method).toBe(method)
      expect(headers.get('X-DeLens-CSRF')).toBe('1')
      expect(headers.get('Content-Type')).toBe('application/json')
    })
  }

  it('GET 请求不带 CSRF 头', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({}))
    vi.stubGlobal('fetch', fetchMock)

    await api.get('/api/me')

    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(new Headers(init.headers).has('X-DeLens-CSRF')).toBe(false)
  })

  it('支持附加自定义请求头（如初始化令牌），且不能覆盖 CSRF 头', async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({}))
    vi.stubGlobal('fetch', fetchMock)

    await api.post('/api/init/oidc', {
      body: {},
      headers: { 'X-Init-Token': 'tok', 'X-DeLens-CSRF': '0' },
    })

    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    const headers = new Headers(init.headers)
    expect(headers.get('X-Init-Token')).toBe('tok')
    expect(headers.get('X-DeLens-CSRF')).toBe('1')
  })
})