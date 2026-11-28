import { ApiError } from '../api/client'

/** 取出可展示的中文错误消息：ApiError 已带服务端或通用中文消息，其余情况给通用提示。 */
export function errorMessage(err: unknown): string {
  return err instanceof ApiError ? err.message : '发生未知错误，请稍后重试'
}