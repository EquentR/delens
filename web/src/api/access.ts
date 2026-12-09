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
  policy_group_id?: number | null
  policy_group_name?: string
}

export interface CreatedKey {
  id: number
  name: string
  key: string
  policy_group_id?: number | null
  policy_group_name?: string
  created_at: string
}

export interface PolicyGroupView {
  id: number
  name: string
  description: string
  injection_mode: '' | 'append' | 'replace' | 'full_replace'
  category_codes: string[] | null
  blind_sample_rate: number | null
  created_at?: string
  updated_at?: string
}

export interface PolicyGroupInput {
  name: string
  description: string
  injection_mode: '' | 'append' | 'replace' | 'full_replace'
  category_codes: string[] | null
  blind_sample_rate: number | null
}

export interface UpstreamBreakerView {
  state: 'closed' | 'open' | 'half_open' | string
  consecutive_failures: number
  open_until?: string
  last_error_kind?: string
}

export interface UpstreamAccountView {
  id: number
  protocol: 'systemone' | 'decisions' | string
  name: string
  base_url: string
  timeout_ms: number
  model: string
  priority: number
  weight: number
  enabled: boolean
  has_credential: boolean
  created_at: string
  updated_at: string
  breaker?: UpstreamBreakerView
}

export interface UpstreamAccountInput {
  protocol: string
  name: string
  base_url: string
  timeout_ms: number
  model: string
  priority: number
  weight: number
  enabled: boolean
  credential?: string
}

export interface TestResult {
  outcome: 'reachable' | 'auth_rejected' | 'http_error' | 'network_error' | 'not_configured' | 'invalid_config'
  status?: number
  latency_ms?: number
  target_url?: string
  message: string
}

export interface UpstreamTestInput {
  protocol?: string
  base_url?: string
  timeout_ms?: number
  model?: string
  credential?: string
}

export const accessApi = {
  listKeys: () => api.get<{ api_keys: ApiKeyMeta[] }>('/api/api-keys'),
  createKey: (name: string, policyGroupID?: number | null) =>
    api.post<CreatedKey>('/api/api-keys', {
      body: policyGroupID != null ? { name, policy_group_id: policyGroupID } : { name },
    }),
  setKeyPolicyGroup: (id: number, policyGroupID: number | null) =>
    api.put<{ api_key: ApiKeyMeta }>(`/api/api-keys/${id}/policy-group`, {
      body: { policy_group_id: policyGroupID },
    }),
  disableKey: (id: number) => api.post(`/api/api-keys/${id}/disable`, { body: {} }),
  enableKey: (id: number) => api.post(`/api/api-keys/${id}/enable`, { body: {} }),
  deleteKey: (id: number) => api.delete(`/api/api-keys/${id}`, { body: {} }),

  listPolicyGroups: () => api.get<{ policy_groups: PolicyGroupView[] }>('/api/policy-groups'),
  createPolicyGroup: (body: PolicyGroupInput) =>
    api.post<{ policy_group: PolicyGroupView }>('/api/policy-groups', { body }),
  updatePolicyGroup: (id: number, body: PolicyGroupInput) =>
    api.put<{ policy_group: PolicyGroupView }>(`/api/policy-groups/${id}`, { body }),
  deletePolicyGroup: (id: number) => api.delete(`/api/policy-groups/${id}`, { body: {} }),

  listUpstreams: () => api.get<{ accounts: UpstreamAccountView[] }>('/api/upstreams'),
  createUpstream: (body: UpstreamAccountInput) => api.post<{ account: UpstreamAccountView }>('/api/upstreams', { body }),
  updateUpstream: (id: number, body: UpstreamAccountInput) => api.put<{ account: UpstreamAccountView }>(`/api/upstreams/${id}`, { body }),
  deleteUpstream: (id: number) => api.delete(`/api/upstreams/${id}`, { body: {} }),
  enableUpstream: (id: number) => api.post<{ account: UpstreamAccountView }>(`/api/upstreams/${id}/enable`, { body: {} }),
  disableUpstream: (id: number) => api.post<{ account: UpstreamAccountView }>(`/api/upstreams/${id}/disable`, { body: {} }),
  testSavedUpstream: (id: number, params?: UpstreamTestInput) =>
    api.post<{ test: TestResult }>(`/api/upstreams/${id}/test`, { body: params || {} }),
  testDraftUpstream: (params: UpstreamTestInput) =>
    api.post<{ test: TestResult }>('/api/upstreams/test', { body: params }),
}
