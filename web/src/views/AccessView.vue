<script setup lang="ts">
import { ElMessageBox, ElNotification } from 'element-plus'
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

// 签发对话框与明文展示。
const showCreateDialog = ref(false)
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
    ElNotification({
      title: '加载失败',
      message: loadError.value,
      type: 'error',
      position: 'top-right',
      duration: 5000,
    })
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
  if (creating.value || newName.value.trim() === '') return
  createError.value = ''
  creating.value = true
  try {
    issued.value = await accessApi.createKey(newName.value.trim())
    copied.value = false
    showCreateDialog.value = false
    newName.value = ''
    ElNotification({
      title: '已签发',
      message: `新 API Key 已生成，请妥善保管`,
      type: 'success',
      position: 'top-right',
      duration: 5000,
    })
    await loadKeys()
  } catch (err) {
    createError.value = errorMessage(err)
    ElNotification({
      title: '签发失败',
      message: createError.value,
      type: 'error',
      position: 'top-right',
      duration: 5000,
    })
  } finally {
    creating.value = false
  }
}

function closeIssued() {
  issued.value = null
  copied.value = false
  showCreateDialog.value = false
  newName.value = ''
  createError.value = ''
}

async function copyIssued() {
  if (!issued.value) return
  try {
    await navigator.clipboard.writeText(issued.value.key)
    copied.value = true
    ElNotification({
      title: '已复制',
      message: '密钥已复制到剪贴板',
      type: 'success',
      position: 'top-right',
      duration: 2000,
    })
  } catch {
    ElNotification({
      title: '复制失败',
      message: '无法访问剪贴板',
      type: 'error',
      position: 'top-right',
      duration: 3000,
    })
  }
}

function openKeyViewer(key: ApiKeyMeta) {
  // B1：明文不可用时绝不伪造（历史上曾用 `dlns-${id}` 拼接伪密钥，无法通过鉴权）。
  if (!key.key) return
  viewingKeyId.value = key.id
  viewingKeyMask.value = key.key
}

async function copyViewingKey() {
  if (!viewingKeyMask.value) return
  try {
    await navigator.clipboard.writeText(viewingKeyMask.value)
    ElNotification({
      title: '已复制',
      message: '密钥已复制到剪贴板',
      type: 'success',
      position: 'top-right',
      duration: 2000,
    })
  } catch {
    ElNotification({
      title: '复制失败',
      message: '无法访问剪贴板',
      type: 'error',
      position: 'top-right',
      duration: 3000,
    })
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
    ElNotification({
      title: '已禁用',
      message: `密钥「${key.name || key.id}」已禁用`,
      type: 'success',
      position: 'top-right',
      duration: 3000,
    })
    await loadKeys()
  } catch (err: any) {
    if (err?.action === 'cancel' || err === 'cancel') return
    ElNotification({
      title: '操作失败',
      message: errorMessage(err),
      type: 'error',
      position: 'top-right',
      duration: 5000,
    })
  }
}

async function enableKey(key: ApiKeyMeta) {
  try {
    await ElMessageBox.confirm(`确认启用密钥「${key.name || key.id}」?`, '启用确认', {
      confirmButtonText: '启用',
      cancelButtonText: '取消',
      type: 'warning',
    })
    await accessApi.enableKey(key.id)
    ElNotification({
      title: '已启用',
      message: `密钥「${key.name || key.id}」已启用`,
      type: 'success',
      position: 'top-right',
      duration: 3000,
    })
    await loadKeys()
  } catch (err: any) {
    if (err?.action === 'cancel' || err === 'cancel') return
    ElNotification({
      title: '操作失败',
      message: errorMessage(err),
      type: 'error',
      position: 'top-right',
      duration: 5000,
    })
  }
}

