// 审计查询与运行总览的接口封装。
import { api } from './client'

export interface QuestionResult {
  code: string
  kind: 'binary' | 'categorical' | 'ordinal' | string
  source_type?: string
  probability?: number | null
  probabilities?: number[]
  level?: number | null
  option_index?: number | null
  triggered: boolean
  degraded: boolean
}

export interface AuditEvent {
  id: number
  created_at: string
  trace_id: string
  protocol: string
  route_state: string
  route_reason: string
  matched_rule_ids: string[]
  matched_rule_patterns?: string[]
  category_codes: string[]
  question_results: QuestionResult[]
  upstream_model: string
  latency_ms: number
  fallback: boolean
  api_key_id?: number | null
  api_key_name?: string
  // 调用方原题的答案来源计数（ADR-0011）：发往上游、被分类接管合成、按问题档案合成。
  caller_questions_forwarded?: number
  caller_questions_replaced?: number
  caller_questions_synthesized?: number
  retention_tier: string
}

export interface AuditPayload {
  trace_id: string
  created_at: string
  protocol: string
  request_body: string
  truncated: boolean
}

export interface AuditList {
  audit_events: AuditEvent[]
  has_more: boolean
  offset: number
  limit: number
}

export interface OverviewUpstreamPool {
  protocol: string
  configured: boolean
  has_credential: boolean
  total_accounts: number
  enabled_accounts: number
  usable_accounts: number
  open_breakers: number
  half_open_breakers: number
  error?: string
}

export interface Overview {
  snapshot?: { version: number; built_at: string; ready: boolean; warnings: string[] }
  upstreams?: OverviewUpstreamPool[]
  audit?: { window_hours?: number; total?: number; by_state?: Record<string, number>; error?: string }
  generated_at?: string
}

export interface AuditQueryParams {
  trace_id?: string
  protocol?: string
  route_state?: string
  category_code?: string
  api_key_id?: number
  triggered_only?: boolean
  min_probability?: number
  since?: string
  until?: string
  rule_query?: string
  limit?: number
  offset?: number
}

export function auditQuery(params: AuditQueryParams) {
  const q = new URLSearchParams()
  if (params.trace_id) q.set('trace_id', params.trace_id)
  if (params.protocol) q.set('protocol', params.protocol)
  if (params.route_state) q.set('route_state', params.route_state)
  if (params.category_code) q.set('category_code', params.category_code)
  if (typeof params.api_key_id === 'number' && params.api_key_id > 0) {
    q.set('api_key_id', String(params.api_key_id))
  }
  if (params.triggered_only) q.set('triggered_only', 'true')
  if (typeof params.min_probability === 'number' && !Number.isNaN(params.min_probability)) {
    q.set('min_probability', String(params.min_probability))
  }
  if (params.since) q.set('since', params.since)
  if (params.until) q.set('until', params.until)
  if (params.rule_query) q.set('rule_query', params.rule_query)
  if (params.limit) q.set('limit', String(params.limit))
  if (params.offset) q.set('offset', String(params.offset))
  const qs = q.toString()
  return api.get<AuditList>(`/api/audit-events${qs ? '?' + qs : ''}`)
}

export const auditApi = {
  list: auditQuery,
  getPayload: (traceID: string) =>
    api.get<{ payload: AuditPayload }>(`/api/audit-events/payload?trace_id=${encodeURIComponent(traceID)}`),
  overview: () => api.get<Overview>('/api/overview'),
}
