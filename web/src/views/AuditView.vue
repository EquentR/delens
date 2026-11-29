<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { auditApi, type AuditEvent } from '../api/audit'
import AppLayout from '../components/AppLayout.vue'
import { errorMessage } from '../utils/errors'

const events = ref<AuditEvent[]>([])
const loading = ref(false)
const error = ref('')
const hasMore = ref(false)

const traceID = ref('')
const protocol = ref('')
const routeState = ref('')
const limit = 50
const offset = ref(0)

const drawerVisible = ref(false)
const current = ref<AuditEvent | null>(null)

const STATE_LABEL: Record<string, string> = {
  HIT_UPSTREAM: '规则命中·上游',
  MISS_SAMPLED_UPSTREAM: '盲测采样·上游',
  MISS_BYPASS: '短路',
  MISS_FORWARD: '转发',
  UPSTREAM_FALLBACK: '上游降级',
}

onMounted(() => load(true))

async function load(reset: boolean) {
  if (loading.value) return
  loading.value = true
  error.value = ''
  if (reset) offset.value = 0
  try {
    const res = await auditApi.list({
      trace_id: traceID.value.trim() || undefined,
      protocol: protocol.value || undefined,
      route_state: routeState.value || undefined,
      limit,
      offset: offset.value,
    })
    events.value = res.audit_events
    hasMore.value = res.has_more
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

function nextPage() {
  offset.value += limit
  load(false)
}
function prevPage() {
  offset.value = Math.max(0, offset.value - limit)
  load(false)
}

function openDetail(e: AuditEvent) {
  current.value = e
  drawerVisible.value = true
}

function formatTime(v: string) {
  return v ? new Date(v).toLocaleString('zh-CN') : '—'
}
</script>

<template>
  <AppLayout>
    <h1>审计</h1>
    <p class="lead">检索决策请求的审计事件。原始请求文本与完整上游响应不会写入审计，因此这里只展示结构化的路由与命中摘要。</p>

    <section class="card">
      <el-form :inline="true" data-testid="audit-filters" @submit.prevent="load(true)">
        <el-form-item label="trace id">
          <el-input v-model="traceID" clearable placeholder="trace id" aria-label="trace id" />
        </el-form-item>
        <el-form-item label="协议">
          <el-select v-model="protocol" clearable placeholder="全部协议" style="width: 160px" aria-label="协议">
            <el-option label="systemone" value="systemone" />
            <el-option label="decisions" value="decisions" />
          </el-select>
        </el-form-item>
        <el-form-item label="路由状态">
          <el-select v-model="routeState" clearable placeholder="全部状态" style="width: 180px" aria-label="路由状态">
            <el-option v-for="(label, key) in STATE_LABEL" :key="key" :label="label" :value="key" />
          </el-select>
        </el-form-item>
        <el-form-item>
          <el-button type="primary" native-type="submit" :loading="loading">{{ loading ? '查询中…' : '查询' }}</el-button>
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
        <el-table-column label="时间" min-width="170">
          <template #default="{ row }">{{ formatTime(row.created_at) }}</template>
        </el-table-column>
        <el-table-column label="trace id" min-width="200">
          <template #default="{ row }"><code>{{ row.trace_id }}</code></template>
        </el-table-column>
        <el-table-column prop="protocol" label="协议" width="110" />
        <el-table-column label="路由状态" min-width="130">
          <template #default="{ row }">{{ STATE_LABEL[row.route_state] ?? row.route_state }}</template>
        </el-table-column>
        <el-table-column label="命中规则" min-width="120">
          <template #default="{ row }">{{ row.matched_rule_ids.length > 0 ? row.matched_rule_ids.join('、') : '—' }}</template>
        </el-table-column>
        <el-table-column label="降级" width="80">
          <template #default="{ row }">{{ row.fallback ? '是' : '否' }}</template>
        </el-table-column>
        <el-table-column label="操作" width="90" fixed="right">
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

    <el-drawer v-model="drawerVisible" title="审计事件详情" size="480px" destroy-on-close>
      <el-descriptions v-if="current" :column="1" border :data-testid="`audit-detail-${current.id}`">
        <el-descriptions-item label="trace id"><code>{{ current.trace_id }}</code></el-descriptions-item>
        <el-descriptions-item label="时间">{{ formatTime(current.created_at) }}</el-descriptions-item>
        <el-descriptions-item label="协议">{{ current.protocol }}</el-descriptions-item>
        <el-descriptions-item label="路由状态">{{ STATE_LABEL[current.route_state] ?? current.route_state }}</el-descriptions-item>
        <el-descriptions-item label="路由原因">{{ current.route_reason || '—' }}</el-descriptions-item>
        <el-descriptions-item label="命中规则">{{ current.matched_rule_ids.length > 0 ? current.matched_rule_ids.join('、') : '—' }}</el-descriptions-item>
        <el-descriptions-item label="分类">{{ current.category_codes.length > 0 ? current.category_codes.join('、') : '—' }}</el-descriptions-item>
        <el-descriptions-item label="上游模型">{{ current.upstream_model || '—' }}</el-descriptions-item>
        <el-descriptions-item label="降级">{{ current.fallback ? '是' : '否' }}</el-descriptions-item>
        <el-descriptions-item label="延迟">{{ current.latency_ms }} ms</el-descriptions-item>
        <el-descriptions-item label="保留层级">{{ current.retention_tier }}</el-descriptions-item>
        <el-descriptions-item label="问题结果摘要"><code class="mono">{{ JSON.stringify(current.question_results) }}</code></el-descriptions-item>
      </el-descriptions>
    </el-drawer>
  </AppLayout>
</template>

<style scoped>
.mono { font-family: ui-monospace, monospace; font-size: 0.85em; word-break: break-all; }
.pager { display: flex; gap: 0.75rem; align-items: center; margin-top: 0.75rem; }
</style>

