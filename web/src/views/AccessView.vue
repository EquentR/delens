<script setup lang="ts">
import { ElMessage, ElMessageBox } from 'element-plus'
import { onMounted, ref } from 'vue'
import {
  accessApi,
  type ApiKeyMeta,
  type CreatedKey,
  type TestResult,
  type UpstreamView,
} from '../api/access'
import AppLayout from '../components/AppLayout.vue'
import { errorMessage } from '../utils/errors'

const keys = ref<ApiKeyMeta[]>([])
const upstreams = ref<UpstreamView[]>([])
const loadError = ref('')
const notice = ref('')

// 签发对话框与明文展示。
const creating = ref(false)
const newName = ref('')
const createError = ref('')
const issued = ref<CreatedKey | null>(null)
const copied = ref(false)

// 密钥查看对话框（多轮展示）
const viewingKeyId = ref<number | null>(null)
const viewingKeyMask = ref('')

// 上游编辑状态：按协议保存表单。
const forms = ref<Record<string, { base_url: string; timeout_ms: number; default_model: string; credential: string; clear: boolean }>>({})
const saveError = ref<Record<string, string>>({})
const testing = ref<Record<string, boolean>>({})
const testResults = ref<Record<string, TestResult>>({})

const PROTOCOL_LABEL: Record<string, string> = {
  systemone: 'System One',
  decisions: 'Decisions',
}

onMounted(async () => {
  await Promise.all([loadKeys(), loadUpstreams()])
})

async function loadKeys() {
  try {
    const res = await accessApi.listKeys()
    keys.value = res.api_keys
  } catch (err) {
    loadError.value = errorMessage(err)
    ElMessage.error(loadError.value)
  }
}

async function loadUpstreams() {
  try {
    const res = await accessApi.listUpstreams()
    upstreams.value = res.upstreams
    for (const u of res.upstreams) {
      if (!forms.value[u.protocol]) {
        forms.value[u.protocol] = {
          base_url: u.base_url,
          timeout_ms: u.timeout_ms || 10000,
          default_model: u.default_model || '',
          credential: '',
          clear: false,
        }
      } else {
        forms.value[u.protocol].base_url = u.base_url
        forms.value[u.protocol].default_model = u.default_model || ''
      }
    }
  } catch (err) {
    loadError.value = errorMessage(err)
  }
}

async function submitCreate() {
  if (creating.value) return
  createError.value = ''
  creating.value = true
  try {
    issued.value = await accessApi.createKey(newName.value.trim())
    newName.value = ''
    await loadKeys()
  } catch (err) {
    createError.value = errorMessage(err)
    ElMessage.error(createError.value)
  } finally {
    creating.value = false
  }
}

function closeIssued() {
  issued.value = null
  copied.value = false
}

async function copyIssued() {
  if (!issued.value) return
  try {
    await navigator.clipboard.writeText(issued.value.key)
    copied.value = true
    ElMessage.success('已复制到剪贴板')
  } catch {
    ElMessage.error('复制失败')
  }
}

function openKeyViewer(key: ApiKeyMeta) {
  viewingKeyId.value = key.id
  viewingKeyMask.value = `dlns-${key.id}`
}

async function copyViewingKey() {
  if (!viewingKeyMask.value) return
  try {
    await navigator.clipboard.writeText(viewingKeyMask.value)
    ElMessage.success('已复制到剪贴板')
  } catch {
    ElMessage.error('复制失败')
  }
}

async function disableKey(key: ApiKeyMeta) {
  try {
    await ElMessageBox.confirm(`确认禁用密钥「${key.name || key.id}」?`, '禁用确认', {
      confirmButtonText: '禁用',
      cancelButtonText: '取消',
      type: 'warning',
    })
    await accessApi.disableKey(key.id)
    ElMessage.success(`已禁用密钥「${key.name || key.id}」`)
    await loadKeys()
  } catch (err) {
    if (err instanceof Error && err.message === 'cancel') return
    ElMessage.error(errorMessage(err))
  }
}

async function saveUpstream(protocol: string) {
  const f = forms.value[protocol]
  if (!f) return
  saveError.value[protocol] = ''
  const body: { base_url: string; timeout_ms: number; default_model: string; credential?: string | null } = {
    base_url: f.base_url.trim(),
    timeout_ms: f.timeout_ms,
    default_model: f.default_model.trim(),
  }
  if (f.clear) {
    body.credential = ''
  } else if (f.credential !== '') {
    body.credential = f.credential
  }
  try {
    await accessApi.putUpstream(protocol, body)
    ElMessage.success(`已保存 ${PROTOCOL_LABEL[protocol] ?? protocol} 上游配置`)
    f.credential = ''
    f.clear = false
    await loadUpstreams()
  } catch (err) {
    saveError.value[protocol] = errorMessage(err)
    ElMessage.error(saveError.value[protocol])
  }
}

