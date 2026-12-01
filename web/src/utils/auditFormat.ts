// 审计事件在总览页与审计页共用的格式化与标签辅助函数。
import type { AuditEvent, QuestionResult } from '../api/audit'
import type { Category, Rule } from '../api/config'

export const AUDIT_STATE_LABEL: Record<string, string> = {
  HIT_UPSTREAM: '规则命中·上游',
  MISS_SAMPLED_UPSTREAM: '盲测采样·上游',
  MISS_BYPASS: '短路',
  MISS_FORWARD: '转发',
  UPSTREAM_FALLBACK: '上游降级',
}

export const AUDIT_REASON_LABEL: Record<string, string> = {
  ALWAYS_INJECT: 'ALWAYS_INJECT（始终注入）',
  INJECTION_SKIPPED: 'INJECTION_SKIPPED（题数预算跳过）',
  SAFE_VALUE_UNDECLARED: 'SAFE_VALUE_UNDECLARED（未声明安全值）',
  UNKNOWN_QUESTION_TYPE: 'UNKNOWN_QUESTION_TYPE（未知问题类型）',
  EXTRACT_TRUNCATED: 'EXTRACT_TRUNCATED（抽取截断）',
  UNSUPPORTED_FEATURE: 'UNSUPPORTED_FEATURE（不支持特性）',
  UNPARSEABLE: 'UNPARSEABLE（无法解析）',
  INVALID_MIN_LEVEL: 'INVALID_MIN_LEVEL（等级配置非法）',
}

export function matchedRuleItems(e: AuditEvent, ruleMap: Record<string, Rule>): { id: string; pattern: string }[] {
  const ids = e.matched_rule_ids ?? []
  const patterns = e.matched_rule_patterns ?? []
  return ids.map((id, i) => ({
    id,
    pattern: patterns[i] || ruleMap[id]?.pattern || '',
  }))
}

export function categoryName(code: string, categoryMap: Record<string, Category>): string {
  return categoryMap[code]?.name || code
}

export function formatProb(p: number | null | undefined): string {
  if (typeof p !== 'number' || Number.isNaN(p)) return '—'
  return `${(p * 100).toFixed(1)}% (${p.toFixed(4)})`
}

export function formatShortProb(p: number | null | undefined): string {
  if (typeof p !== 'number' || Number.isNaN(p)) return ''
  return `${(p * 100).toFixed(1)}%`
}

export function optionLabel(code: string, idx: number | null | undefined, categoryMap: Record<string, Category>): string {
  if (typeof idx !== 'number') return '—'
  const opt = categoryMap[code]?.question?.options?.[idx]
  if (!opt) return `选项#${idx}`
  return String(opt.value)
}

export function levelLabel(code: string, lvl: number | null | undefined, categoryMap: Record<string, Category>): string {
  if (typeof lvl !== 'number') return '—'
  const lv = categoryMap[code]?.question?.levels?.[lvl]
  return lv?.label ? `L${lvl} ${lv.label}` : `L${lvl}`
}

export function resultSummary(q: QuestionResult, categoryMap: Record<string, Category>): string {
  const name = categoryName(q.code, categoryMap)
  if (q.degraded) return `${name}（降级）`
  if (q.kind === 'binary') {
    const sp = formatShortProb(q.probability)
    return sp ? `${name} ${sp}` : name
  }
  if (q.kind === 'categorical') {
    const label = optionLabel(q.code, q.option_index, categoryMap)
    const p = typeof q.option_index === 'number' ? q.probabilities?.[q.option_index] : undefined
    return p !== undefined ? `${name}:${label} ${formatShortProb(p)}` : `${name}:${label}`
  }
  if (q.kind === 'ordinal') {
    const label = levelLabel(q.code, q.level, categoryMap)
    const p = typeof q.level === 'number' ? q.probabilities?.[q.level] : undefined
    return p !== undefined ? `${name}:${label} ${formatShortProb(p)}` : `${name}:${label}`
  }
  return name
}

export function distributionItems(
  q: QuestionResult,
  categoryMap: Record<string, Category>,
): { label: string; prob: string; selected: boolean }[] {
  if (!Array.isArray(q.probabilities) || q.probabilities.length === 0) return []
  return q.probabilities.map((p, idx) => ({
    label: q.kind === 'ordinal' ? levelLabel(q.code, idx, categoryMap) : optionLabel(q.code, idx, categoryMap),
    prob: formatProb(p),
    selected: (q.kind === 'ordinal' && q.level === idx) || (q.kind === 'categorical' && q.option_index === idx),
  }))
}
