// 基于原生 fetch 的 API 客户端。
// 认证依赖服务端下发的同源 HttpOnly Cookie（credentials: 'same-origin'），
// 因此这里不读写任何 Web Storage（localStorage / sessionStorage）。

/** 请求选项。body 会被序列化为 JSON。 */
export interface RequestOptions {
  body?: unknown
  signal?: AbortSignal
}

/**
 * 归一化后的 API 错误。
 * status 为 0 表示网络错误；code 与 message 优先取自服务端 {error:{code,message}}。
 */
export class ApiError extends Error {
  readonly status: number
  readonly code: string

  constructor(status: number, code: string, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
  }
}

/** 从错误响应中读取服务端约定的 {error:{code,message}}，失败则退化为通用中文消息。 */
async function toApiError(response: Response): Promise<ApiError> {
  try {
    const payload = (await response.json()) as { error?: { code?: unknown; message?: unknown } }
    const { code, message } = payload.error ?? {}
    if (typeof code === 'string' && typeof message === 'string') {
      return new ApiError(response.status, code, message)
    }
  } catch {
    // 响应体不是 JSON，使用下面的通用消息。
  }
  return new ApiError(response.status, 'http_error', `请求失败（HTTP ${response.status}）`)
}

async function request<T>(method: string, path: string, options: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  let body: string | undefined
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify(options.body)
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
