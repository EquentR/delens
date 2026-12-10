import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, type MockHandler, type MockReply } from '../test/mockApi'
import AuditSettingsDrawer from './AuditSettingsDrawer.vue'

let wrapper: VueWrapper | undefined

async function mountDrawer(
  routes: Record<string, MockReply | MockHandler>,
  initialAuditSettings = { capture_triggered_payload: false, retention_long_days: 180, retention_short_days: 3 },
) {
  const api = mockApi({
    'GET /api/audit-gc/status': {
      body: {
        status: {
          last_run_at: '2026-12-10T10:00:00Z',
          last_trigger: 'scheduled',
          last_status: 'succeeded',
          last_deleted_long: 2,
          last_deleted_short: 15,
          last_deleted_payloads: 1,
          last_duration_ms: 42,
          last_error_type: '',
        },
      },
    },
    'GET /api/config/telemetry': {
      body: {
        telemetry: {
          mode: 'disabled',
          export_scope: 'hit_only',
          include_payloads: true,
          max_payload_bytes: 262144,
          otlp_endpoint: '',
          otlp_signal: 'traces',
          otlp_encoding: 'protobuf',
          otlp_header_names: [],
          langfuse_base_url: '',
          langfuse_public_key: '',
          has_langfuse_secret: false,
          langfuse_export_scores: false,
        },
      },
    },
    'GET /api/telemetry/status': {
      body: {
        status: {
          mode: 'disabled',
          queue_depth: 0,
          queue_capacity: 1024,
          exported_total: 0,
          export_failed_total: 0,
          export_dropped_total: 0,
          score_exported_total: 0,
          score_failed_total: 0,
          last_error_type: '',
        },
      },
    },
    ...routes,
  })
  wrapper = mount(AuditSettingsDrawer, {
    props: {
      modelValue: true,
      auditSettings: initialAuditSettings,
    },
    attachTo: document.body,
  })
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

describe('审计保留与外发设置抽屉', () => {
  it('展示长短期保留天数并支持保存与立即执行 GC', async () => {
    const api = await mountDrawer({
      'PUT /api/config/audit-settings': {
        body: {
          capture_triggered_payload: false,
          retention_long_days: 90,
          retention_short_days: 7,
          saved: true,
        },
      },
      'POST /api/audit-gc/run': {
        body: {
          result: {
            trigger: 'manual',
            deleted_long: 3,
            deleted_short: 20,
            deleted_payloads: 2,
            duration_ms: 18,
          },
          status: {
            last_run_at: '2026-12-10T11:30:00Z',
            last_trigger: 'manual',
            last_status: 'succeeded',
            last_deleted_long: 3,
            last_deleted_short: 20,
            last_deleted_payloads: 2,
            last_duration_ms: 18,
            last_error_type: '',
          },
        },
      },
    })

    const findInput = (id: string) => {
      const el = document.body.querySelector(`[data-testid="${id}"]`) as HTMLElement
      return (el.tagName === 'INPUT' ? el : el.querySelector('input')) as HTMLInputElement
    }
    const longInput = findInput('retention-long-days')
    const shortInput = findInput('retention-short-days')
    expect(longInput.value).toBe('180')
    expect(shortInput.value).toBe('3')

    longInput.value = '90'
    longInput.dispatchEvent(new Event('input'))
    longInput.dispatchEvent(new Event('change'))
    shortInput.value = '7'
    shortInput.dispatchEvent(new Event('input'))
    shortInput.dispatchEvent(new Event('change'))
    await flushPromises()

    ;(document.body.querySelector('[data-testid="save-retention-btn"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('PUT /api/config/audit-settings')).toBe(1)

    ;(document.body.querySelector('[data-testid="run-gc-btn"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/audit-gc/run')).toBe(1)
    expect(document.body.textContent).toContain('20')
  })

  it('支持 Langfuse 配置、密钥留空保留、测试连接与队列指标展示', async () => {
    const api = await mountDrawer({
      'GET /api/config/telemetry': {
        body: {
          telemetry: {
            mode: 'langfuse',
            export_scope: 'hit_only',
            include_payloads: true,
            max_payload_bytes: 262144,
            otlp_endpoint: '',
            otlp_signal: 'traces',
            otlp_encoding: 'protobuf',
            otlp_header_names: [],
            langfuse_base_url: 'https://cloud.langfuse.com',
            langfuse_public_key: 'pk-old',
            has_langfuse_secret: true,
            langfuse_export_scores: true,
          },
        },
      },
      'GET /api/telemetry/status': {
        body: {
          status: {
            mode: 'langfuse',
            queue_depth: 2,
            queue_capacity: 1024,
            exported_total: 120,
            export_failed_total: 1,
            export_dropped_total: 0,
            score_exported_total: 240,
            score_failed_total: 0,
            last_error_type: '',
          },
        },
      },
      'POST /api/config/telemetry/test': {
        body: {
          result: {
            ok: true,
            status_code: 200,
            latency_ms: 35,
            error_type: '',
            message: '测试事件发送成功',
          },
        },
      },
      'PUT /api/config/telemetry': (call) => {
        const body = call.body as Record<string, unknown>
        // 未输入新 secret 时应保持 undefined/null（留空保留旧密文）。
        expect(body.langfuse_secret_key).toBeUndefined()
        return {
          body: {
            telemetry: {
              mode: 'langfuse',
              export_scope: 'hit_only',
              include_payloads: true,
              max_payload_bytes: 262144,
              otlp_endpoint: '',
              otlp_signal: 'traces',
              otlp_encoding: 'protobuf',
              otlp_header_names: [],
              langfuse_base_url: 'https://cloud.langfuse.com',
              langfuse_public_key: 'pk-old',
              has_langfuse_secret: true,
              langfuse_export_scores: true,
            },
            saved: true,
          },
        }
      },
    })

    expect(document.body.textContent).toContain('120')
    expect(document.body.textContent).toContain('240')

    ;(document.body.querySelector('[data-testid="test-telemetry-btn"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/config/telemetry/test')).toBe(1)
    expect(document.body.textContent).toContain('测试事件发送成功')

    ;(document.body.querySelector('[data-testid="save-telemetry-btn"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('PUT /api/config/telemetry')).toBe(1)
  })

  it('空保留天数不会被静默当成 0 提交，且读取外发配置失败时禁止保存覆盖', async () => {
    const api = await mountDrawer({
      'GET /api/config/telemetry': { status: 500, body: { error: { code: 'internal_error', message: '解密失败' } } },
      'PUT /api/config/audit-settings': { body: { capture_triggered_payload: false, retention_long_days: 180, retention_short_days: 3, saved: true } },
    })

    expect(document.body.querySelector('[data-testid="telemetry-load-error"]')?.textContent).toContain('解密失败')
    const saveTelBtn = document.body.querySelector('[data-testid="save-telemetry-btn"]') as HTMLButtonElement
    expect(saveTelBtn.disabled).toBe(true)

    const findInput = (id: string) => {
      const el = document.body.querySelector(`[data-testid="${id}"]`) as HTMLElement
      return (el.tagName === 'INPUT' ? el : el.querySelector('input')) as HTMLInputElement
    }
    const longInput = findInput('retention-long-days')
    longInput.value = ''
    longInput.dispatchEvent(new Event('input'))
    await flushPromises()

    ;(document.body.querySelector('[data-testid="save-retention-btn"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('PUT /api/config/audit-settings')).toBe(0)
  })
})
