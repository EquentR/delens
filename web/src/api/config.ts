// 核心配置（规则、分类、问题档案、全局注入模式、观测目标题、导入导出、生效状态）的管理接口封装。
import { api } from './client'

export type InjectionMode = 'append' | 'replace' | 'full_replace'

export interface Rule {
  id: string
  kind: 'allow' | 'keyword' | 'regex'
  pattern: string
  enabled: boolean
  category_code: string
  priority: number
}

export interface Backfill {
  trigger: { min_probability?: number; values?: unknown[]; min_level?: number }
  target: { id: string; kind?: 'binary' | 'categorical' | 'ordinal' }
  high_risk: { probability?: number; selected?: unknown; level?: number }
  safe: { probability?: number; selected?: unknown; level?: number }
}

export interface CategoryOption {
  value: unknown
  description?: string
}

export interface CategoryLevel {
  label: string
  description?: string
}

export interface Category {
  code: string
  name: string
  criteria: string
  enabled: boolean
  inject: boolean
  always_inject?: boolean
  priority: number
  degrade: 'open' | 'close'
  kind: 'binary' | 'categorical' | 'ordinal'
  question: { options?: CategoryOption[]; levels?: CategoryLevel[] }
  overrides?: Record<string, unknown>
  backfill: Backfill | null
}

export interface Profile {
  protocol: 'systemone' | 'decisions'
  question_id: string
  source_type?: string
  kind: 'binary' | 'categorical' | 'ordinal'
  safe: Record<string, unknown>
  // 合成许可（ADR-0011）：完全替换映射模式下未被分类接管的该题以安全值合成、不发往上游。
  synthesize?: boolean
}

export interface ObservedQuestion {
  protocol: 'systemone' | 'decisions'
  question_id: string
  kind: 'binary' | 'categorical' | 'ordinal'
  source_type: string
  option_count: number
  level_count: number
  first_seen_at: string
  last_seen_at: string
}

export interface Problem {
  error?: { code: string; message: string }
  problems?: string[]
}

export interface ConfigStatus {
  snapshot?: { version: number; built_at: string; ready: boolean; warnings: string[] }
  committed_version?: number
  counts?: { rules: number; categories: number; profiles: number }
}

export interface AuditSettings {
  capture_triggered_payload: boolean
  retention_long_days?: number
  retention_short_days?: number
}

export interface AuditGCStatus {
  last_run_at?: string | null
  last_trigger: string
  last_status: string
  last_deleted_long: number
  last_deleted_short: number
  last_deleted_payloads: number
  last_duration_ms: number
  last_error_type: string
  updated_at?: string
}

export interface AuditGCRunResponse {
  result: {
    trigger: string
    deleted_long: number
    deleted_short: number
    deleted_payloads: number
    duration_ms: number
  }
  status: AuditGCStatus
}

export type TelemetryMode = 'disabled' | 'otlp' | 'langfuse'
export type TelemetryScope = 'hit_only' | 'all'
export type OTLPSignal = 'traces' | 'logs'
export type OTLPEncoding = 'protobuf' | 'json'

export interface TelemetrySettings {
  mode: TelemetryMode
  export_scope: TelemetryScope
  include_payloads: boolean
  max_payload_bytes: number
  otlp_endpoint: string
  otlp_signal: OTLPSignal
  otlp_encoding: OTLPEncoding
  otlp_header_names: string[]
  langfuse_base_url: string
  langfuse_public_key: string
  has_langfuse_secret: boolean
  langfuse_export_scores: boolean
  version?: number
  updated_at?: string
}

export interface TelemetrySavePayload {
  mode: TelemetryMode
  export_scope: TelemetryScope
  include_payloads: boolean
  max_payload_bytes?: number
  otlp_endpoint?: string
  otlp_signal?: OTLPSignal
  otlp_encoding?: OTLPEncoding
  otlp_headers?: Record<string, string | null>
  langfuse_base_url?: string
  langfuse_public_key?: string
  langfuse_secret_key?: string | null
  langfuse_export_scores?: boolean
}

export interface TelemetryTestResult {
  ok: boolean
  status_code: number
  latency_ms: number
  error_type: string
  message: string
}

export interface TelemetryStatus {
  mode: TelemetryMode
  queue_depth: number
  queue_capacity: number
  exported_total: number
  export_failed_total: number
  export_dropped_total: number
  score_exported_total: number
  score_failed_total: number
  last_error_type: string
  last_error_at?: string | null
}

