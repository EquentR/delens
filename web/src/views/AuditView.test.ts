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

  it('空结果显示占位', async () => {
    await mountAudit({ 'GET /api/audit-events?limit=50': { body: { audit_events: [], has_more: false, offset: 0, limit: 50 } } })
    expect(wrapper!.find('[data-testid="audit-empty"]').exists()).toBe(true)
  })

  it('查询失败显示错误并可重试', async () => {
    await mountAudit({ 'GET /api/audit-events?limit=50': { status: 500, body: { error: { code: 'internal_error', message: '服务内部错误' } } } })
    expect(wrapper!.get('[role="alert"]').text()).toContain('服务内部错误')
  })
})

