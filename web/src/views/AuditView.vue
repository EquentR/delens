<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { accessApi } from '../api/access'
import { auditApi, type AuditEvent, type AuditPayload } from '../api/audit'
import { configApi, type AuditSettings, type Category, type Rule } from '../api/config'
import AppLayout from '../components/AppLayout.vue'
import AuditSettingsDrawer from '../components/AuditSettingsDrawer.vue'
import { errorMessage } from '../utils/errors'
import {
  AUDIT_REASON_LABEL,
  AUDIT_STATE_LABEL,
  categoryName,
  distributionItems,
  formatProb,
  levelLabel,
  matchedRuleItems,
  optionLabel,
  resultSummary,
} from '../utils/auditFormat'

const events = ref<AuditEvent[]>([])
const loading = ref(false)
const error = ref('')
const hasMore = ref(false)

const traceID = ref('')
const protocol = ref('')
const routeState = ref('')
const categoryCode = ref('')
const apiKeyID = ref('')
const probFilter = ref('') // '' | 'triggered' | '0.5' | '0.7' | '0.8' | '0.9' | '0.95'
const ruleQuery = ref('')
const timeRange = ref<[Date, Date] | null>(null)
const limit = 50
const offset = ref(0)

const knownApiKeys = ref<Record<number, string>>({})

function rememberApiKeys(items: Array<{ id?: number | null; name?: string }>) {
  const next = { ...knownApiKeys.value }
  let changed = false
  for (const item of items) {
    if (!item.id || item.id <= 0) continue
    const cleanName = item.name?.trim() ?? ''
    if (!(item.id in next) || (cleanName && !next[item.id])) {
      next[item.id] = cleanName
      changed = true
    }
  }
  if (changed) {
    knownApiKeys.value = next
  }
}

const apiKeyOptions = computed(() => {
  const map = new Map<number, string>()
  for (const [rawID, name] of Object.entries(knownApiKeys.value)) {
    map.set(Number(rawID), name)
  }
  const selectedID = apiKeyID.value ? Number(apiKeyID.value) : 0
  if (selectedID > 0 && !map.has(selectedID)) {
    map.set(selectedID, '')
  }
  return Array.from(map.entries())
    .sort((a, b) => a[0] - b[0])
    .map(([id, name]) => ({ id, name }))
})

function formatApiKey(id?: number | null, name?: string) {
  if (!id) return '—'
  return name ? `${name} (#${id})` : `#${id}`
}

const drawerVisible = ref(false)
const current = ref<AuditEvent | null>(null)
const payloadLoading = ref(false)
const currentPayload = ref<AuditPayload | null>(null)

// 管理员可选元数据映射：老数据规则词反查、分类中文名与选项/等级标签展示
const ruleMap = ref<Record<string, Rule>>({})
const categoryList = ref<Category[]>([])
const categoryMap = ref<Record<string, Category>>({})
const auditSettingsLoaded = ref(false)
const captureTriggeredPayload = ref(false)
const retentionLongDays = ref(180)
const retentionShortDays = ref(3)
const savingAuditSettings = ref(false)
const settingsDrawerVisible = ref(false)

const TIME_SHORTCUTS = [
  {
    text: '近 1 小时',
    value: () => {
      const end = new Date()
      return [new Date(end.getTime() - 3600 * 1000), end]
    },
  },
  {
    text: '近 24 小时',
    value: () => {
      const end = new Date()
      return [new Date(end.getTime() - 24 * 3600 * 1000), end]
    },
  },
  {
    text: '近 7 天',
    value: () => {
      const end = new Date()
      return [new Date(end.getTime() - 7 * 24 * 3600 * 1000), end]
    },
  },
]

const PROB_OPTIONS = [
  { label: '仅触发阈值', value: 'triggered' },
  { label: '概率 ≥ 50%', value: '0.5' },
  { label: '概率 ≥ 70%', value: '0.7' },
  { label: '概率 ≥ 80%', value: '0.8' },
  { label: '概率 ≥ 90%', value: '0.9' },
  { label: '概率 ≥ 95%', value: '0.95' },
]

