<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { auditApi, type Overview } from '../api/audit'
import AppLayout from '../components/AppLayout.vue'
import { errorMessage } from '../utils/errors'

const overview = ref<Overview | null>(null)
const error = ref('')
const loading = ref(true)

const STATE_LABEL: Record<string, string> = {
  HIT_UPSTREAM: '规则命中',
  MISS_SAMPLED_UPSTREAM: '盲测采样',
  MISS_BYPASS: '短路',
  MISS_FORWARD: '转发',
  UPSTREAM_FALLBACK: '降级',
}

onMounted(load)

async function load() {
  loading.value = true
  error.value = ''
  try {
    overview.value = await auditApi.overview()
  } catch (err) {
    error.value = errorMessage(err)
  } finally {
    loading.value = false
  }
}

function upstreamLabel(u: { source: string; configured: boolean; error?: string }) {
  if (u.error) return '读取失败'
  if (!u.configured) return '未配置'
  if (u.source === 'env') return '环境变量'
  return '数据库'
}
</script>

<template>
  <AppLayout>
    <h1>总览</h1>
    <p class="lead">网关运行状态一览：配置生效情况、上游配置与近期审计统计。</p>

    <p v-if="error" class="alert" role="alert">
      {{ error }}
      <button class="btn btn--small" type="button" @click="load">重试</button>
    </p>
    <p v-else-if="loading" class="muted">加载中…</p>

    <div v-else-if="overview" class="overview-grid">
      <section class="card" data-testid="overview-snapshot">
        <h2>配置快照</h2>
        <p><span class="muted">生效版本</span> <strong>{{ overview.snapshot?.version ?? '—' }}</strong></p>
        <p>
          <span class="muted">就绪</span>
          <strong :class="overview.snapshot?.ready ? 'ok' : 'warn'">{{ overview.snapshot?.ready ? '是' : '否' }}</strong>
        </p>
        <p v-if="overview.snapshot?.warnings?.length" class="alert">{{ overview.snapshot.warnings.join('；') }}</p>
      </section>

      <section class="card" data-testid="overview-upstreams">
        <h2>上游配置</h2>
        <ul class="plain">
          <li v-for="u in overview.upstreams ?? []" :key="u.protocol">
            <strong>{{ u.protocol }}</strong>：{{ upstreamLabel(u) }}
            <span v-if="u.has_credential" class="muted">（已配置凭证）</span>
          </li>
          <li v-if="(overview.upstreams ?? []).length === 0" class="muted">无数据</li>
        </ul>
      </section>

      <section class="card" data-testid="overview-audit">
        <h2>近期审计（{{ overview.audit?.window_hours ?? 24 }} 小时）</h2>
        <p v-if="overview.audit?.error" class="alert">{{ overview.audit.error }}</p>
        <template v-else>
          <p><span class="muted">事件总数</span> <strong data-testid="audit-total">{{ overview.audit?.total ?? 0 }}</strong></p>
          <ul class="plain">
            <li v-for="(n, state) in overview.audit?.by_state ?? {}" :key="state">
              {{ STATE_LABEL[state] ?? state }}：{{ n }}
            </li>
          </ul>
        </template>
      </section>
    </div>
  </AppLayout>
</template>

<style scoped>
.overview-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(16rem, 1fr)); gap: 1rem; }
.plain { list-style: none; padding-left: 0; }
.ok { color: var(--accent, #2a9d5c); }
.warn { color: var(--danger, #c0392b); }
</style>
