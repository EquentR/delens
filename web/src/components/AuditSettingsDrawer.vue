<script setup lang="ts">
import { ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import {
  configApi,
  type AuditGCStatus,
  type AuditSettings,
  type OTLPEncoding,
  type OTLPSignal,
  type TelemetryMode,
  type TelemetrySavePayload,
  type TelemetryScope,
  type TelemetryStatus,
  type TelemetryTestResult,
} from '../api/config'
import { errorMessage } from '../utils/errors'

const props = defineProps<{
  modelValue: boolean
  auditSettings: AuditSettings
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  'updated:auditSettings': [value: AuditSettings]
}>()

interface HeaderRow {
  name: string
  value: string
  kept: boolean
}

const loading = ref(false)
const savingRetention = ref(false)
const runningGC = ref(false)
const savingTelemetry = ref(false)
const testingTelemetry = ref(false)

const retentionLongDays = ref<number | string>(180)
const retentionShortDays = ref<number | string>(3)
const gcStatus = ref<AuditGCStatus | null>(null)

const telemetryStatus = ref<TelemetryStatus | null>(null)
const telemetryLoadError = ref('')
const testResult = ref<TelemetryTestResult | null>(null)

const telForm = ref({
  mode: 'disabled' as TelemetryMode,
  export_scope: 'hit_only' as TelemetryScope,
  include_payloads: true,
  max_payload_bytes: 262144 as number | string,
  otlp_endpoint: '',
  otlp_signal: 'traces' as OTLPSignal,
  otlp_encoding: 'protobuf' as OTLPEncoding,
  langfuse_base_url: '',
  langfuse_public_key: '',
  langfuse_secret_key: '',
  has_langfuse_secret: false,
  clear_langfuse_secret: false,
  langfuse_export_scores: false,
})
const headerRows = ref<HeaderRow[]>([])
const headersDirty = ref(false)

watch(
  () => props.auditSettings,
  (v) => {
    retentionLongDays.value = v.retention_long_days ?? 180
    retentionShortDays.value = v.retention_short_days ?? 3
  },
  { immediate: true, deep: true },
)

watch(
  () => props.modelValue,
  (open) => {
    if (open) {
      loadAll()
    }
  },
  { immediate: true },
)

async function loadAll() {
  if (loading.value) return
  loading.value = true
  testResult.value = null
  telemetryLoadError.value = ''
  try {
    const [gcRes, statusRes] = await Promise.all([
      configApi.getAuditGCStatus().catch(() => null),
      configApi.getTelemetryStatus().catch(() => null),
    ])
    if (gcRes?.status) gcStatus.value = gcRes.status
    if (statusRes?.status) telemetryStatus.value = statusRes.status

    try {
      const telRes = await configApi.getTelemetry()
      if (telRes?.telemetry) applyTelemetry(telRes.telemetry)
    } catch (err) {
      telemetryLoadError.value = `加载外部采集配置失败：${errorMessage(err)}`
    }
  } finally {
    loading.value = false
  }
}

function applyTelemetry(t: Awaited<ReturnType<typeof configApi.getTelemetry>>['telemetry']) {
  telForm.value.mode = t.mode
  telForm.value.export_scope = t.export_scope
  telForm.value.include_payloads = t.include_payloads
  telForm.value.max_payload_bytes = t.max_payload_bytes || 262144
  telForm.value.otlp_endpoint = t.otlp_endpoint
  telForm.value.otlp_signal = t.otlp_signal
  telForm.value.otlp_encoding = t.otlp_encoding
  telForm.value.langfuse_base_url = t.langfuse_base_url
  telForm.value.langfuse_public_key = t.langfuse_public_key
  telForm.value.langfuse_secret_key = ''
  telForm.value.has_langfuse_secret = t.has_langfuse_secret
  telForm.value.clear_langfuse_secret = false
  telForm.value.langfuse_export_scores = t.langfuse_export_scores
  headerRows.value = (t.otlp_header_names ?? []).map((name) => ({ name, value: '', kept: true }))
  headersDirty.value = false
}

function parseValidDays(raw: number | string): number | null {
  const s = String(raw).trim()
  if (s === '') return null
  const n = Number(s)
  if (!Number.isInteger(n) || n < 0 || n > 3650) return null
  return n
}

async function saveRetention() {
  if (savingRetention.value) return
  const longDays = parseValidDays(retentionLongDays.value)
  const shortDays = parseValidDays(retentionShortDays.value)
  if (longDays === null || shortDays === null) {
    ElMessage.error('保留天数必须是 0 到 3650 之间的整数')
    return
  }
  savingRetention.value = true
  try {
    const saved = await configApi.setAuditSettings({
      capture_triggered_payload: props.auditSettings.capture_triggered_payload,
      retention_long_days: longDays,
      retention_short_days: shortDays,
    })
    emit('updated:auditSettings', {
      capture_triggered_payload: saved.capture_triggered_payload,
      retention_long_days: saved.retention_long_days,
      retention_short_days: saved.retention_short_days,
    })
    ElMessage.success('审计保留策略已保存')
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    savingRetention.value = false
  }
}

async function runGCNow() {
  if (runningGC.value) return
  runningGC.value = true
  try {
    const res = await configApi.runAuditGC()
    gcStatus.value = res.status
    ElMessage.success(
      `清理完成：长期 ${res.result.deleted_long} 条，短期 ${res.result.deleted_short} 条，载荷 ${res.result.deleted_payloads} 条`,
    )
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    runningGC.value = false
  }
}

function addHeader() {
  headersDirty.value = true
  headerRows.value.push({ name: '', value: '', kept: false })
}

function removeHeader(idx: number) {
  headersDirty.value = true
  headerRows.value.splice(idx, 1)
}

function onEditHeaderName(row: HeaderRow) {
  headersDirty.value = true
  row.kept = false
}

function onEditHeaderValue(row: HeaderRow) {
  headersDirty.value = true
  row.kept = false
}

function parseValidMaxPayloadBytes(raw: number | string): number | null {
  const s = String(raw).trim()
  if (s === '') return null
  const n = Number(s)
  if (!Number.isInteger(n) || n < 1024 || n > 1048576) return null
  return n
}

function buildTelemetryPayload(): TelemetrySavePayload {
  const f = telForm.value
  const payload: TelemetrySavePayload = {
    mode: f.mode,
    export_scope: f.export_scope,
    include_payloads: f.include_payloads,
    max_payload_bytes: Number(f.max_payload_bytes),
    otlp_endpoint: f.otlp_endpoint.trim(),
    otlp_signal: f.otlp_signal,
    otlp_encoding: f.otlp_encoding,
    langfuse_base_url: f.langfuse_base_url.trim(),
    langfuse_public_key: f.langfuse_public_key.trim(),
    langfuse_export_scores: f.langfuse_export_scores,
  }
  if (headersDirty.value) {
    const map: Record<string, string | null> = {}
    for (const row of headerRows.value) {
      const name = row.name.trim()
      if (!name) continue
      map[name] = row.kept && row.value === '' ? null : row.value
    }
    payload.otlp_headers = map
  }
  if (f.clear_langfuse_secret) {
    payload.langfuse_secret_key = ''
  } else if (f.langfuse_secret_key.trim() !== '') {
    payload.langfuse_secret_key = f.langfuse_secret_key.trim()
  }
  return payload
}

async function saveTelemetry() {
  if (savingTelemetry.value || telemetryLoadError.value) return
  if (telForm.value.mode !== 'disabled' && parseValidMaxPayloadBytes(telForm.value.max_payload_bytes) === null) {
    ElMessage.error('单字段截断上限必须是 1024 到 1048576 之间的整数')
    return
  }
  savingTelemetry.value = true
  try {
    const res = await configApi.saveTelemetry(buildTelemetryPayload())
    applyTelemetry(res.telemetry)
    const statusRes = await configApi.getTelemetryStatus().catch(() => null)
    if (statusRes?.status) telemetryStatus.value = statusRes.status
    ElMessage.success('外部审计采集配置已保存并热生效')
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    savingTelemetry.value = false
  }
}

async function testTelemetry() {
  if (testingTelemetry.value) return
  if (telForm.value.mode !== 'disabled' && parseValidMaxPayloadBytes(telForm.value.max_payload_bytes) === null) {
    ElMessage.error('单字段截断上限必须是 1024 到 1048576 之间的整数')
    return
  }
  testingTelemetry.value = true
  testResult.value = null
  try {
    const res = await configApi.testTelemetry(buildTelemetryPayload())
    testResult.value = res.result
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    testingTelemetry.value = false
  }
}

async function refreshStatus() {
  const [gcRes, statusRes] = await Promise.all([
    configApi.getAuditGCStatus().catch(() => null),
    configApi.getTelemetryStatus().catch(() => null),
  ])
  if (gcRes?.status) gcStatus.value = gcRes.status
  if (statusRes?.status) telemetryStatus.value = statusRes.status
}

function formatTime(v?: string | null) {
  return v ? new Date(v).toLocaleString('zh-CN') : '—'
}
</script>

<template>
  <el-drawer
    :model-value="modelValue"
    title="审计保留策略与外部采集设置"
    size="620px"
    destroy-on-close
    @update:model-value="(v: boolean) => emit('update:modelValue', v)"
  >
    <div v-loading="loading" class="settings-sections">
      <section class="panel" data-testid="retention-gc-panel">
        <div class="panel-head">
          <h3>分层保留与分开 GC</h3>
          <el-button size="small" @click="refreshStatus">刷新状态</el-button>
        </div>
        <p class="muted desc">
          命中（规则命中、分类触发、降级与跳过）归为长期层级，其余归为短期层级；<code>0</code> 表示禁用自动 GC，触发载荷子表跟随长期保留期。
        </p>

        <el-form label-width="150px" size="small">
          <el-form-item label="长期日志保留天数">
            <el-input
              v-model.number="retentionLongDays"
              type="number"
              min="0"
              max="3650"
              style="width: 160px"
              data-testid="retention-long-days"
            />
          </el-form-item>
          <el-form-item label="短期日志保留天数">
            <el-input
              v-model.number="retentionShortDays"
              type="number"
              min="0"
              max="3650"
              style="width: 160px"
              data-testid="retention-short-days"
            />
          </el-form-item>
          <el-form-item>
            <el-button type="primary" :loading="savingRetention" data-testid="save-retention-btn" @click="saveRetention">
              保存保留天数
            </el-button>
            <el-button :loading="runningGC" data-testid="run-gc-btn" @click="runGCNow">立即执行 GC</el-button>
          </el-form-item>
        </el-form>

        <div v-if="gcStatus" class="status-box" data-testid="gc-status-box">
          <span>状态：<strong>{{ gcStatus.last_status || 'idle' }}</strong>（{{ gcStatus.last_trigger || '—' }}）</span>
          <span>最近清理：长期 {{ gcStatus.last_deleted_long }} / 短期 {{ gcStatus.last_deleted_short }} / 载荷 {{ gcStatus.last_deleted_payloads }}</span>
          <span>最近执行：{{ formatTime(gcStatus.last_run_at) }}（{{ gcStatus.last_duration_ms }} ms）</span>
          <span v-if="gcStatus.last_error_type">最近错误：{{ gcStatus.last_error_type }}</span>
        </div>
      </section>

      <section class="panel" data-testid="telemetry-panel">
        <div class="panel-head">
          <h3>外部采集外发（OTLP / Langfuse）</h3>
        </div>
        <p class="muted desc">
          经独立异步有界队列外发，永不阻塞主链路或本地审计写库；同一时刻仅启用一种采集目标。
        </p>

        <el-alert
          v-if="telemetryLoadError"
          type="error"
          :title="telemetryLoadError"
          :closable="false"
          show-icon
          style="margin-bottom: 12px"
          data-testid="telemetry-load-error"
        />

        <el-form label-width="150px" size="small">
          <el-form-item label="采集目标">
            <el-radio-group v-model="telForm.mode" data-testid="telemetry-mode">
              <el-radio-button value="disabled">关闭</el-radio-button>
              <el-radio-button value="otlp">通用 OTLP (HTTP)</el-radio-button>
              <el-radio-button value="langfuse">Langfuse</el-radio-button>
            </el-radio-group>
          </el-form-item>

          <template v-if="telForm.mode !== 'disabled'">
            <el-form-item label="外发范围">
              <el-radio-group v-model="telForm.export_scope">
                <el-radio value="hit_only">仅命中（与长期保留一致）</el-radio>
                <el-radio value="all">全部请求</el-radio>
              </el-radio-group>
            </el-form-item>

            <el-form-item label="外发原文与判别载荷">
              <el-switch v-model="telForm.include_payloads" />
              <span class="muted inline-tip">包含原请求（含提示词）、注入后上游请求与上游判别结果；自动剥离鉴权头并截断。</span>
            </el-form-item>

            <el-form-item label="单字段截断上限(字节)">
              <el-input v-model.number="telForm.max_payload_bytes" type="number" min="1024" max="1048576" style="width: 180px" />
            </el-form-item>
          </template>

          <template v-if="telForm.mode === 'otlp'">
            <el-form-item label="OTLP 端点 URL">
              <el-input v-model="telForm.otlp_endpoint" placeholder="https://collector.example.com:4318" />
            </el-form-item>
            <el-form-item label="信号类型">
              <el-select v-model="telForm.otlp_signal" style="width: 160px">
                <el-option label="Traces (/v1/traces)" value="traces" />
                <el-option label="Logs (/v1/logs)" value="logs" />
              </el-select>
            </el-form-item>
            <el-form-item label="编码格式">
              <el-select v-model="telForm.otlp_encoding" style="width: 160px">
                <el-option label="Protobuf" value="protobuf" />
                <el-option label="JSON" value="json" />
              </el-select>
            </el-form-item>
            <el-form-item label="自定义 Headers">
              <div class="headers-editor">
                <div v-for="(row, idx) in headerRows" :key="idx" class="header-row">
                  <el-input v-model="row.name" placeholder="Header 名称" style="width: 150px" @input="onEditHeaderName(row)" />
                  <el-input
                    v-model="row.value"
                    type="password"
                    show-password
                    :placeholder="row.kept ? '已保留旧值（修改将覆盖）' : 'Header 值'"
                    style="width: 190px"
                    @input="onEditHeaderValue(row)"
                  />
                  <el-button link type="danger" @click="removeHeader(idx)">删除</el-button>
                </div>
                <el-button size="small" @click="addHeader">+ 添加 Header</el-button>
              </div>
            </el-form-item>
          </template>

          <template v-if="telForm.mode === 'langfuse'">
            <el-form-item label="Langfuse Base URL">
              <el-input v-model="telForm.langfuse_base_url" placeholder="https://cloud.langfuse.com" />
            </el-form-item>
            <el-form-item label="Public Key">
              <el-input v-model="telForm.langfuse_public_key" placeholder="pk-lf-..." />
            </el-form-item>
            <el-form-item label="Secret Key">
              <div class="secret-row">
                <el-input
                  v-model="telForm.langfuse_secret_key"
                  type="password"
                  show-password
                  :placeholder="telForm.has_langfuse_secret && !telForm.clear_langfuse_secret ? '已加密保存（留空保留）' : 'sk-lf-...'"
                  style="width: 240px"
                  @input="telForm.clear_langfuse_secret = false"
                />
                <el-button
                  v-if="telForm.has_langfuse_secret"
                  size="small"
                  link
                  type="warning"
                  @click="telForm.clear_langfuse_secret = !telForm.clear_langfuse_secret; telForm.langfuse_secret_key = ''"
                >
                  {{ telForm.clear_langfuse_secret ? '取消清空' : '清空密钥' }}
                </el-button>
              </div>
            </el-form-item>
            <el-form-item label="转换 Score">
              <el-switch v-model="telForm.langfuse_export_scores" />
              <span class="muted inline-tip">将 QuestionResults 异步上报至 /api/public/scores</span>
            </el-form-item>
          </template>

          <el-form-item>
            <el-button type="primary" :disabled="Boolean(telemetryLoadError)" :loading="savingTelemetry" data-testid="save-telemetry-btn" @click="saveTelemetry">
              保存外发配置
            </el-button>
            <el-button
              v-if="telForm.mode !== 'disabled'"
              :loading="testingTelemetry"
              data-testid="test-telemetry-btn"
              @click="testTelemetry"
            >
              发送测试事件
            </el-button>
          </el-form-item>
        </el-form>

        <el-alert
          v-if="testResult"
          :type="testResult.ok ? 'success' : 'error'"
          :title="`${testResult.message}（HTTP ${testResult.status_code || '—'} · ${testResult.latency_ms} ms）`"
          :closable="false"
          show-icon
          style="margin-bottom: 10px"
          data-testid="telemetry-test-result"
        />

        <div v-if="telemetryStatus" class="status-box" data-testid="telemetry-status-box">
          <span>队列深度：<strong>{{ telemetryStatus.queue_depth }} / {{ telemetryStatus.queue_capacity }}</strong></span>
          <span>外发成功/失败/丢弃：<strong>{{ telemetryStatus.exported_total }}</strong> / {{ telemetryStatus.export_failed_total }} / {{ telemetryStatus.export_dropped_total }}</span>
          <span>Score 成功/失败：<strong>{{ telemetryStatus.score_exported_total }}</strong> / {{ telemetryStatus.score_failed_total }}</span>
          <span v-if="telemetryStatus.last_error_type">最近错误：{{ telemetryStatus.last_error_type }} ({{ formatTime(telemetryStatus.last_error_at) }})</span>
        </div>
      </section>
    </div>
  </el-drawer>
</template>

<style scoped>
.settings-sections { display: flex; flex-direction: column; gap: 16px; }
.panel {
  border: 1px solid var(--el-border-color-light, #e4e7ed);
  border-radius: 8px;
  padding: 14px 16px;
}
.panel-head { display: flex; justify-content: space-between; align-items: center; margin-bottom: 6px; }
.panel-head h3 { margin: 0; font-size: 1rem; }
.desc { margin: 0 0 12px; font-size: 0.85em; }
.inline-tip { margin-left: 8px; font-size: 0.82em; }
.status-box {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 0.85em;
  padding: 8px 10px;
  border-radius: 6px;
  background: var(--el-fill-color-light, #f5f7fa);
}
.headers-editor { display: flex; flex-direction: column; gap: 6px; width: 100%; }
.header-row { display: flex; gap: 6px; align-items: center; }
.secret-row { display: flex; gap: 8px; align-items: center; }
</style>
