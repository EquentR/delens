<script setup lang="ts">
import { onMounted, ref, computed } from 'vue'
import { auditApi, type Overview } from '../api/audit'
import { accessApi, type ApiKeyMeta } from '../api/access'
import AppLayout from '../components/AppLayout.vue'
import { errorMessage } from '../utils/errors'
import { ElMessage } from 'element-plus'

const overview = ref<Overview | null>(null)
const callerKeys = ref<ApiKeyMeta[]>([])
const error = ref('')
const loading = ref(true)

const STATE_LABEL: Record<string, string> = {
  HIT_UPSTREAM: '规则命中',
  MISS_SAMPLED_UPSTREAM: '盲测采样',
  MISS_BYPASS: '短路',
  MISS_FORWARD: '转发',
  UPSTREAM_FALLBACK: '降级',
}

const activeKeys = computed(() => callerKeys.value.filter(k => k.status === 'active'))
const activeKeysCount = computed(() => activeKeys.value.length)

onMounted(load)

async function load() {
  loading.value = true
  error.value = ''
  try {
    const [overviewRes, keysRes] = await Promise.all([
      auditApi.overview(),
      accessApi.listKeys(),
    ])
    overview.value = overviewRes
    callerKeys.value = keysRes.api_keys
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

function copyToClipboard(text: string) {
  navigator.clipboard.writeText(text)
  ElMessage.success('已复制到剪贴板')
}

function formatTime(value: string | null) {
  return value ? new Date(value).toLocaleString('zh-CN') : '—'
}

function getHostInfo() {
  if (typeof window === 'undefined') return 'localhost:5173'
  return `${window.location.hostname}:${window.location.port || 5173}`
}
</script>

<template>
  <AppLayout>
    <h1>总览</h1>
    <p class="lead">网关运行状态一览：配置生效情况、上游配置、调用方信息与近期审计统计。</p>

    <p v-if="error" class="alert" role="alert">
      {{ error }}
      <button class="btn btn--small" type="button" @click="load">重试</button>
    </p>
    <p v-else-if="loading" class="muted">加载中…</p>

    <div v-else-if="overview" class="overview-grid">
      <!-- 配置快照 -->
      <section class="card" data-testid="overview-snapshot">
        <h2>配置快照</h2>
        <p><span class="muted">生效版本</span> <strong>{{ overview.snapshot?.version ?? '—' }}</strong></p>
        <p>
          <span class="muted">就绪</span>
          <strong :class="overview.snapshot?.ready ? 'ok' : 'warn'">{{ overview.snapshot?.ready ? '是' : '否' }}</strong>
        </p>
        <p v-if="overview.snapshot?.warnings?.length" class="alert">{{ overview.snapshot.warnings.join('；') }}</p>
      </section>

      <!-- 上游配置 -->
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

      <!-- 调用方信息 -->
      <section class="card" data-testid="overview-callers">
        <h2>调用方</h2>
        <p><span class="muted">可用密钥</span> <strong>{{ activeKeysCount }}</strong></p>
        <p class="muted" style="font-size: 0.875rem; margin-top: 8px;">
          访问地址：<code style="background: #f5f6f8; padding: 2px 6px; border-radius: 4px;">{{ getHostInfo() }}</code>
        </p>
        <p class="muted" style="font-size: 0.875rem; margin-top: 4px;">
          调用入口：<code style="background: #f5f6f8; padding: 2px 6px; border-radius: 4px;">POST /v1/{protocol}</code>
        </p>
        <p class="muted" style="font-size: 0.875rem; margin-top: 4px;">
          认证方式：<code style="background: #f5f6f8; padding: 2px 6px; border-radius: 4px;">Authorization: Bearer dlns-…</code>
        </p>
      </section>

      <!-- 近期审计 -->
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

      <!-- API Keys 表格 -->
      <section class="card" style="grid-column: 1 / -1;" data-testid="overview-keys">
        <h2 style="margin-bottom: 16px;">调用方密钥</h2>
        <div v-if="activeKeys.length > 0">
          <el-table :data="activeKeys" stripe style="width: 100%">
            <el-table-column prop="id" label="ID" width="80" />
            <el-table-column prop="name" label="名称" min-width="150" show-overflow-tooltip />
            <el-table-column prop="created_at" label="创建时间" width="180">
              <template #default="{ row }">{{ formatTime(row.created_at) }}</template>
            </el-table-column>
            <el-table-column label="操作" width="100" align="center">
              <template #default="{ row }">
                <!-- B1：只复制后端返回的真实明文；明文不可用时引导到接入页，绝不伪造。 -->
                <button v-if="row.key" class="btn btn--small" type="button" @click="() => copyToClipboard(row.key)">
                  复制
                </button>
                <router-link v-else to="/access" class="muted" style="font-size: 0.8125rem;">查看</router-link>
              </template>
            </el-table-column>
          </el-table>
        </div>
        <p v-else class="muted">暂无密钥，请在<router-link to="/access">接入</router-link>页面创建。</p>
      </section>
    </div>
  </AppLayout>
</template>

<style scoped>
.overview-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(16rem, 1fr)); gap: 1rem; }
.plain { list-style: none; padding-left: 0; }
.ok { color: var(--c-success, #2a9d5c); }
.warn { color: var(--c-danger, #c0392b); }
</style>
