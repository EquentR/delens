// 基于原生 fetch 的 API 客户端。
// 认证依赖服务端下发的同源 HttpOnly Cookie（credentials: 'same-origin'），
// 因此这里不读写任何 Web Storage（localStorage / sessionStorage）。

/** 请求选项。body 会被序列化为 JSON；rawBody 则原样发送（调用方保证它已是合法 JSON）。 */
export interface RequestOptions {
  body?: unknown
  /** 原始 JSON 文本，原样作为请求体发送（如配置导入）。与 body 互斥，rawBody 优先。 */
  rawBody?: string
  /** 附加请求头（如初始化令牌）；不能覆盖 Accept、Content-Type 与 CSRF 头。 */
  headers?: Record<string, string>
  signal?: AbortSignal
}

/** 状态变更请求必须携带的 CSRF 防护头（后端 RequireCSRF，规格 §5.1）。 */
export const CSRF_HEADER = 'X-DeLens-CSRF'

// 不会改变服务端状态的方法，无需 CSRF 头。
const SAFE_METHODS = new Set(['GET', 'HEAD', 'OPTIONS'])
const PROTECTED_HEADERS = new Set(['accept', 'content-type', CSRF_HEADER.toLowerCase()])

/**
 * 归一化后的 API 错误。
 * status 为 0 表示网络错误；code 与 message 优先取自服务端 {error:{code,message}}。
 */
export class ApiError extends Error {
  readonly status: number
  readonly code: string
  /** 服务端返回的逐项问题列表（如配置校验），无则为空。 */
  readonly problems: string[]

  constructor(status: number, code: string, message: string, problems: string[] = []) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.problems = problems
  }
}

/** 从错误响应中读取服务端约定的 {error:{code,message}} 与可选 problems，失败则退化为通用中文消息。 */
async function toApiError(response: Response): Promise<ApiError> {
  try {
    const payload = (await response.json()) as {
      error?: { code?: unknown; message?: unknown }
      problems?: unknown
    }
    const { code, message } = payload.error ?? {}
    if (typeof code === 'string' && typeof message === 'string') {
      const problems = Array.isArray(payload.problems)
        ? payload.problems.filter((p): p is string => typeof p === 'string')
        : []
      return new ApiError(response.status, code, message, problems)
    }
  } catch {
    // 响应体不是 JSON，使用下面的通用消息。
  }
  return new ApiError(response.status, 'http_error', `请求失败（HTTP ${response.status}）`)
}

async function request<T>(method: string, path: string, options: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = {}
  for (const [name, value] of Object.entries(options.headers ?? {})) {
    // 受保护的头名不区分大小写，一律忽略调用方传入的值。
    if (!PROTECTED_HEADERS.has(name.toLowerCase())) headers[name] = value
  }
  headers.Accept = 'application/json'
  let body: string | undefined
  if (options.rawBody !== undefined) {
    body = options.rawBody
  } else if (options.body !== undefined) {
    body = JSON.stringify(options.body)
  }
  // 后端要求状态变更请求使用 application/json 并带自定义头，即使没有请求体。
  if (body !== undefined || !SAFE_METHODS.has(method)) {
    headers['Content-Type'] = 'application/json'
  }
  if (!SAFE_METHODS.has(method)) {
    headers[CSRF_HEADER] = '1'
  }

  let response: Response
  try {
    response = await fetch(path, {
      method,
      credentials: 'same-origin',
      headers,
      body,
      signal: options.signal,
    })
  } catch (cause) {
    // 主动取消（AbortError）原样抛出，由调用方判断；其余视为网络错误。
    if (cause instanceof DOMException && cause.name === 'AbortError') throw cause
    throw new ApiError(0, 'network_error', '网络错误，请检查连接后重试')
  }

  if (!response.ok) throw await toApiError(response)
  if (response.status === 204) return undefined as T

  try {
    return (await response.json()) as T
  } catch {
    throw new ApiError(response.status, 'invalid_response', '服务端响应格式无效')
  }
}

export const api = {
  get: <T>(path: string, options?: RequestOptions) => request<T>('GET', path, options),
  post: <T>(path: string, options?: RequestOptions) => request<T>('POST', path, options),
  put: <T>(path: string, options?: RequestOptions) => request<T>('PUT', path, options),
  patch: <T>(path: string, options?: RequestOptions) => request<T>('PATCH', path, options),
  delete: <T>(path: string, options?: RequestOptions) => request<T>('DELETE', path, options),
}