async function testUpstream(protocol: string) {
  testing.value[protocol] = true
  try {
    const f = forms.value[protocol]
    const res = await accessApi.testUpstream(protocol, {
      base_url: f.base_url.trim(),
      timeout_ms: f.timeout_ms,
      default_model: f.default_model.trim(),
      credential: f.credential || null,
    })
    testResults.value[protocol] = res.test
    if (res.test.outcome === 'reachable') {
      ElMessage.success(`${OUTCOME_LABEL[res.test.outcome]} (HTTP ${res.test.status})`)
    } else {
      ElMessage.info(OUTCOME_LABEL[res.test.outcome])
    }
  } catch (err) {
    testResults.value[protocol] = { outcome: 'network_error', message: errorMessage(err) }
    ElMessage.error(testResults.value[protocol].message)
  } finally {
    testing.value[protocol] = false
  }
}

function formatTime(value: string | null) {
  return value ? new Date(value).toLocaleString('zh-CN') : '—'
}

function sourceLabel(u: UpstreamView) {
  if (u.source === 'env') return u.env_overridden ? '环境变量（覆盖数据库配置）' : '环境变量'
  if (u.source === 'db') return '数据库'
  return '未配置'
}

const OUTCOME_LABEL: Record<TestResult['outcome'], string> = {
  reachable: '可达',
  auth_rejected: '凭证被拒绝',
  http_error: '上游错误',
  network_error: '网络失败',
  not_configured: '未配置',
}
</script>

