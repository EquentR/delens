<script setup lang="ts">
import { onMounted, ref, computed } from 'vue'
import { auditApi, type AuditEvent, type Overview } from '../api/audit'
import { accessApi, type ApiKeyMeta } from '../api/access'
import { configApi, type Category, type Rule } from '../api/config'
import AppLayout from '../components/AppLayout.vue'
import { errorMessage } from '../utils/errors'
import { AUDIT_STATE_LABEL, matchedRuleItems, resultSummary } from '../utils/auditFormat'
import { ElMessage } from 'element-plus'

const overview = ref<Overview | null>(null)
const callerKeys = ref<ApiKeyMeta[]>([])
const triggeredEvents = ref<AuditEvent[]>([])
const ruleMap = ref<Record<string, Rule>>({})
const categoryMap = ref<Record<string, Category>>({})
const error = ref('')
const loading = ref(true)

const STATE_LABEL: Record<string, string> = {
  HIT_UPSTREAM: '规则命中',
  MISS_SAMPLED_UPSTREAM: '盲测采样',
  MISS_BYPASS: '短路',
  MISS_FORWARD: '转发',
  UPSTREAM_FALLBACK: '降级',
}

const STATE_COLOR: Record<string, string> = {
  HIT_UPSTREAM: '#d97706',
  MISS_SAMPLED_UPSTREAM: '#2457d6',
  MISS_BYPASS: '#16a34a',
  MISS_FORWARD: '#64748b',
  UPSTREAM_FALLBACK: '#dc2626',
}

const activeKeys = computed(() => callerKeys.value.filter((k) => k.status === 'active'))
const activeKeysCount = computed(() => activeKeys.value.length)

const enabledRulesCount = computed(() => Object.values(ruleMap.value).filter((r) => r.enabled).length)
const activeInjectCategoriesCount = computed(
  () => Object.values(categoryMap.value).filter((c) => c.enabled && c.inject).length,
)
const alwaysInjectCategoriesCount = computed(
  () => Object.values(categoryMap.value).filter((c) => c.enabled && c.inject && c.always_inject).length,
)

const bypassStats = computed(() => {
  const total = overview.value?.audit?.total ?? 0
  const bypassed = overview.value?.audit?.by_state?.MISS_BYPASS ?? 0
  const rate = total > 0 ? `${((bypassed / total) * 100).toFixed(1)}%` : '—'
  const pct = total > 0 ? Math.round((bypassed / total) * 100) : 0
  return { total, bypassed, rate, pct }
})

const auditBreakdown = computed(() => {
  const byState = overview.value?.audit?.by_state ?? {}
  const total = overview.value?.audit?.total ?? 0
  return Object.entries(byState)
    .filter(([, n]) => n > 0)
    .map(([state, count]) => ({
      state,
      label: STATE_LABEL[state] ?? state,
      count,
      pct: total > 0 ? Math.max(4, Math.round((count / total) * 100)) : 0,
      color: STATE_COLOR[state] ?? '#94a3b8',
    }))
})

onMounted(load)

