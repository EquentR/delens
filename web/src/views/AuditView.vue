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

const expanded = ref<Record<number, boolean>>({})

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

function toggle(id: number) {
  expanded.value[id] = !expanded.value[id]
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
      <form class="filters" data-testid="audit-filters" @submit.prevent="load(true)">
        <input v-model="traceID" class="input" type="search" placeholder="trace id" aria-label="trace id" />
        <select v-model="protocol" class="input" aria-label="协议">
          <option value="">全部协议</option>
          <option value="systemone">systemone</option>
          <option value="decisions">decisions</option>
        </select>
        <select v-model="routeState" class="input" aria-label="路由状态">
          <option value="">全部状态</option>
          <option v-for="(label, key) in STATE_LABEL" :key="key" :value="key">{{ label }}</option>
        </select>
        <button class="btn" type="submit" :disabled="loading">{{ loading ? '查询中…' : '查询' }}</button>
      </form>

      <p v-if="error" class="alert" role="alert">
        {{ error }}
        <button class="btn btn--small" type="button" @click="load(false)">重试</button>
      </p>
      <p v-else-if="loading && events.length === 0" class="muted">加载中…</p>
      <p v-else-if="events.length === 0" class="muted" data-testid="audit-empty">没有匹配的审计事件。</p>

      <table v-if="events.length > 0" class="table">
        <thead>
          <tr><th>时间</th><th>trace id</th><th>协议</th><th>路由状态</th><th>命中规则</th><th>降级</th><th></th></tr>
        </thead>
        <tbody>
          <template v-for="e in events" :key="e.id">
            <tr :data-testid="`audit-row-${e.id}`">
              <td>{{ formatTime(e.created_at) }}</td>
              <td><code>{{ e.trace_id }}</code></td>
              <td>{{ e.protocol }}</td>
              <td>{{ STATE_LABEL[e.route_state] ?? e.route_state }}</td>
              <td>{{ e.matched_rule_ids.length > 0 ? e.matched_rule_ids.join('、') : '—' }}</td>
              <td>{{ e.fallback ? '是' : '否' }}</td>
              <td class="table__actions">
                <button class="btn btn--small" type="button" :data-testid="`audit-expand-${e.id}`" @click="toggle(e.id)">
                  {{ expanded[e.id] ? '收起' : '详情' }}
                </button>
              </td>
            </tr>
            <tr v-if="expanded[e.id]" :data-testid="`audit-detail-${e.id}`">
              <td colspan="7">
                <dl class="detail">
                  <dt>路由原因</dt><dd>{{ e.route_reason || '—' }}</dd>
                  <dt>分类</dt><dd>{{ e.category_codes.length > 0 ? e.category_codes.join('、') : '—' }}</dd>
                  <dt>上游模型</dt><dd>{{ e.upstream_model || '—' }}</dd>
                  <dt>延迟</dt><dd>{{ e.latency_ms }} ms</dd>
                  <dt>保留层级</dt><dd>{{ e.retention_tier }}</dd>
                  <dt>问题结果摘要</dt>
                  <dd><code class="mono">{{ JSON.stringify(e.question_results) }}</code></dd>
                </dl>
              </td>
            </tr>
          </template>
        </tbody>
      </table>

      <div v-if="events.length > 0" class="pager">
        <button class="btn btn--small" type="button" :disabled="offset === 0" @click="prevPage">上一页</button>
        <span class="muted">第 {{ Math.floor(offset / limit) + 1 }} 页</span>
        <button class="btn btn--small" type="button" :disabled="!hasMore" data-testid="audit-next" @click="nextPage">下一页</button>
      </div>
    </section>
  </AppLayout>
</template>

<style scoped>
.filters { display: flex; gap: 0.5rem; flex-wrap: wrap; margin-bottom: 0.75rem; }
.detail { display: grid; grid-template-columns: 8rem 1fr; gap: 0.3rem 0.75rem; margin: 0.5rem 0; }
.detail dt { color: var(--muted, #888); }
.detail dd { margin: 0; }
.mono { font-family: ui-monospace, monospace; font-size: 0.85em; word-break: break-all; }
.pager { display: flex; gap: 0.75rem; align-items: center; margin-top: 0.75rem; }
</style>