onMounted(() => {
  load(true)
  loadMetadata()
})

async function loadMetadata() {
  const [rulesRes, catsRes, settingsRes, keysRes] = await Promise.all([
    configApi.listRules().catch(() => null),
    configApi.listCategories().catch(() => null),
    configApi.getAuditSettings().catch(() => null),
    accessApi.listKeys().catch(() => null),
  ])
  if (rulesRes?.rules) {
    const m: Record<string, Rule> = {}
    for (const r of rulesRes.rules) m[r.id] = r
    ruleMap.value = m
  }
  if (catsRes?.categories) {
    categoryList.value = catsRes.categories
    const m: Record<string, Category> = {}
    for (const c of catsRes.categories) m[c.code] = c
    categoryMap.value = m
  }
  if (settingsRes && typeof settingsRes.capture_triggered_payload === 'boolean') {
    captureTriggeredPayload.value = settingsRes.capture_triggered_payload
    retentionLongDays.value = settingsRes.retention_long_days ?? 180
    retentionShortDays.value = settingsRes.retention_short_days ?? 3
    auditSettingsLoaded.value = true
  }
  if (keysRes?.api_keys) {
    rememberApiKeys(keysRes.api_keys)
  }
}

async function onToggleCapturePayload(next: boolean) {
  if (savingAuditSettings.value) return
  const prev = captureTriggeredPayload.value
  savingAuditSettings.value = true
  try {
    await configApi.setAuditSettings({
      capture_triggered_payload: next,
    })
    captureTriggeredPayload.value = next
    ElMessage.success(next ? '已开启：命中分类阈值时将留存请求内容' : '已关闭：不再留存触发请求的原始内容')
  } catch (err) {
    captureTriggeredPayload.value = prev
    ElMessage.error(errorMessage(err))
  } finally {
    savingAuditSettings.value = false
  }
}