async function load() {
  loading.value = true
  error.value = ''
  try {
    const [overviewRes, keysRes, auditRes, rulesRes, catsRes] = await Promise.all([
      auditApi.overview(),
      accessApi.listKeys().catch(() => ({ api_keys: [] as ApiKeyMeta[] })),
      auditApi.list({ triggered_only: true, limit: 10 }).catch(() => null),
      configApi.listRules().catch(() => null),
      configApi.listCategories().catch(() => null),
    ])
    overview.value = overviewRes
    callerKeys.value = keysRes.api_keys
    triggeredEvents.value = auditRes?.audit_events ?? []
    if (rulesRes?.rules) {
      const m: Record<string, Rule> = {}
      for (const r of rulesRes.rules) m[r.id] = r
      ruleMap.value = m
    }
    if (catsRes?.categories) {
      const m: Record<string, Category> = {}
      for (const c of catsRes.categories) m[c.code] = c
      categoryMap.value = m
    }
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

function triggeredResults(e: AuditEvent) {
  return (e.question_results ?? []).filter((q) => q.triggered)
}

function upstreamLabel(u: { configured: boolean; total_accounts?: number; usable_accounts?: number; error?: string }) {
  if (u.error) return '读取失败'
  if ((u.total_accounts ?? 0) === 0 && !u.configured) return '未配置'
  return `可用 ${u.usable_accounts ?? 0}/${u.total_accounts ?? 0}`
}

function upstreamTone(u: { configured: boolean; open_breakers?: number; error?: string }): 'danger' | 'warning' | 'info' | 'success' {
  if (u.error) return 'danger'
  if ((u.open_breakers ?? 0) > 0) return 'warning'
  if (!u.configured) return 'info'
  return 'success'
}

function copyToClipboard(text: string) {
  navigator.clipboard.writeText(text)
  ElMessage.success('已复制到剪贴板')
}

function formatTime(value: string | null | undefined) {
  return value ? new Date(value).toLocaleString('zh-CN') : '—'
}

function getHostInfo() {
  if (typeof window === 'undefined') return 'localhost:5173'
  return `${window.location.hostname}:${window.location.port || 5173}`
}
</script>

<template>
  <AppLayout>
    <!-- 控制台顶部状态栏 -->
    <div class="console-header">
      <div class="console-header__title">
        <div class="console-header__eyebrow">
          <span
            class="status-dot"
            :class="overview?.snapshot?.ready ? 'status-dot--ok' : 'status-dot--warn'"
          />
          <span>{{ overview?.snapshot?.ready ? '网关运行中' : '等待快照就绪' }}</span>
          <span v-if="overview?.generated_at" class="sep">·</span>
          <span v-if="overview?.generated_at" class="muted">更新于 {{ formatTime(overview.generated_at) }}</span>
        </div>
        <h1>运行总览</h1>
      </div>
      <div class="console-header__actions">
        <el-button size="small" :loading="loading" @click="load">刷新状态</el-button>
      </div>
    </div>

    <p v-if="error" class="alert" role="alert">
      {{ error }}
      <button class="btn btn--small" type="button" @click="load">重试</button>
    </p>
    <div v-else-if="loading && !overview" class="console-loading muted">正在加载运行状态…</div>

    <div v-else-if="overview" class="console-body">
      <!-- 配置告警横幅（仅存在异常时展示） -->
      <el-alert
        v-if="overview.snapshot?.warnings?.length"
        type="warning"
        show-icon
        :closable="false"
        :title="`配置加载告警：${overview.snapshot.warnings.join('；')}`"
      />

      <!-- 顶部四格核心遥测面板 -->
      <div class="telemetry-strip">
        <!-- 1. 成本节省（本地短路率 + 生效策略概览） -->
        <section class="panel panel--metric" data-testid="overview-savings">
          <div class="panel__label">
            <span>成本节省 · 本地短路率</span>
            <span class="pill pill--ok">近 {{ overview.audit?.window_hours ?? 24 }} 小时</span>
          </div>
          <div class="panel__kpi">{{ bypassStats.rate }}</div>
          <div class="savings-bar" aria-hidden="true">
            <span class="savings-bar__fill" :style="{ width: `${bypassStats.pct}%` }" />
          </div>
          <div class="panel__sub">
            已省 <strong>{{ bypassStats.bypassed }}</strong> / {{ bypassStats.total }} 次上游调用
          </div>
          <div class="policy-chips">
            <router-link to="/config/rules" class="policy-chip">启用规则 {{ enabledRulesCount }}</router-link>
            <router-link to="/config/categories" class="policy-chip">
              注入分类 {{ activeInjectCategoriesCount }}<template v-if="alwaysInjectCategoriesCount > 0">（始终 {{ alwaysInjectCategoriesCount }}）</template>
            </router-link>
          </div>
        </section>

        <!-- 2. 近期审计 -->
        <section class="panel panel--metric" data-testid="overview-audit">
          <div class="panel__label">
            <span>近期审计</span>
            <span class="pill pill--neutral">近 {{ overview.audit?.window_hours ?? 24 }} 小时</span>
          </div>
          <p v-if="overview.audit?.error" class="panel__warn">{{ overview.audit.error }}</p>
          <template v-else>
            <div class="panel__kpi" data-testid="audit-total">{{ overview.audit?.total ?? 0 }}</div>
            <div v-if="auditBreakdown.length > 0" class="audit-bar" aria-hidden="true">
              <span
                v-for="item in auditBreakdown"
                :key="item.state"
                class="audit-bar__seg"
                :style="{ width: `${item.pct}%`, backgroundColor: item.color }"
                :title="`${item.label}：${item.count}`"
              />
            </div>
            <ul class="audit-legend">
              <li v-for="(n, state) in overview.audit?.by_state ?? {}" :key="state">
                <span class="legend-dot" :style="{ backgroundColor: STATE_COLOR[state] ?? '#94a3b8' }" />
                <span>{{ STATE_LABEL[state] ?? state }}：<strong>{{ n }}</strong></span>
              </li>
              <li v-if="Object.keys(overview.audit?.by_state ?? {}).length === 0" class="muted">暂无审计事件</li>
            </ul>
          </template>
        </section>

        <!-- 3. 上游配置 -->
        <section class="panel panel--metric" data-testid="overview-upstreams">
          <div class="panel__label">
            <span>决策上游</span>
            <router-link to="/access" class="panel__mini-link">配置</router-link>
          </div>
          <ul class="upstream-list">
            <li v-for="u in overview.upstreams ?? []" :key="u.protocol" class="upstream-row">
              <code class="proto-badge">{{ u.protocol }}</code>
              <div class="upstream-row__right">
                <el-tag size="small" :type="upstreamTone(u)" effect="light">{{ upstreamLabel(u) }}</el-tag>
                <el-tag v-if="(u.open_breakers ?? 0) > 0" size="small" type="danger" effect="light">熔断 {{ u.open_breakers }}</el-tag>
                <el-tag v-else-if="(u.half_open_breakers ?? 0) > 0" size="small" type="warning" effect="light">半开 {{ u.half_open_breakers }}</el-tag>
                <span v-if="u.has_credential" class="cred-chip" title="已配置上游凭证">凭证✓</span>
              </div>
            </li>
            <li v-if="(overview.upstreams ?? []).length === 0" class="muted">无数据</li>
          </ul>
        </section>

        <!-- 4. 调用方接入 -->
        <section class="panel panel--metric" data-testid="overview-callers">
          <div class="panel__label">
            <span>调用方接入</span>
            <span class="pill pill--primary">可用密钥 {{ activeKeysCount }}</span>
          </div>
          <div class="endpoint-box">
            <div class="endpoint-row">
              <span class="endpoint-k">地址</span>
              <code class="endpoint-v">{{ getHostInfo() }}</code>
            </div>
            <div class="endpoint-row">
              <span class="endpoint-k">入口</span>
              <code class="endpoint-v">POST /v1/{protocol}</code>
            </div>
            <div class="endpoint-row">
              <span class="endpoint-k">认证</span>
              <code class="endpoint-v">Authorization: Bearer dlns-…</code>
            </div>
          </div>
        </section>
      </div>

      <!-- 主工作区：最近命中分类阈值 Top 10 -->
      <section class="panel panel--table" data-testid="overview-triggered-audit">
        <div class="panel__head">
          <div class="panel__head-left">
            <span class="status-dot status-dot--danger" />
            <h2>最近命中阈值</h2>
            <span class="count-badge">近 10 条</span>
          </div>
          <router-link to="/audit" class="panel__link" data-testid="overview-audit-link">前往审计页 →</router-link>
        </div>
        <el-table :data="triggeredEvents" row-key="id" size="small" stripe style="width: 100%">
          <template #empty>
            <span class="muted">暂无分类触发阈值的审计事件。</span>
          </template>
          <el-table-column label="时间" min-width="155">
            <template #default="{ row }">{{ formatTime(row.created_at) }}</template>
          </el-table-column>
          <el-table-column label="trace id" min-width="175">
            <template #default="{ row }"><code class="mono-id">{{ row.trace_id }}</code></template>
          </el-table-column>
          <el-table-column prop="protocol" label="协议" width="100" />
          <el-table-column label="路由状态" min-width="120">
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
              <span v-else class="muted">—</span>
            </template>
          </el-table-column>
          <el-table-column label="触发分类 / 概率" min-width="210">
            <template #default="{ row }">
              <template v-if="triggeredResults(row).length > 0">
                <el-tag
                  v-for="q in triggeredResults(row)"
                  :key="q.code"
                  size="small"
                  type="danger"
                  style="margin: 2px 4px 2px 0"
                >
                  {{ resultSummary(q, categoryMap) }}
                </el-tag>
              </template>
              <span v-else class="muted">—</span>
            </template>
          </el-table-column>
          <el-table-column label="降级" width="68" align="center">
            <template #default="{ row }">
              <el-tag v-if="row.fallback" size="small" type="danger" effect="plain">是</el-tag>
              <span v-else class="muted">否</span>
            </template>
          </el-table-column>
        </el-table>
      </section>

      <!-- 调用方密钥面板 -->
      <section class="panel panel--table" data-testid="overview-keys">
        <div class="panel__head">
          <div class="panel__head-left">
            <h2>调用方密钥</h2>
            <span class="count-badge">{{ activeKeysCount }} 个启用</span>
          </div>
          <router-link to="/access" class="panel__link">管理密钥 →</router-link>
        </div>
        <div v-if="activeKeys.length > 0">
          <el-table :data="activeKeys" size="small" stripe style="width: 100%">
            <el-table-column prop="id" label="ID" width="80" />
            <el-table-column prop="name" label="名称" min-width="180" show-overflow-tooltip />
            <el-table-column prop="created_at" label="创建时间" width="180">
              <template #default="{ row }">{{ formatTime(row.created_at) }}</template>
            </el-table-column>
            <el-table-column label="操作" width="110" align="center">
              <template #default="{ row }">
                <!-- B1：只复制后端返回的真实明文；明文不可用时引导到接入页，绝不伪造。 -->
                <button v-if="row.key" class="btn btn--small" type="button" @click="() => copyToClipboard(row.key)">
                  复制
                </button>
                <router-link v-else to="/access" class="panel__mini-link">查看</router-link>
              </template>
            </el-table-column>
          </el-table>
        </div>
        <p v-else class="panel__empty muted">暂无可用密钥，请在 <router-link to="/access">接入</router-link> 页面创建。</p>
      </section>
    </div>
  </AppLayout>
</template>

<style scoped>
/* 顶部控制台标题栏 */
.console-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-end;
  gap: 16px;
  padding-bottom: 16px;
  margin-bottom: 20px;
  border-bottom: 1px solid var(--c-border);
}

.console-header__eyebrow {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 0.8125rem;
  font-weight: 500;
  color: var(--c-muted);
  margin-bottom: 4px;
}

.console-header__title h1 {
  margin: 0;
  font-size: 1.5rem;
  letter-spacing: -0.01em;
}

.sep {
  opacity: 0.4;
}

.console-loading {
  padding: 40px 0;
  text-align: center;
}

.console-body {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

/* 状态点 */
.status-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  display: inline-block;
  flex-shrink: 0;
}

.status-dot--ok {
  background: #16a34a;
  box-shadow: 0 0 0 3px rgba(22, 163, 74, 0.16);
}

.status-dot--warn {
  background: #d97706;
  box-shadow: 0 0 0 3px rgba(217, 119, 6, 0.16);
}

.status-dot--danger {
  background: #dc2626;
  box-shadow: 0 0 0 3px rgba(220, 38, 38, 0.14);
}

/* 四格核心遥测条 */
.telemetry-strip {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 14px;
}

@media (max-width: 1120px) {
  .telemetry-strip {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

@media (max-width: 640px) {
  .telemetry-strip {
    grid-template-columns: 1fr;
  }
}

/* 控制台面板基类 */
.panel {
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: 10px;
  box-shadow: 0 1px 2px rgba(16, 24, 40, 0.04);
}

.panel--metric {
  padding: 16px 18px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.panel--table {
  overflow: hidden;
}

.panel__label {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--c-muted);
  letter-spacing: 0.01em;
}

.panel__kpi {
  font-size: 1.875rem;
  font-weight: 700;
  line-height: 1.1;
  color: var(--c-text);
  font-variant-numeric: tabular-nums;
  letter-spacing: -0.02em;
}

.kpi-prefix {
  font-size: 1.125rem;
  font-weight: 600;
  color: var(--c-muted);
  margin-right: 2px;
}

.panel__sub {
  font-size: 0.8125rem;
  color: var(--c-muted);
}

.panel__warn {
  margin: 0;
  padding: 6px 8px;
  border-radius: 6px;
  font-size: 0.8125rem;
  color: var(--c-danger);
  background: var(--c-danger-bg);
}

/* 徽章 */
.pill {
  display: inline-flex;
  align-items: center;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 0.75rem;
  font-weight: 600;
}

.pill--ok {
  color: var(--c-success);
  background: var(--c-success-bg);
}

.pill--warn {
  color: #9a3412;
  background: #ffedd5;
}

.pill--primary {
  color: var(--c-primary);
  background: rgba(36, 87, 214, 0.1);
}

.pill--neutral {
  color: var(--c-muted);
  background: #f1f5f9;
}

/* 成本节省进度条与策略速览胶囊 */
.savings-bar {
  height: 6px;
  border-radius: 999px;
  background: #eef2f6;
  overflow: hidden;
}

.savings-bar__fill {
  display: block;
  height: 100%;
  border-radius: 999px;
  background: linear-gradient(90deg, #16a34a, #22c55e);
  transition: width 0.25s ease;
}

.policy-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 2px;
}

.policy-chip {
  font-size: 0.75rem;
  font-weight: 500;
  color: var(--c-text);
  background: #f8fafc;
  border: 1px solid #e2e8f0;
  padding: 2px 8px;
  border-radius: 5px;
  text-decoration: none;
  transition: border-color 0.15s ease, color 0.15s ease;
}

.policy-chip:hover {
  border-color: var(--c-primary);
  color: var(--c-primary);
}

/* 审计分布堆叠条与图例 */
.audit-bar {
  display: flex;
  height: 6px;
  border-radius: 999px;
  overflow: hidden;
  background: #eef2f6;
  gap: 1px;
}

.audit-bar__seg {
  height: 100%;
  transition: width 0.25s ease;
}

.audit-legend {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-wrap: wrap;
  gap: 6px 12px;
  font-size: 0.78rem;
  color: var(--c-muted);
}

.audit-legend li {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}

.audit-legend strong {
  color: var(--c-text);
  font-variant-numeric: tabular-nums;
}

.legend-dot {
  width: 7px;
  height: 7px;
  border-radius: 2px;
  flex-shrink: 0;
}

/* 上游协议列表 */
.upstream-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.upstream-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  padding: 7px 10px;
  border-radius: 6px;
  background: #f8fafc;
  border: 1px solid #eef2f6;
}

.upstream-row__right {
  display: flex;
  align-items: center;
  gap: 6px;
}

.proto-badge {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--c-text);
}

.cred-chip {
  font-size: 0.72rem;
  font-weight: 600;
  color: var(--c-success);
  background: var(--c-success-bg);
  padding: 1px 6px;
  border-radius: 4px;
}

/* 调用方接入端点 */
.endpoint-box {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.endpoint-row {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 0.8rem;
}

.endpoint-k {
  width: 30px;
  flex-shrink: 0;
  color: var(--c-muted);
}

.endpoint-v {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 0.78rem;
  color: var(--c-text);
  background: #f8fafc;
  border: 1px solid #eef2f6;
  padding: 2px 7px;
  border-radius: 4px;
}

/* 表格面板头部 */
.panel__head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  padding: 14px 18px;
  background: #fafbfc;
  border-bottom: 1px solid #eef2f6;
}

.panel__head-left {
  display: flex;
  align-items: center;
  gap: 8px;
}

.panel__head h2 {
  margin: 0;
  font-size: 0.975rem;
  font-weight: 600;
  color: var(--c-text);
}

.count-badge {
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--c-muted);
  background: #eef2f6;
  padding: 1px 8px;
  border-radius: 999px;
}

.panel__link {
  font-size: 0.8125rem;
  font-weight: 500;
  color: var(--c-primary);
  text-decoration: none;
}

.panel__link:hover {
  text-decoration: underline;
}

.panel__mini-link {
  font-size: 0.78rem;
  font-weight: 500;
  color: var(--c-primary);
  text-decoration: none;
}

.panel__mini-link:hover {
  text-decoration: underline;
}

.panel__empty {
  margin: 0;
  padding: 20px 18px;
}

.mono-id {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 0.8125rem;
}

.ok {
  color: var(--c-success);
}

.warn {
  color: var(--c-danger);
}
</style>