export const configApi = {
  listRules: () => api.get<{ rules: Rule[] }>('/api/rules'),
  putRule: (rule: Rule) => api.put(`/api/rules/${encodeURIComponent(rule.id)}`, { body: rule }),
  deleteRule: (id: string) => api.delete(`/api/rules/${encodeURIComponent(id)}`, { body: {} }),

  listCategories: () => api.get<{ categories: Category[] }>('/api/categories'),
  createCategory: (cat: Category) => api.post('/api/categories', { body: cat }),
  updateCategory: (cat: Category) => api.put(`/api/categories/${encodeURIComponent(cat.code)}`, { body: cat }),
  deleteCategory: (code: string) => api.delete<{ deleted?: boolean } & { references?: string[] }>(`/api/categories/${encodeURIComponent(code)}`, { body: {} }),

  getInjectionMode: () => api.get<{ injection_mode: InjectionMode }>('/api/config/injection-mode'),
  setInjectionMode: (mode: InjectionMode) =>
    api.put<{ injection_mode: InjectionMode; saved: boolean }>('/api/config/injection-mode', { body: { injection_mode: mode } }),

  getSampling: () => api.get<{ blind_sample_rate: number }>('/api/config/sampling'),
  setSampling: (blindSampleRate: number) =>
    api.put<{ blind_sample_rate: number; saved: boolean }>('/api/config/sampling', { body: { blind_sample_rate: blindSampleRate } }),

  getAuditSettings: () => api.get<AuditSettings>('/api/config/audit-settings'),
  setAuditSettings: (payload: boolean | Partial<AuditSettings>) => {
    const body = typeof payload === 'boolean' ? { capture_triggered_payload: payload } : payload
    return api.put<AuditSettings & { saved: boolean }>('/api/config/audit-settings', { body })
  },
  getAuditGCStatus: () => api.get<{ status: AuditGCStatus }>('/api/audit-gc/status'),
  runAuditGC: () => api.post<AuditGCRunResponse>('/api/audit-gc/run', { body: {} }),
  getTelemetry: () => api.get<{ telemetry: TelemetrySettings }>('/api/config/telemetry'),
  saveTelemetry: (payload: TelemetrySavePayload) =>
    api.put<{ telemetry: TelemetrySettings; saved: boolean }>('/api/config/telemetry', { body: payload }),
  testTelemetry: (payload: TelemetrySavePayload) =>
    api.post<{ result: TelemetryTestResult }>('/api/config/telemetry/test', { body: payload }),
  getTelemetryStatus: () => api.get<{ status: TelemetryStatus }>('/api/telemetry/status'),

  listObservedQuestions: (params?: { protocol?: string; kind?: string; q?: string }) => {
    const q = new URLSearchParams()
    if (params?.protocol) q.set('protocol', params.protocol)
    if (params?.kind) q.set('kind', params.kind)
    if (params?.q) q.set('q', params.q)
    const qs = q.toString()
    return api.get<{ observed_questions: ObservedQuestion[] }>(`/api/observed-questions${qs ? '?' + qs : ''}`)
  },
  deleteObservedQuestions: (params?: { protocol: string; question_id: string; kind: string }) => {
    const q = new URLSearchParams()
    if (params) {
      q.set('protocol', params.protocol)
      q.set('question_id', params.question_id)
      q.set('kind', params.kind)
    }
    const qs = q.toString()
    return api.delete<{ deleted?: boolean; cleared?: boolean }>(`/api/observed-questions${qs ? '?' + qs : ''}`, { body: {} })
  },

  listProfiles: () => api.get<{ profiles: Profile[] }>('/api/profiles'),
  putProfile: (p: Profile) => api.put('/api/profiles', { body: p }),
  deleteProfile: (p: Profile) =>
    api.delete(`/api/profiles/${p.protocol}/${p.kind}/${encodeURIComponent(p.question_id)}`, { body: {} }),

  status: () => api.get<ConfigStatus>('/api/config/status'),
  exportConfig: () => api.get<string>('/api/config/export'),
  // B5：与其他接口共用 client 的请求/错误归一化路径，错误为 ApiError（含 problems）。
  importConfig: (json: string, opts: { dryRun?: boolean; prune?: boolean }) => {
    const q = new URLSearchParams()
    if (opts.dryRun) q.set('dry_run', 'true')
    if (opts.prune) q.set('prune', 'true')
    const qs = q.toString()
    return api.post<{
      dry_run: boolean
      valid?: boolean
      version?: number
      preview?: Record<string, { added: number; updated_or_same: number; deleted: number }>
      summary?: Record<string, { changed: number; deleted: number }>
    }>(`/api/config/import${qs ? '?' + qs : ''}`, { rawBody: json })
  },
}
