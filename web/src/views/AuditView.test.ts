import { flushPromises, mount, DOMWrapper, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { mockApi, type MockReply, type MockHandler } from '../test/mockApi'
import AuditView from './AuditView.vue'

const event = {
  id: 1,
  created_at: '2026-11-28T09:00:00Z',
  trace_id: 'trace-abc',
  protocol: 'systemone',
  route_state: 'HIT_UPSTREAM',
  route_reason: '',
  matched_rule_ids: ['kw-1'],
  category_codes: ['fraud_risk'],
  question_results: [],
  upstream_model: 'm',
  latency_ms: 42,
  fallback: false,
  api_key_id: 7,
  api_key_name: '默认网关Key',
  retention_tier: 'long',
}

let wrapper: VueWrapper | undefined

async function mountAudit(extra: Record<string, MockReply | MockHandler>) {
  const api = mockApi(extra)
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({ history: createMemoryHistory(), routes })
  wrapper = mount(AuditView, { global: { plugins: [pinia, router] }, attachTo: document.body })
  await flushPromises()
  return api
}

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('审计查询页', () => {
  it('加载并展示事件列表', async () => {
    await mountAudit({ 'GET /api/audit-events?limit=50': { body: { audit_events: [event], has_more: false, offset: 0, limit: 50 } } })
    expect(wrapper!.get('.audit-row-1').text()).toContain('trace-abc')
    expect(wrapper!.get('.audit-row-1').text()).toContain('规则命中')
  })

  it('按过滤条件查询并展开详情', async () => {
    const api = await mountAudit({
      'GET /api/audit-events?limit=50': { body: { audit_events: [event], has_more: false, offset: 0, limit: 50 } },
      'GET /api/audit-events?trace_id=trace-abc&limit=50': { body: { audit_events: [event], has_more: false, offset: 0, limit: 50 } },
    })
    await wrapper!.get('input[aria-label="trace id"]').setValue('trace-abc')
    await wrapper!.get('[data-testid="audit-filters"]').trigger('submit')
    await flushPromises()
    expect(api.count('GET /api/audit-events?trace_id=trace-abc&limit=50')).toBe(1)

    await wrapper!.get('[data-testid="audit-expand-1"]').trigger('click')
    await flushPromises()
    expect(new DOMWrapper(document.body.querySelector('[data-testid="audit-detail-1"]')!).text()).toContain('问题结果摘要')
    // 详情不展示原始文本（界面本身就没有这些字段）。
    expect(new DOMWrapper(document.body.querySelector('[data-testid="audit-detail-1"]')!).text()).not.toContain('原始请求')
  })

  it('详情展示调用方原题答案来源计数', async () => {
    const ev = { ...event, caller_questions_forwarded: 2, caller_questions_replaced: 1, caller_questions_synthesized: 5 }
    await mountAudit({ 'GET /api/audit-events?limit=50': { body: { audit_events: [ev], has_more: false, offset: 0, limit: 50 } } })
    await wrapper!.get('[data-testid="audit-expand-1"]').trigger('click')
    await flushPromises()
    const text = new DOMWrapper(document.body.querySelector('[data-testid="audit-answer-sources"]')!).text()
    expect(text).toContain('上游 2 题')
    expect(text).toContain('分类接管 1 题')
    expect(text).toContain('档案合成 5 题')
  })

  it('空结果显示占位', async () => {
    await mountAudit({ 'GET /api/audit-events?limit=50': { body: { audit_events: [], has_more: false, offset: 0, limit: 50 } } })
    expect(wrapper!.find('[data-testid="audit-empty"]').exists()).toBe(true)
  })

  it('查询失败显示错误并可重试', async () => {
    await mountAudit({ 'GET /api/audit-events?limit=50': { status: 500, body: { error: { code: 'internal_error', message: '服务内部错误' } } } })
    expect(wrapper!.get('[role="alert"]').text()).toContain('服务内部错误')
  })

  it('展示命中规则具体词、分类概率与触发留存内容', async () => {
    const richEvent = {
      ...event,
      id: 2,
      trace_id: 'trace-rich',
      matched_rule_ids: ['kw-1'],
      matched_rule_patterns: ['诱导转账'],
      category_codes: ['fraud_risk'],
      question_results: [
        {
          code: 'fraud_risk',
          kind: 'binary',
          source_type: 'noul',
          probability: 0.9234,
          triggered: true,
          degraded: false,
        },
      ],
    }
    await mountAudit({
      'GET /api/audit-events?limit=50': { body: { audit_events: [richEvent], has_more: false, offset: 0, limit: 50 } },
      'GET /api/categories': { body: { categories: [{ code: 'fraud_risk', name: '欺诈风险', kind: 'binary', question: {} }] } },
      'GET /api/config/audit-settings': { body: { capture_triggered_payload: true } },
      'GET /api/audit-events/payload?trace_id=trace-rich': {
        body: {
          payload: {
            trace_id: 'trace-rich',
            created_at: '2026-11-28T09:00:00Z',
            protocol: 'systemone',
            request_body: '{"state":"请向此账户转账"}',
            truncated: false,
          },
        },
      },
    })

    const rowText = wrapper!.get('.audit-row-2').text()
    expect(rowText).toContain('诱导转账')
    expect(rowText).toContain('欺诈风险')
    expect(rowText).toContain('92.3%')

    await wrapper!.get('[data-testid="audit-expand-2"]').trigger('click')
    await flushPromises()
    const detailText = new DOMWrapper(document.body.querySelector('[data-testid="audit-detail-2"]')!).text()
    expect(detailText).toContain('诱导转账')
    expect(detailText).toContain('0.9234')
    expect(detailText).toContain('触发阈值')
    expect(detailText).toContain('请向此账户转账')
  })

  it('支持按规则名称模糊查询', async () => {
    const api = await mountAudit({
      'GET /api/audit-events?limit=50': { body: { audit_events: [event], has_more: false, offset: 0, limit: 50 } },
      'GET /api/audit-events?rule_query=%E8%BD%AC%E8%B4%A6&limit=50': { body: { audit_events: [], has_more: false, offset: 0, limit: 50 } },
    })
    await wrapper!.get('input[aria-label="规则名称"]').setValue('转账')
    await wrapper!.get('[data-testid="audit-filters"]').trigger('submit')
    await flushPromises()
    expect(api.count('GET /api/audit-events?rule_query=%E8%BD%AC%E8%B4%A6&limit=50')).toBe(1)
  })

  it('展示调用方 API Key 归属并支持按 Key 查询过滤', async () => {
    const api = await mountAudit({
      'GET /api/audit-events?limit=50': { body: { audit_events: [event], has_more: false, offset: 0, limit: 50 } },
      'GET /api/audit-events?api_key_id=7&limit=50': { body: { audit_events: [event], has_more: false, offset: 0, limit: 50 } },
      'GET /api/api-keys': { body: { api_keys: [{ id: 7, name: '默认网关Key', status: 'active' }] } },
    })

    const rowText = wrapper!.get('.audit-row-1').text()
    expect(rowText).toContain('默认网关Key')

    await wrapper!.get('[data-testid="audit-expand-1"]').trigger('click')
    await flushPromises()
    expect(new DOMWrapper(document.body.querySelector('[data-testid="audit-detail-1"]')!).text()).toContain('默认网关Key')

    // 切换过滤选中 Key 7 后提交查询
    const select = wrapper!.get('[data-testid="audit-filter-apikey"]')
    ;(select.element as HTMLSelectElement).value = '7'
    await select.trigger('change')
    await wrapper!.get('[data-testid="audit-filters"]').trigger('submit')
    await flushPromises()
    expect(api.count('GET /api/audit-events?api_key_id=7&limit=50')).toBe(1)
  })

  it('无权拉取密钥列表或选中已删除Key返回空列表时仍保留筛选选中项且不重复拼接ID', async () => {
    const unnamedDeletedEvent = {
      ...event,
      id: 2,
      api_key_id: 99,
      api_key_name: '',
    }
    const api = await mountAudit({
      'GET /api/audit-events?limit=50': { body: { audit_events: [unnamedDeletedEvent], has_more: false, offset: 0, limit: 50 } },
      'GET /api/audit-events?api_key_id=99&limit=50': { body: { audit_events: [], has_more: false, offset: 0, limit: 50 } },
    })

    // 未命名 Key 应显示为 #99，不得出现 #99 (#99)
    const selectEl = wrapper!.get('[data-testid="audit-filter-apikey"]').element as HTMLSelectElement
    const optText = Array.from(selectEl.options).find((o) => o.value === '99')?.textContent
    expect(optText).toBe('#99')

    // 选中 99 并查询出空列表后，选中项与文案仍保留，不再跳回“全部 Key”
    selectEl.value = '99'
    await wrapper!.get('[data-testid="audit-filter-apikey"]').trigger('change')
    await wrapper!.get('[data-testid="audit-filters"]').trigger('submit')
    await flushPromises()
    expect(api.count('GET /api/audit-events?api_key_id=99&limit=50')).toBe(1)
    expect((wrapper!.get('[data-testid="audit-filter-apikey"]').element as HTMLSelectElement).value).toBe('99')
    expect(wrapper!.text()).toContain('没有匹配的审计事件')
  })

  it('展示保留天数摘要并可打开保留与外发设置抽屉', async () => {
    const api = await mountAudit({
      'GET /api/audit-events?limit=50': { body: { audit_events: [], has_more: false, offset: 0, limit: 50 } },
      'GET /api/config/audit-settings': {
        body: { capture_triggered_payload: false, retention_long_days: 180, retention_short_days: 3 },
      },
      'GET /api/audit-gc/status': { body: { status: { last_status: 'idle', last_trigger: '', last_deleted_long: 0, last_deleted_short: 0, last_deleted_payloads: 0, last_duration_ms: 0, last_error_type: '' } } },
      'GET /api/config/telemetry': { body: { telemetry: { mode: 'disabled', export_scope: 'hit_only', include_payloads: true, max_payload_bytes: 262144, otlp_endpoint: '', otlp_signal: 'traces', otlp_encoding: 'protobuf', otlp_header_names: [], langfuse_base_url: '', langfuse_public_key: '', has_langfuse_secret: false, langfuse_export_scores: false } } },
      'GET /api/telemetry/status': { body: { status: { mode: 'disabled', queue_depth: 0, queue_capacity: 1024, exported_total: 0, export_failed_total: 0, export_dropped_total: 0, score_exported_total: 0, score_failed_total: 0, last_error_type: '' } } },
    })
    expect(wrapper!.text()).toContain('长期 180 天 / 短期 3 天')
    await wrapper!.get('[data-testid="open-audit-settings"]').trigger('click')
    await flushPromises()
    expect(api.count('GET /api/config/telemetry')).toBe(1)
    expect(document.body.textContent).toContain('外部采集外发')
  })
})