async function deleteKey(key: ApiKeyMeta) {
  try {
    await ElMessageBox.confirm(`确认删除密钥「${key.name || key.id}」? 此操作不可撤销。`, '删除确认', {
      confirmButtonText: '删除',
      cancelButtonText: '取消',
      type: 'warning',
      confirmButtonClass: 'el-button--danger',
    })
    await accessApi.deleteKey(key.id)
    ElNotification({
      title: '已删除',
      message: `密钥「${key.name || key.id}」已删除`,
      type: 'success',
      position: 'top-right',
      duration: 3000,
    })
    await loadKeys()
  } catch (err: any) {
    if (err?.action === 'cancel' || err === 'cancel') return
    ElNotification({
      title: '删除失败',
      message: errorMessage(err),
      type: 'error',
      position: 'top-right',
      duration: 5000,
    })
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
    ElNotification({
      title: '保存成功',
      message: `${PROTOCOL_LABEL[protocol] ?? protocol} 上游配置已保存`,
      type: 'success',
      position: 'top-right',
      duration: 4000,
    })
    f.credential = ''
    f.clear = false
    await loadUpstreams()
  } catch (err) {
    saveError.value[protocol] = errorMessage(err)
    ElNotification({
      title: '保存失败',
      message: saveError.value[protocol],
      type: 'error',
      position: 'top-right',
      duration: 5000,
    })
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
      ElNotification({
        title: '连接成功',
        message: `${OUTCOME_LABEL[res.test.outcome]} (HTTP ${res.test.status})`,
        type: 'success',
        position: 'top-right',
        duration: 3000,
      })
    } else {
      // 诊断信息不主动消失（duration: 0），由用户阅读后手动关闭——
      // 其中含请求地址与上游错误体摘要，是排查配置问题的关键信息。
      ElNotification({
        title: '连接诊断',
        message: res.test.message,
        type: res.test.outcome === 'auth_rejected' ? 'warning' : 'error',
        position: 'top-right',
        duration: 0,
      })
    }
  } catch (err) {
    testResults.value[protocol] = { outcome: 'network_error', message: errorMessage(err) }
    ElNotification({
      title: '测试失败',
      message: testResults.value[protocol].message,
      type: 'error',
      position: 'top-right',
      duration: 5000,
    })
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
  invalid_config: '配置无效',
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

      <button class="btn btn--primary" type="button" data-testid="open-create-key" @click="showCreateDialog = true" style="margin-bottom: 1rem;">
        + 签发密钥
      </button>

      <!-- 签发密钥对话框 -->
      <el-dialog v-model="showCreateDialog" title="签发新密钥" width="500px" :close-on-click-modal="false">
        <form @submit.prevent="submitCreate">
          <label class="field" style="margin-bottom: 1rem;">
            <span>密钥备注名称</span>
            <input v-model="newName" class="input" type="text" maxlength="128" placeholder="例如：测试应用" aria-label="密钥名称" autofocus data-testid="create-key-input" />
          </label>
          <p v-if="createError" class="alert" role="alert">{{ createError }}</p>
        </form>
        <template #footer>
          <button class="btn" type="button" @click="showCreateDialog = false" :disabled="creating">取消</button>
          <button class="btn btn--primary" @click="submitCreate" :disabled="creating || newName.trim() === ''" type="button" data-testid="create-key-submit">
            {{ creating ? '签发中…' : '签发' }}
          </button>
        </template>
      </el-dialog>

      <!-- 新签发的密钥展示 -->
      <div v-if="issued" class="issued" data-testid="issued-key" role="status">
        <div class="issued__header">
          <div class="issued__title-group">
            <span class="badge badge--active">已签发</span>
            <strong class="issued__title">{{ issued.name }}</strong>
          </div>
          <span class="issued__subtitle">请立即复制并妥善保存</span>
        </div>
        <div class="issued__row">
          <code class="issued__key">{{ issued.key }}</code>
          <button class="btn btn--primary btn--small issued__copy" type="button" @click="copyIssued">
            {{ copied ? '已复制' : '复制密钥' }}
          </button>
        </div>
        <div class="issued__footer">
          <span class="muted issued__hint">请求时通过 <code>Authorization: Bearer …</code> 携带；也可在下方列表点击「查看」再次查看。</span>
          <button class="btn btn--small" type="button" @click="closeIssued">我已保存，关闭</button>
        </div>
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
          <el-table-column label="操作" width="300" align="center">
            <template #default="{ row }">
              <button v-if="row.key" class="btn btn--small" type="button" :data-testid="`view-key-${row.id}`" @click="() => openKeyViewer(row)">查看</button>
              <button
                v-if="row.status === 'active'"
                class="btn btn--small btn--danger"
                type="button"
                :data-testid="`disable-key-${row.id}`"
                @click="() => disableKey(row)"
              >
                禁用
              </button>
              <button 
                v-else
                class="btn btn--small" 
                type="button" 
                @click="() => enableKey(row)"
              >
                启用
              </button>
              <button 
                class="btn btn--small btn--danger" 
                type="button" 
                @click="() => deleteKey(row)"
              >
                删除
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
              {{ viewingKeyMask }}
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
          <input v-model="forms[u.protocol].base_url" class="input" type="text" :placeholder="`如 https://api.example.com/v1（自动补全为 …/v1/${u.protocol}）`" :disabled="u.env_overridden" :data-testid="`base-url-${u.protocol}`" />
        </label>
        <label class="field">
          <span>超时（毫秒）</span>
          <input v-model.number="forms[u.protocol].timeout_ms" class="input" type="number" min="0" max="120000" :disabled="u.env_overridden" :data-testid="`timeout-${u.protocol}`" />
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
          <input v-model="forms[u.protocol].clear" type="checkbox" :disabled="u.env_overridden" :data-testid="`clear-credential-${u.protocol}`" />
          <span>清除凭证</span>
        </label>

        <div class="upstream-form__actions">
          <button class="btn btn--primary" type="submit" :disabled="u.env_overridden">保存</button>
          <button class="btn btn--small" type="button" :disabled="testing[u.protocol]" :data-testid="`test-upstream-${u.protocol}`" @click="testUpstream(u.protocol)">
            {{ testing[u.protocol] ? '测试中…' : '连接测试' }}
          </button>
        </div>
      </form>

      <p v-if="saveError[u.protocol]" class="alert" role="alert">{{ saveError[u.protocol] }}</p>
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
  border: 1px solid var(--c-success, #10b981);
  background: rgba(16, 185, 129, 0.06);
  border-radius: 8px;
  padding: 1rem 1.25rem;
  margin: 0.75rem 0 1rem;
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}
.issued__header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.75rem;
  flex-wrap: wrap;
}
.issued__title-group {
  display: flex;
  align-items: center;
  gap: 0.5rem;
}
.issued__title {
  font-size: 0.95rem;
}
.issued__subtitle {
  font-size: 0.85rem;
  color: var(--c-success, #059669);
  font-weight: 500;
}
.issued__row {
  display: flex;
  gap: 0.6rem;
  align-items: center;
  background: var(--c-bg-elevated, rgba(255, 255, 255, 0.75));
  border: 1px solid var(--c-border, rgba(0, 0, 0, 0.12));
  border-radius: 6px;
  padding: 0.5rem 0.75rem;
}
.issued__key {
  flex: 1;
  min-width: 0;
  word-break: break-all;
  user-select: all;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 0.9rem;
}
.issued__copy {
  flex-shrink: 0;
}
.issued__footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 0.75rem;
  flex-wrap: wrap;
}
.issued__hint {
  font-size: 0.82rem;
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