async function load(reset: boolean) {
  if (loading.value) return
  loading.value = true
  error.value = ''
  if (reset) offset.value = 0
  try {
    const triggeredOnly = probFilter.value === 'triggered' ? true : undefined
    const minProb =
      probFilter.value && probFilter.value !== 'triggered' ? Number(probFilter.value) : undefined
    const since = timeRange.value?.[0] ? timeRange.value[0].toISOString() : undefined
    const until = timeRange.value?.[1] ? timeRange.value[1].toISOString() : undefined

    const res = await auditApi.list({
      trace_id: traceID.value.trim() || undefined,
      protocol: protocol.value || undefined,
      route_state: routeState.value || undefined,
      category_code: categoryCode.value || undefined,
      api_key_id: apiKeyID.value ? Number(apiKeyID.value) : undefined,
      triggered_only: triggeredOnly,
      min_probability: minProb,
      since,
      until,
      rule_query: ruleQuery.value.trim() || undefined,
      limit,
      offset: offset.value,
    })
    events.value = res.audit_events
    rememberApiKeys(res.audit_events.map((ev) => ({ id: ev.api_key_id, name: ev.api_key_name })))
    hasMore.value = res.has_more
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

function resetFilters() {
  traceID.value = ''
  protocol.value = ''
  routeState.value = ''
  categoryCode.value = ''
  apiKeyID.value = ''
  probFilter.value = ''
  ruleQuery.value = ''
  timeRange.value = null
  load(true)
}

function nextPage() {
  offset.value += limit
  load(false)
}
function prevPage() {
  offset.value = Math.max(0, offset.value - limit)
  load(false)
}

function hasTriggered(e: AuditEvent): boolean {
  return (e.question_results ?? []).some((q) => q.triggered)
}

async function openDetail(e: AuditEvent) {
  current.value = e
  currentPayload.value = null
  drawerVisible.value = true
  if (hasTriggered(e) && e.trace_id) {
    payloadLoading.value = true
    try {
      const res = await auditApi.getPayload(e.trace_id)
      if (current.value?.id === e.id) {
        currentPayload.value = res.payload
      }
    } catch {
      // 未开启留存或非管理员无权查看时静默跳过
    } finally {
      if (current.value?.id === e.id) {
        payloadLoading.value = false
      }
    }
  }
}

const formattedPayload = computed(() => {
  const raw = currentPayload.value?.request_body
  if (!raw) return ''
  try {
    return JSON.stringify(JSON.parse(raw), null, 2)
  } catch {
    return raw
  }
})

async function copyPayload() {
  if (!formattedPayload.value) return
  try {
    await navigator.clipboard.writeText(formattedPayload.value)
    ElMessage.success('已复制请求内容')
  } catch {
    ElMessage.error('复制失败，请手动选中复制')
  }
}

function onAuditSettingsUpdated(next: AuditSettings) {
  captureTriggeredPayload.value = next.capture_triggered_payload
  retentionLongDays.value = next.retention_long_days ?? retentionLongDays.value
  retentionShortDays.value = next.retention_short_days ?? retentionShortDays.value
}

function formatTime(v: string) {
  return v ? new Date(v).toLocaleString('zh-CN') : '—'
}
</script>

<template>
  <AppLayout>
    <h1>审计</h1>
    <p class="lead">检索决策请求的审计事件。默认仅记录结构化的路由、规则词与分类判定概率摘要，不留存敏感原文。</p>

    <section v-if="auditSettingsLoaded" class="card audit-setting-bar" data-testid="audit-payload-setting">
      <div class="setting-left">
        <strong>命中分类阈值时留存完整请求内容</strong>
        <span class="muted">
          默认关闭；仅当显式开启且自定义分类触发高风险阈值时，将请求体（上限 64 KiB）写入独立子表供管理员复盘。当前本地保留：长期 {{ retentionLongDays }} 天 / 短期 {{ retentionShortDays }} 天。
        </span>
      </div>
      <div class="setting-actions">
        <el-button size="small" data-testid="open-audit-settings" @click="settingsDrawerVisible = true">保留与外发设置</el-button>
        <el-switch
          :model-value="captureTriggeredPayload"
          :loading="savingAuditSettings"
          data-testid="toggle-capture-payload"
          @change="(v: string | number | boolean) => onToggleCapturePayload(Boolean(v))"
        />
      </div>
    </section>

    <AuditSettingsDrawer
      v-model="settingsDrawerVisible"
      :audit-settings="{
        capture_triggered_payload: captureTriggeredPayload,
        retention_long_days: retentionLongDays,
        retention_short_days: retentionShortDays,
      }"
      @updated:audit-settings="onAuditSettingsUpdated"
    />

    <section class="card">
      <el-form :inline="true" data-testid="audit-filters" @submit.prevent="load(true)">
        <el-form-item label="trace id">
          <el-input v-model="traceID" clearable placeholder="trace id" style="width: 180px" aria-label="trace id" />
        </el-form-item>
        <el-form-item label="协议">
          <el-select v-model="protocol" clearable placeholder="全部协议" style="width: 130px" aria-label="协议">
            <el-option label="systemone" value="systemone" />
            <el-option label="decisions" value="decisions" />
          </el-select>
        </el-form-item>
        <el-form-item label="路由状态">
          <el-select v-model="routeState" clearable placeholder="全部状态" style="width: 150px" aria-label="路由状态">
            <el-option v-for="(label, key) in AUDIT_STATE_LABEL" :key="key" :label="label" :value="key" />
          </el-select>
        </el-form-item>
        <el-form-item label="分类">
          <el-select
            v-model="categoryCode"
            clearable
            filterable
            placeholder="全部分类"
            style="width: 160px"
            aria-label="分类"
            data-testid="audit-filter-category"
          >
            <el-option
              v-for="cat in categoryList"
              :key="cat.code"
              :label="`${cat.name} (${cat.code})`"
              :value="cat.code"
            />
          </el-select>
        </el-form-item>
        <el-form-item label="调用方 Key">
          <select v-model="apiKeyID" class="audit-native-select" aria-label="调用方 Key" data-testid="audit-filter-apikey">
            <option value="">全部 Key</option>
            <option v-for="k in apiKeyOptions" :key="k.id" :value="String(k.id)">{{ formatApiKey(k.id, k.name) }}</option>
          </select>
        </el-form-item>
        <el-form-item label="概率阈值">
          <el-select
            v-model="probFilter"
            clearable
            placeholder="全部概率"
            style="width: 145px"
            aria-label="概率阈值"
            data-testid="audit-filter-prob"
          >
            <el-option v-for="opt in PROB_OPTIONS" :key="opt.value" :label="opt.label" :value="opt.value" />
          </el-select>
        </el-form-item>
        <el-form-item label="规则名称">
          <el-input
            v-model="ruleQuery"
            clearable
            placeholder="规则词或 ID（模糊匹配）"
            style="width: 190px"
            aria-label="规则名称"
            data-testid="audit-filter-rule"
          />
        </el-form-item>
        <el-form-item label="时间范围">
          <el-date-picker
            v-model="timeRange"
            type="datetimerange"
            range-separator="至"
            start-placeholder="开始时间"
            end-placeholder="结束时间"
            :shortcuts="TIME_SHORTCUTS"
            style="width: 340px"
            data-testid="audit-filter-time"
          />
        </el-form-item>
        <el-form-item>
          <el-button type="primary" native-type="submit" :loading="loading">{{ loading ? '查询中…' : '查询' }}</el-button>
          <el-button data-testid="audit-reset" @click="resetFilters">重置</el-button>
        </el-form-item>
      </el-form>

      <el-alert v-if="error" type="error" show-icon :closable="false" role="alert" style="margin-bottom: 0.75rem">
        <template #title>
          {{ error }}
          <el-button size="small" @click="load(false)">重试</el-button>
        </template>
      </el-alert>

      <el-table
        v-loading="loading"
        :data="events"
        row-key="id"
        :row-class-name="({ row }: { row: AuditEvent }) => `audit-row-${row.id}`"
        @row-click="openDetail"
      >
        <template #empty>
          <span data-testid="audit-empty">没有匹配的审计事件。</span>
        </template>
        <el-table-column label="时间" min-width="160">
          <template #default="{ row }">{{ formatTime(row.created_at) }}</template>
        </el-table-column>
        <el-table-column label="trace id" min-width="180">
          <template #default="{ row }"><code>{{ row.trace_id }}</code></template>
        </el-table-column>
        <el-table-column prop="protocol" label="协议" width="105" />
        <el-table-column label="调用方 Key" min-width="140">
          <template #default="{ row }">{{ formatApiKey(row.api_key_id, row.api_key_name) }}</template>
        </el-table-column>
        <el-table-column label="路由状态" min-width="125">
          <template #default="{ row }">{{ AUDIT_STATE_LABEL[row.route_state] ?? row.route_state }}</template>
        </el-table-column>
        <el-table-column label="命中规则" min-width="150">
          <template #default="{ row }">
            <template v-if="matchedRuleItems(row, ruleMap).length > 0">
              <el-tag
                v-for="item in matchedRuleItems(row, ruleMap)"
                :key="item.id"
                size="small"
                type="warning"
                style="margin: 2px 4px 2px 0"
                :title="`规则 ID: ${item.id}`"
              >
                {{ item.pattern || item.id }}
              </el-tag>
            </template>
            <span v-else>—</span>
          </template>
        </el-table-column>
        <el-table-column label="关联分类 / 概率" min-width="210">
          <template #default="{ row }">
            <template v-if="row.question_results && row.question_results.length > 0">
              <el-tag
                v-for="q in row.question_results"
                :key="q.code"
                size="small"
                :type="q.triggered ? 'danger' : q.degraded ? 'warning' : 'info'"
                style="margin: 2px 4px 2px 0"
              >
                {{ resultSummary(q, categoryMap) }}
              </el-tag>
            </template>
            <template v-else-if="row.category_codes && row.category_codes.length > 0">
              <el-tag
                v-for="code in row.category_codes"
                :key="code"
                size="small"
                type="info"
                style="margin: 2px 4px 2px 0"
              >
                {{ categoryName(code, categoryMap) }}
              </el-tag>
            </template>
            <span v-else>—</span>
          </template>
        </el-table-column>
        <el-table-column label="降级" width="70">
          <template #default="{ row }">{{ row.fallback ? '是' : '否' }}</template>
        </el-table-column>
        <el-table-column label="操作" width="80" fixed="right">
          <template #default="{ row }">
            <el-button size="small" link type="primary" :data-testid="`audit-expand-${row.id}`" @click.stop="openDetail(row)">详情</el-button>
          </template>
        </el-table-column>
      </el-table>

      <div v-if="events.length > 0" class="pager">
        <el-button size="small" :disabled="offset === 0" @click="prevPage">上一页</el-button>
        <span class="muted">第 {{ Math.floor(offset / limit) + 1 }} 页</span>
        <el-button size="small" :disabled="!hasMore" data-testid="audit-next" @click="nextPage">下一页</el-button>
      </div>
    </section>

    <el-drawer v-model="drawerVisible" title="审计事件详情" size="560px" destroy-on-close>
      <div v-if="current" :data-testid="`audit-detail-${current.id}`">
        <el-descriptions :column="1" border>
          <el-descriptions-item label="trace id"><code>{{ current.trace_id }}</code></el-descriptions-item>
          <el-descriptions-item label="时间">{{ formatTime(current.created_at) }}</el-descriptions-item>
          <el-descriptions-item label="协议">{{ current.protocol }}</el-descriptions-item>
          <el-descriptions-item label="调用方 Key">{{ formatApiKey(current.api_key_id, current.api_key_name) }}</el-descriptions-item>
          <el-descriptions-item label="路由状态">{{ AUDIT_STATE_LABEL[current.route_state] ?? current.route_state }}</el-descriptions-item>
          <el-descriptions-item label="路由原因">{{ AUDIT_REASON_LABEL[current.route_reason] ?? (current.route_reason || '—') }}</el-descriptions-item>
          <el-descriptions-item label="命中规则">
            <template v-if="matchedRuleItems(current, ruleMap).length > 0">
              <div v-for="item in matchedRuleItems(current, ruleMap)" :key="item.id" class="rule-detail-item">
                <el-tag size="small" type="warning">{{ item.pattern || item.id }}</el-tag>
                <code v-if="item.pattern" class="muted rule-id-sub">{{ item.id }}</code>
              </div>
            </template>
            <span v-else>—</span>
          </el-descriptions-item>
          <el-descriptions-item label="关联分类">
            <template v-if="current.category_codes.length > 0">
              <el-tag
                v-for="code in current.category_codes"
                :key="code"
                size="small"
                type="info"
                style="margin-right: 6px"
              >
                {{ categoryName(code, categoryMap) }} ({{ code }})
              </el-tag>
            </template>
            <span v-else>—</span>
          </el-descriptions-item>
          <el-descriptions-item label="调用方原题答案来源">
            <span data-testid="audit-answer-sources">
              上游 {{ current.caller_questions_forwarded ?? 0 }} 题 · 分类接管 {{ current.caller_questions_replaced ?? 0 }} 题 · 档案合成 {{ current.caller_questions_synthesized ?? 0 }} 题
            </span>
          </el-descriptions-item>
          <el-descriptions-item label="上游模型">{{ current.upstream_model || '—' }}</el-descriptions-item>
          <el-descriptions-item label="降级">{{ current.fallback ? '是' : '否' }}</el-descriptions-item>
          <el-descriptions-item label="延迟">{{ current.latency_ms }} ms</el-descriptions-item>
          <el-descriptions-item label="保留层级">{{ current.retention_tier }}</el-descriptions-item>
          <el-descriptions-item label="问题结果摘要">
            <div v-if="current.question_results.length > 0" class="qr-list" data-testid="audit-question-results">
              <div v-for="q in current.question_results" :key="q.code" class="qr-card">
                <div class="qr-head">
                  <strong>{{ categoryName(q.code, categoryMap) }}</strong>
                  <code class="muted">{{ q.code }}</code>
                  <el-tag size="small" :type="q.triggered ? 'danger' : 'success'">
                    {{ q.triggered ? '触发阈值' : '未触发' }}
                  </el-tag>
                  <el-tag v-if="q.degraded" size="small" type="warning">降级</el-tag>
                </div>
                <div class="qr-meta">
                  <span>类型：{{ q.kind }}<template v-if="q.source_type"> ({{ q.source_type }})</template></span>
                  <span v-if="q.kind === 'binary'">判定概率：<strong>{{ formatProb(q.probability) }}</strong></span>
                  <span v-else-if="q.kind === 'categorical'">选中项：<strong>{{ optionLabel(q.code, q.option_index, categoryMap) }}</strong></span>
                  <span v-else-if="q.kind === 'ordinal'">选中等级：<strong>{{ levelLabel(q.code, q.level, categoryMap) }}</strong></span>
                </div>
                <div v-if="distributionItems(q, categoryMap).length > 0" class="qr-dist">
                  <span
                    v-for="d in distributionItems(q, categoryMap)"
                    :key="d.label"
                    class="qr-dist-pill"
                    :class="{ selected: d.selected }"
                  >
                    {{ d.label }}: {{ d.prob }}
                  </span>
                </div>
              </div>
            </div>
            <span v-else>—</span>
          </el-descriptions-item>
        </el-descriptions>

        <div v-if="payloadLoading" class="payload-box muted">正在加载触发留存内容…</div>
        <div v-else-if="currentPayload" class="payload-box" data-testid="audit-captured-payload">
          <div class="payload-head">
            <strong>触发阈值留存内容</strong>
            <div>
              <el-tag v-if="currentPayload.truncated" size="small" type="warning" style="margin-right: 8px">已截断（64 KiB 上限）</el-tag>
              <el-button size="small" link type="primary" @click="copyPayload">复制</el-button>
            </div>
          </div>
          <pre class="payload-pre">{{ formattedPayload }}</pre>
        </div>
      </div>
    </el-drawer>
  </AppLayout>
</template>

<style scoped>
.mono { font-family: ui-monospace, monospace; font-size: 0.85em; word-break: break-all; }
.pager { display: flex; gap: 0.75rem; align-items: center; margin-top: 0.75rem; }
.audit-setting-bar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 1rem;
  margin-bottom: 1rem;
}
.setting-left {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}
.setting-actions {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-shrink: 0;
}
.rule-detail-item {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  margin-bottom: 4px;
}
.rule-id-sub { font-size: 0.85em; }
.qr-list { display: flex; flex-direction: column; gap: 8px; }
.qr-card {
  border: 1px solid var(--el-border-color-lighter, #ebeef5);
  border-radius: 6px;
  padding: 8px 10px;
  background: var(--el-fill-color-blank, #fff);
}
.qr-head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 4px;
}
.qr-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  font-size: 0.9em;
}
.qr-dist {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 6px;
}
.qr-dist-pill {
  font-size: 0.82em;
  padding: 2px 6px;
  border-radius: 4px;
  background: var(--el-fill-color-light, #f5f7fa);
}
.qr-dist-pill.selected {
  font-weight: 600;
  background: var(--el-color-primary-light-9, #ecf5ff);
  color: var(--el-color-primary, #409eff);
}
.payload-box {
  margin-top: 14px;
  border: 1px solid var(--el-border-color-light, #e4e7ed);
  border-radius: 6px;
  padding: 10px 12px;
}
.payload-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
}
.payload-pre {
  margin: 0;
  max-height: 320px;
  overflow: auto;
  padding: 8px 10px;
  border-radius: 4px;
  background: var(--el-fill-color-light, #f5f7fa);
  font-family: ui-monospace, monospace;
  font-size: 0.82em;
  white-space: pre-wrap;
  word-break: break-all;
}
.audit-native-select {
  height: 32px;
  min-width: 155px;
  padding: 0 8px;
  border: 1px solid var(--el-border-color, #dcdfe6);
  border-radius: 4px;
  background: var(--el-bg-color, #ffffff);
  color: var(--el-text-color-regular, #606266);
  font-size: 13px;
}
</style>
