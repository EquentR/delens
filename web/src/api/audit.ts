// 审计查询与运行总览的接口封装。
import { api } from './client'

export interface AuditEvent {
  id: number
  created_at: string
  trace_id: string
  protocol: string
  route_state: string
  route_reason: string
  matched_rule_ids: string[]
  category_codes: string[]
  question_results: Record<string, unknown>[]
  upstream_model: string
  latency_ms: number
  fallback: boolean
  retention_tier: string
}

export interface AuditList {
  audit_events: AuditEvent[]
  has_more: boolean
  offset: number
  limit: number
}

export interface Overview {
  snapshot?: { version: number; built_at: string; ready: boolean; warnings: string[] }
  upstreams?: { protocol: string; source: string; configured: boolean; has_credential: boolean; error?: string }[]
  audit?: { window_hours?: number; total?: number; by_state?: Record<string, number>; error?: string }
  generated_at?: string
}

export function auditQuery(params: { trace_id?: string; protocol?: string; route_state?: string; limit?: number; offset?: number }) {
  const q = new URLSearchParams()
  if (params.trace_id) q.set('trace_id', params.trace_id)
  if (params.protocol) q.set('protocol', params.protocol)
  if (params.route_state) q.set('route_state', params.route_state)
  if (params.limit) q.set('limit', String(params.limit))
  if (params.offset) q.set('offset', String(params.offset))
  const qs = q.toString()
  return api.get<AuditList>(`/api/audit-events${qs ? '?' + qs : ''}`)
}

export const auditApi = {
  list: auditQuery,
  overview: () => api.get<Overview>('/api/overview'),
}