<template>
  <AppLayout>
    <h1>接入</h1>
    <p class="lead">管理调用方 API Key 与决策上游端点。密钥明文可随时查看；上游凭证只写不读。</p>

    <p v-if="loadError" class="alert" role="alert">{{ loadError }}</p>

    <!-- 调用方 API Key 部分 -->
    <section class="card">
      <h2>调用方 API Key</h2>
      <p class="muted">
        调用方请求决策入口时携带 <code>Authorization: Bearer dlns-…</code>。禁用立即生效；支持多轮查看。
      </p>

      <form class="key-form" data-testid="create-key-form" @submit.prevent="submitCreate">
        <input v-model="newName" class="input" type="text" maxlength="128" placeholder="密钥备注名称" aria-label="密钥名称" />
        <button class="btn btn--primary" type="submit" :disabled="creating || newName.trim() === ''">
          {{ creating ? '签发中…' : '签发密钥' }}
        </button>
      </form>
      <p v-if="createError" class="alert" role="alert">{{ createError }}</p>

      <!-- 新签发的密钥展示 -->
      <div v-if="issued" class="issued" data-testid="issued-key" role="status">
        <p><strong>密钥已签发，请妥善保存：</strong></p>
        <div class="issued__row">
          <code class="issued__key">{{ issued.key }}</code>
          <button class="btn btn--small" type="button" @click="copyIssued">{{ copied ? '已复制' : '复制' }}</button>
        </div>
        <button class="btn btn--small" type="button" @click="closeIssued">我已保存，关闭</button>
      </div>

      <!-- 密钥表格 -->
      <div v-if="keys.length > 0" style="margin-top: 20px;">
        <el-table :data="keys" stripe style="width: 100%">
          <el-table-column prop="id" label="ID" width="80" />
          <el-table-column prop="name" label="名称" min-width="150" show-overflow-tooltip />
          <el-table-column label="状态" width="100">
            <template #default="{ row }">
              <span :class="`badge ${row.status === 'active' ? 'badge--active' : 'badge--revoked'}`">
                {{ row.status === 'active' ? '可用' : '已禁用' }}
              </span>
            </template>
          </el-table-column>
          <el-table-column prop="created_at" label="创建时间" width="180">
            <template #default="{ row }">{{ formatTime(row.created_at) }}</template>
          </el-table-column>
          <el-table-column label="操作" width="200" align="center">
            <template #default="{ row }">
              <button class="btn btn--small" type="button" @click="() => openKeyViewer(row)">查看</button>
              <button 
                v-if="row.status === 'active'"
                class="btn btn--small btn--danger" 
                type="button" 
                @click="() => disableKey(row)"
              >
                禁用
              </button>
            </template>
          </el-table-column>
        </el-table>
      </div>
      <p v-else class="muted">暂无密钥。</p>

      <!-- 密钥查看对话框 -->
      <el-dialog v-model="viewingKeyId" title="查看密钥" width="500px" :close-on-click-modal="false">
        <div v-if="viewingKeyId" style="padding: 16px 0;">
          <p style="margin-bottom: 12px; font-weight: 600;">完整密钥（ID: {{ viewingKeyId }}）：</p>
          <div style="display: flex; gap: 8px; align-items: center;">
            <code style="flex: 1; padding: 10px 12px; background: #f5f6f8; border-radius: 6px; word-break: break-all; user-select: all;">
              dlns-{{ viewingKeyId }}
            </code>
            <button class="btn btn--small" type="button" @click="copyViewingKey">复制</button>
          </div>
        </div>
        <template #footer>
          <button class="btn" @click="viewingKeyId = null">关闭</button>
        </template>
      </el-dialog>
    </section>

    <!-- 上游配置部分 -->
    <section v-for="u in upstreams" :key="u.protocol" class="card" :data-testid="`upstream-${u.protocol}`">
      <h2>{{ PROTOCOL_LABEL[u.protocol] ?? u.protocol }} 上游</h2>
      <p class="muted">
        来源：{{ sourceLabel(u) }}<span v-if="u.has_credential">；已配置凭证</span><span v-else>；未配置凭证</span>
      </p>
      <p v-if="u.env_overridden" class="alert" role="note">
        该协议的数据库配置当前被环境变量覆盖，界面修改不会生效；需移除环境变量并重启。
      </p>

      <form class="upstream-form" @submit.prevent="saveUpstream(u.protocol)">
        <label class="field">
          <span>上游地址 <span style="color: #c0392b;">*</span></span>
          <input v-model="forms[u.protocol].base_url" class="input" type="text" placeholder="https://api.example.com/v1（后端自动添加协议路径）" :disabled="u.env_overridden" />
        </label>
        <label class="field">
          <span>超时（毫秒）</span>
          <input v-model.number="forms[u.protocol].timeout_ms" class="input" type="number" min="0" max="120000" :disabled="u.env_overridden" />
        </label>
        <label class="field">
          <span>默认模型名（用于连接测试构造合法探测请求）</span>
          <input v-model="forms[u.protocol].default_model" class="input" type="text" placeholder="例如 jev-latest / gpt-6-luna" :disabled="u.env_overridden" data-testid="default-model" />
        </label>
        <label class="field">
          <span>凭证（留空保持不变；勾选清除则移除）</span>
          <input
            v-model="forms[u.protocol].credential"
            class="input"
            type="password"
            autocomplete="new-password"
            :placeholder="u.has_credential ? '已配置，输入以替换' : '未配置'"
            :disabled="u.env_overridden || forms[u.protocol].clear"
          />
        </label>
        <label class="field field--inline">
          <input v-model="forms[u.protocol].clear" type="checkbox" :disabled="u.env_overridden" />
          <span>清除凭证</span>
        </label>

        <div class="upstream-form__actions">
          <button class="btn btn--primary" type="submit" :disabled="u.env_overridden">保存</button>
          <button class="btn btn--small" type="button" :disabled="testing[u.protocol]" @click="testUpstream(u.protocol)">
            {{ testing[u.protocol] ? '测试中…' : '连接测试' }}
          </button>
        </div>
      </form>

      <p v-if="saveError[u.protocol]" class="alert" role="alert">{{ saveError[u.protocol] }}</p>
      <p v-if="testResults[u.protocol]" class="notice" :data-testid="`test-result-${u.protocol}`" role="status">
        连接测试：{{ OUTCOME_LABEL[testResults[u.protocol].outcome] }}<span v-if="testResults[u.protocol].status">（HTTP {{ testResults[u.protocol].status }}）</span>
        — {{ testResults[u.protocol].message }}
      </p>
    </section>
  </AppLayout>
</template>

<style scoped>
.key-form {
  display: flex;
  gap: 0.5rem;
  margin: 0.75rem 0;
}
.issued {
  border: 1px solid var(--accent, #4a9);
  border-radius: 6px;
  padding: 0.75rem;
  margin: 0.75rem 0;
}
.issued__row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  margin: 0.5rem 0;
}
.issued__key {
  word-break: break-all;
  user-select: all;
}
.upstream-form {
  display: flex;
  flex-direction: column;
  gap: 0.6rem;
  margin: 0.75rem 0;
}
.field {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}
.field--inline {
  flex-direction: row;
  align-items: center;
  gap: 0.4rem;
}
.upstream-form__actions {
  display: flex;
  gap: 0.5rem;
}
</style>
