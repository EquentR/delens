// 核心配置（规则、分类、问题档案、导入导出、生效状态）的管理接口封装。
import { api } from './client'

export interface Rule {
  id: string
  kind: 'allow' | 'keyword' | 'regex'
  pattern: string
  enabled: boolean
  category_code: string
  priority: number
}

export interface Backfill {
  trigger: Record<string, unknown>
  target: { id?: string; name?: string }
  high_risk: Record<string, unknown>
  safe: Record<string, unknown>
}

export interface Category {
  code: string
  name: string
  criteria: string
  enabled: boolean
  priority: number
  degrade: 'open' | 'close'
  kind: 'binary' | 'categorical' | 'ordinal'
  question: { options?: { value: unknown; description?: string }[]; levels?: { label: string; description?: string }[] }
  overrides?: Record<string, unknown>
  backfill: Backfill | null
}

export interface Profile {
  protocol: 'systemone' | 'decisions'
  question_id: string
  source_type?: string
  kind: 'binary' | 'categorical' | 'ordinal'
  safe: Record<string, unknown>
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

export const configApi = {
  listRules: () => api.get<{ rules: Rule[] }>('/api/rules'),
  putRule: (rule: Rule) => api.put(`/api/rules/${encodeURIComponent(rule.id)}`, { body: rule }),
  deleteRule: (id: string) => api.delete(`/api/rules/${encodeURIComponent(id)}`, { body: {} }),

  listCategories: () => api.get<{ categories: Category[] }>('/api/categories'),
  createCategory: (cat: Category) => api.post('/api/categories', { body: cat }),
  updateCategory: (cat: Category) => api.put(`/api/categories/${encodeURIComponent(cat.code)}`, { body: cat }),
  deleteCategory: (code: string) => api.delete<{ deleted?: boolean } & { references?: string[] }>(`/api/categories/${encodeURIComponent(code)}`, { body: {} }),

  listProfiles: () => api.get<{ profiles: Profile[] }>('/api/profiles'),
  putProfile: (p: Profile) => api.put('/api/profiles', { body: p }),
  deleteProfile: (p: Profile) =>
    api.delete(`/api/profiles/${p.protocol}/${p.kind}/${encodeURIComponent(p.question_id)}`, { body: {} }),

  status: () => api.get<ConfigStatus>('/api/config/status'),
  exportConfig: () => api.get<string>('/api/config/export'),
  importConfig: (json: string, opts: { dryRun?: boolean; prune?: boolean }) => {
    const q = new URLSearchParams()
    if (opts.dryRun) q.set('dry_run', 'true')
    if (opts.prune) q.set('prune', 'true')
    const qs = q.toString()
    return fetch(`/api/config/import${qs ? '?' + qs : ''}`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-DeLens-CSRF': '1', Accept: 'application/json' },
      body: json,
    }).then(async (res) => {
      const body = await res.json().catch(() => ({}))
      if (!res.ok) {
        const err = new Error(body?.error?.message ?? `请求失败（HTTP ${res.status}）`) as Error & {
          problems?: string[]
          status?: number
        }
        err.problems = body?.problems
        err.status = res.status
        throw err
      }
      return body as {
        dry_run: boolean
        valid?: boolean
        version?: number
        preview?: Record<string, { added: number; updated_or_same: number; deleted: number }>
        summary?: Record<string, { changed: number; deleted: number }>
      }
    })
  },
}
