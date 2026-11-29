// 调用方 API Key 与上游配置的管理接口封装。
import { api } from './client'

export interface ApiKeyMeta {
  id: number
  name: string
  status: string
  created_by: number | null
  created_at: string
  disabled_at: string | null
  key: string | null // 明文密钥（后端自动解密返回）
}

export interface CreatedKey {
  id: number
  name: string
  key: string
  created_at: string
}

export interface UpstreamView {
  protocol: string
  base_url: string
  timeout_ms: number
  default_model: string
  has_credential: boolean
  source: 'env' | 'db' | 'none'
  env_overridden: boolean
}

export interface TestResult {
  outcome: 'reachable' | 'auth_rejected' | 'http_error' | 'network_error' | 'not_configured' | 'invalid_config'
  status?: number
  message: string
}

export interface TestRequest {
  base_url?: string
  timeout_ms?: number
  default_model?: string
  credential?: string | null
}

export const accessApi = {
  listKeys: () => api.get<{ api_keys: ApiKeyMeta[] }>('/api/api-keys'),
  createKey: (name: string) => api.post<CreatedKey>('/api/api-keys', { body: { name } }),
  disableKey: (id: number) => api.post(`/api/api-keys/${id}/disable`, { body: {} }),
  enableKey: (id: number) => api.post(`/api/api-keys/${id}/enable`, { body: {} }),
  deleteKey: (id: number) => api.delete(`/api/api-keys/${id}`, { body: {} }),

  listUpstreams: () => api.get<{ upstreams: UpstreamView[] }>('/api/upstreams'),
  putUpstream: (
    protocol: string,
    body: { base_url: string; timeout_ms: number; default_model?: string; credential?: string | null },
  ) => api.put(`/api/upstreams/${protocol}`, { body }),
  testUpstream: (protocol: string, params?: TestRequest) =>
    api.post<{ test: TestResult }>(`/api/upstreams/${protocol}/test`, { body: params || {} }),
}
