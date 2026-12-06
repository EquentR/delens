<script setup lang="ts">
import { ElMessageBox, ElNotification } from 'element-plus'
import { onMounted, ref } from 'vue'
import {
  accessApi,
  type ApiKeyMeta,
  type CreatedKey,
  type TestResult,
  type UpstreamAccountInput,
  type UpstreamAccountView,
} from '../api/access'
import AppLayout from '../components/AppLayout.vue'
import { errorMessage } from '../utils/errors'

const keys = ref<ApiKeyMeta[]>([])
const upstreamAccounts = ref<UpstreamAccountView[]>([])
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

// 上游账号池编辑/新建/测试状态。
const PROTOCOLS: Array<'systemone' | 'decisions'> = ['systemone', 'decisions']
const MAX_TIMEOUT_MS = 120000
const MAX_WEIGHT = 1000
const PROTOCOL_LABEL: Record<string, string> = {
  systemone: 'System One',
  decisions: 'Decisions',
}
const testingIds = ref<Record<number, boolean>>({})
const testResults = ref<Record<number, TestResult>>({})

const upstreamDialogOpen = ref(false)
const dialogSessionToken = ref(0)
const editingAccountId = ref<number | null>(null)
const editingHasCred = ref(false)
const upstreamSaving = ref(false)
const upstreamDialogError = ref('')
const upstreamDialogTesting = ref(false)
const upstreamDialogTestResult = ref<TestResult | null>(null)
const upstreamForm = ref<{
  protocol: string
  name: string
  base_url: string
  timeout_ms: number | string
  model: string
  priority: number | string
  weight: number | string
  enabled: boolean
  credential: string
  clearCredential: boolean
}>({
  protocol: 'systemone',
  name: '',
  base_url: '',
  timeout_ms: 10000,
  model: '',
  priority: 0,
  weight: 1,
  enabled: true,
  credential: '',
  clearCredential: false,
})

function accountsForProtocol(protocol: string) {
  return upstreamAccounts.value.filter((a) => a.protocol === protocol)
}

onMounted(async () => {
  await Promise.all([loadKeys(), loadUpstreams()])
})

async function loadKeys() {
  try {
    const res = await accessApi.listKeys()
    keys.value = res.api_keys
    loadError.value = ''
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
    upstreamAccounts.value = res.accounts ?? []
    loadError.value = ''
  } catch (err) {
    const msg = errorMessage(err)
    loadError.value = msg
    ElNotification({
      title: '加载上游账号失败',
      message: msg,
      type: 'error',
      position: 'top-right',
      duration: 5000,
    })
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

function openCreateUpstream(protocol: string) {
  dialogSessionToken.value++
  editingAccountId.value = null
  editingHasCred.value = false
  upstreamDialogError.value = ''
  upstreamDialogTesting.value = false
  upstreamDialogTestResult.value = null
  upstreamForm.value = {
    protocol,
    name: '',
    base_url: '',
    timeout_ms: 10000,
    model: '',
    priority: 0,
    weight: 1,
    enabled: true,
    credential: '',
    clearCredential: false,
  }
  upstreamDialogOpen.value = true
}

function openEditUpstream(acc: UpstreamAccountView) {
  dialogSessionToken.value++
  editingAccountId.value = acc.id
  editingHasCred.value = acc.has_credential
  upstreamDialogError.value = ''
  upstreamDialogTesting.value = false
  upstreamDialogTestResult.value = null
  upstreamForm.value = {
    protocol: acc.protocol,
    name: acc.name,
    base_url: acc.base_url,
    timeout_ms: acc.timeout_ms,
    model: acc.model || '',
    priority: acc.priority,
    weight: acc.weight || 1,
    enabled: acc.enabled,
    credential: '',
    clearCredential: false,
  }
  upstreamDialogOpen.value = true
}

function onUpstreamDialogToggle(visible: boolean) {
  upstreamDialogOpen.value = visible
  if (!visible) {
    dialogSessionToken.value++
    upstreamDialogTesting.value = false
  }
}

function parseBoundedInt(raw: unknown, label: string, min: number, max: number): { value?: number; error?: string } {
  const s = String(raw ?? '').trim()
  if (s === '') {
    return { error: `${label} 不能为空` }
  }
  const n = Number(s)
  if (!Number.isInteger(n) || n < min || n > max) {
    return { error: `${label} 必须是 ${min} 到 ${max} 之间的整数` }
  }
  return { value: n }
}

function buildValidatedDialogPayload(): { payload?: UpstreamAccountInput; error?: string } {
  const f = upstreamForm.value
  const name = f.name.trim()
  const baseURL = f.base_url.trim()
  if (name === '') {
    return { error: '账号名称不能为空' }
  }
  if (baseURL === '') {
    return { error: '上游地址不能为空' }
  }
  const priorityParsed = parseBoundedInt(f.priority, '优先级', -100000, 100000)
  if (priorityParsed.error) return { error: priorityParsed.error }
  const weightParsed = parseBoundedInt(f.weight, '权重', 1, MAX_WEIGHT)
  if (weightParsed.error) return { error: weightParsed.error }
  const timeoutParsed = parseBoundedInt(f.timeout_ms, '超时（毫秒）', 0, MAX_TIMEOUT_MS)
  if (timeoutParsed.error) return { error: timeoutParsed.error }

  const payload: UpstreamAccountInput = {
    protocol: f.protocol,
    name,
    base_url: baseURL,
    timeout_ms: timeoutParsed.value!,
    model: f.model.trim(),
    priority: priorityParsed.value!,
    weight: weightParsed.value!,
    enabled: f.enabled,
  }
  if (editingAccountId.value !== null && f.clearCredential) {
    payload.credential = ''
  } else if (f.credential !== '') {
    payload.credential = f.credential
  }
  return { payload }
}

async function submitUpstreamForm() {
  if (upstreamSaving.value) return
  upstreamDialogError.value = ''
  const { payload, error } = buildValidatedDialogPayload()
  if (error || !payload) {
    upstreamDialogError.value = error || '输入参数无效'
    return
  }
  upstreamSaving.value = true
  try {
    if (editingAccountId.value === null) {
      await accessApi.createUpstream(payload)
    } else {
      await accessApi.updateUpstream(editingAccountId.value, payload)
    }
    onUpstreamDialogToggle(false)
    ElNotification({
      title: '保存成功',
      message: `${PROTOCOL_LABEL[payload.protocol] ?? payload.protocol} 账号「${payload.name}」已保存`,
      type: 'success',
      position: 'top-right',
      duration: 4000,
    })
    await loadUpstreams()
  } catch (err) {
    upstreamDialogError.value = errorMessage(err)
  } finally {
    upstreamSaving.value = false
  }
}

async function testDialogUpstream() {
  const timeoutParsed = parseBoundedInt(upstreamForm.value.timeout_ms, '超时（毫秒）', 0, MAX_TIMEOUT_MS)
  if (timeoutParsed.error) {
    upstreamDialogError.value = timeoutParsed.error
    return
  }
  upstreamDialogError.value = ''
  const token = ++dialogSessionToken.value
  upstreamDialogTesting.value = true
  upstreamDialogTestResult.value = null
  const f = upstreamForm.value
  try {
    let res: { test: TestResult }
    if (editingAccountId.value === null) {
      res = await accessApi.testDraftUpstream({
        protocol: f.protocol,
        base_url: f.base_url.trim(),
        timeout_ms: timeoutParsed.value!,
        model: f.model.trim(),
        credential: f.credential,
      })
    } else {
      const params = {
        base_url: f.base_url.trim(),
        timeout_ms: timeoutParsed.value!,
        model: f.model.trim(),
        ...(f.clearCredential ? { credential: '' } : f.credential !== '' ? { credential: f.credential } : {}),
      }
      res = await accessApi.testSavedUpstream(editingAccountId.value, params)
    }
    if (token !== dialogSessionToken.value || !upstreamDialogOpen.value) return
    upstreamDialogTestResult.value = res.test
  } catch (err) {
    if (token !== dialogSessionToken.value || !upstreamDialogOpen.value) return
    upstreamDialogTestResult.value = { outcome: 'network_error', message: errorMessage(err) }
  } finally {
    if (token === dialogSessionToken.value) {
      upstreamDialogTesting.value = false
    }
  }
}

async function testAccountRow(acc: UpstreamAccountView) {
  testingIds.value[acc.id] = true
  try {
    const res = await accessApi.testSavedUpstream(acc.id, {})
    testResults.value[acc.id] = res.test
    if (res.test.outcome === 'reachable') {
      ElNotification({
        title: '连接成功',
        message: `${acc.name}: ${OUTCOME_LABEL[res.test.outcome]} (HTTP ${res.test.status})`,
        type: 'success',
        position: 'top-right',
        duration: 3000,
      })
    } else {
      ElNotification({
        title: '连接诊断',
        message: `${acc.name}: ${res.test.message}`,
        type: res.test.outcome === 'auth_rejected' ? 'warning' : 'error',
        position: 'top-right',
        duration: 0,
      })
    }
  } catch (err) {
    testResults.value[acc.id] = { outcome: 'network_error', message: errorMessage(err) }
  } finally {
    testingIds.value[acc.id] = false
  }
}

async function toggleAccountEnabled(acc: UpstreamAccountView) {
  try {
    if (acc.enabled) {
      await accessApi.disableUpstream(acc.id)
    } else {
      await accessApi.enableUpstream(acc.id)
    }
    await loadUpstreams()
  } catch (err) {
    ElNotification({ title: '操作失败', message: errorMessage(err), type: 'error', position: 'top-right', duration: 5000 })
  }
}

async function removeAccount(acc: UpstreamAccountView) {
  try {
    await ElMessageBox.confirm(`确认删除上游账号「${acc.name}」吗？`, '确认删除', {
      type: 'warning',
      confirmButtonText: '确认删除',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  try {
    await accessApi.deleteUpstream(acc.id)
    delete testResults.value[acc.id]
    delete testingIds.value[acc.id]
    ElNotification({ title: '已删除', message: `上游账号「${acc.name}」已删除`, type: 'success', position: 'top-right', duration: 3000 })
    await loadUpstreams()
  } catch (err) {
    ElNotification({ title: '删除失败', message: errorMessage(err), type: 'error', position: 'top-right', duration: 5000 })
  }
}

function breakerLabel(acc: UpstreamAccountView) {
  const b = acc.breaker
  if (!b) return acc.enabled && acc.has_credential ? '待命' : '未就绪'
  if (b.state === 'open') return `熔断（连续失败 ${b.consecutive_failures}）`
  if (b.state === 'half_open') return '半开探测'
  return '正常'
}

function breakerBadgeClass(acc: UpstreamAccountView) {
  const state = acc.breaker?.state
  if (state === 'open') return 'badge--disabled'
  if (state === 'half_open') return 'badge--warn'
  if (acc.enabled && acc.has_credential) return 'badge--active'
  return ''
}

function formatTime(value: string | null) {
  return value ? new Date(value).toLocaleString('zh-CN') : '—'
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
      <el-dialog :model-value="viewingKeyId !== null" title="查看密钥" width="500px" :close-on-click-modal="false" @update:model-value="(val: boolean) => { if (!val) viewingKeyId = null }">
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

    <!-- 上游账号池部分：双协议完全独立调度、互不跨协议转换 -->
    <section v-for="proto in PROTOCOLS" :key="proto" class="card" :data-testid="`upstream-pool-${proto}`">
      <div class="card__head">
        <div>
          <h2>{{ PROTOCOL_LABEL[proto] ?? proto }} 上游账号池</h2>
          <p class="muted">按高优先级分层加权轮询，被动熔断保护与同协议故障转移；支持单账号模型改写。</p>
        </div>
        <button class="btn btn--primary" type="button" :data-testid="`add-upstream-${proto}`" @click="openCreateUpstream(proto)">
          新增账号
        </button>
      </div>

      <p v-if="accountsForProtocol(proto).length === 0" class="muted">暂无上游账号，请点击“新增账号”添加端点。</p>

      <div v-else class="upstream-table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>名称 / 地址</th>
              <th>模型改写</th>
              <th>优先级 / 权重</th>
              <th>状态 / 熔断</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="acc in accountsForProtocol(proto)" :key="acc.id" :data-testid="`upstream-row-${acc.id}`">
              <td>
                <div><strong>{{ acc.name }}</strong></div>
                <div class="muted mono-text">{{ acc.base_url }}</div>
                <div v-if="testResults[acc.id]" class="muted" :data-testid="`test-result-${acc.id}`">
                  测试：{{ testResults[acc.id].message }}
                </div>
              </td>
              <td>{{ acc.model || '透传原模型' }}</td>
              <td>优先级 {{ acc.priority }} · 权重 {{ acc.weight }}</td>
              <td>
                <span class="badge" :class="acc.enabled ? 'badge--active' : 'badge--disabled'">
                  {{ acc.enabled ? '已启用' : '已停用' }}
                </span>
                <span class="badge" :class="acc.has_credential ? 'badge--active' : ''">
                  {{ acc.has_credential ? '有凭证' : '无凭证' }}
                </span>
                <span class="badge" :class="breakerBadgeClass(acc)">
                  {{ breakerLabel(acc) }}
                </span>
              </td>
              <td class="row-actions">
                <button
                  class="btn btn--small"
                  type="button"
                  :disabled="testingIds[acc.id]"
                  :data-testid="`test-upstream-${acc.id}`"
                  @click="testAccountRow(acc)"
                >
                  {{ testingIds[acc.id] ? '测试中…' : '测试' }}
                </button>
                <button
                  v-if="acc.enabled"
                  class="btn btn--small btn--danger"
                  type="button"
                  :data-testid="`disable-upstream-${acc.id}`"
                  @click="toggleAccountEnabled(acc)"
                >
                  停用
                </button>
                <button
                  v-else
                  class="btn btn--small"
                  type="button"
                  :data-testid="`enable-upstream-${acc.id}`"
                  @click="toggleAccountEnabled(acc)"
                >
                  启用
                </button>
                <button class="btn btn--small" type="button" :data-testid="`edit-upstream-${acc.id}`" @click="openEditUpstream(acc)">
                  编辑
                </button>
                <button class="btn btn--small btn--danger" type="button" :data-testid="`delete-upstream-${acc.id}`" @click="removeAccount(acc)">
                  删除
                </button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <!-- 上游账号新增/编辑对话框 -->
    <el-dialog :model-value="upstreamDialogOpen" :title="editingAccountId === null ? '新增上游账号' : '编辑上游账号'" width="540px" @update:model-value="onUpstreamDialogToggle">
      <form class="upstream-form" novalidate data-testid="upstream-form" @submit.prevent="submitUpstreamForm">
        <label class="field">
          <span>协议</span>
          <input :value="PROTOCOL_LABEL[upstreamForm.protocol] ?? upstreamForm.protocol" class="input" type="text" disabled />
        </label>
        <label class="field">
          <span>账号名称 <span style="color: #c0392b;">*</span></span>
          <input v-model="upstreamForm.name" class="input" type="text" placeholder="如 主节点" data-testid="upstream-form-name" />
        </label>
        <label class="field">
          <span>上游地址 <span style="color: #c0392b;">*</span></span>
          <input
            v-model="upstreamForm.base_url"
            class="input"
            type="text"
            :placeholder="`如 https://api.example.com/v1（自动补全为 …/v1/${upstreamForm.protocol}）`"
            data-testid="upstream-form-base-url"
          />
        </label>
        <label class="field">
          <span>模型改写（留空透传调用方 model）</span>
          <input v-model="upstreamForm.model" class="input" type="text" placeholder="例如 glm-5" data-testid="upstream-form-model" />
        </label>
        <div class="field-row">
          <label class="field">
            <span>优先级（大优先）</span>
            <input v-model.number="upstreamForm.priority" class="input" type="number" data-testid="upstream-form-priority" />
          </label>
          <label class="field">
            <span>权重（1-1000）</span>
            <input v-model.number="upstreamForm.weight" class="input" type="number" min="1" max="1000" data-testid="upstream-form-weight" />
          </label>
          <label class="field">
            <span>超时（毫秒，0 为全局默认）</span>
            <input v-model.number="upstreamForm.timeout_ms" class="input" type="number" min="0" max="120000" data-testid="upstream-form-timeout" />
          </label>
        </div>
        <label class="field">
          <span>凭证（只写不读）</span>
          <input
            v-model="upstreamForm.credential"
            class="input"
            type="password"
            autocomplete="new-password"
            :placeholder="editingHasCred ? '已配置，留空保持不变' : '未配置'"
            :disabled="upstreamForm.clearCredential"
            data-testid="upstream-form-credential"
          />
        </label>
        <label v-if="editingAccountId !== null" class="field field--inline">
          <input v-model="upstreamForm.clearCredential" type="checkbox" data-testid="upstream-form-clear-cred" />
          <span>清除现有凭证</span>
        </label>
        <label class="field field--inline">
          <input v-model="upstreamForm.enabled" type="checkbox" data-testid="upstream-form-enabled" />
          <span>启用此账号参与池调度</span>
        </label>

        <p v-if="upstreamDialogError" class="alert" role="alert">{{ upstreamDialogError }}</p>
        <p v-if="upstreamDialogTestResult" class="muted" data-testid="upstream-dialog-test-result">
          测试结果：{{ upstreamDialogTestResult.message }}
        </p>

        <div class="upstream-form__actions">
          <button
            class="btn btn--small"
            type="button"
            :disabled="upstreamDialogTesting"
            data-testid="upstream-form-test"
            @click="testDialogUpstream"
          >
            {{ upstreamDialogTesting ? '测试中…' : '测试连通性' }}
          </button>
          <button class="btn" type="button" @click="onUpstreamDialogToggle(false)">取消</button>
          <button class="btn btn--primary" type="submit" :disabled="upstreamSaving" data-testid="upstream-form-submit">
            {{ upstreamSaving ? '保存中…' : '保存' }}
          </button>
        </div>
      </form>
    </el-dialog>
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
.card__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 1rem;
  margin-bottom: 0.75rem;
}
.upstream-table-wrap {
  overflow-x: auto;
}
.data-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.9rem;
}
.data-table th,
.data-table td {
  text-align: left;
  padding: 0.6rem 0.5rem;
  border-bottom: 1px solid var(--c-border, rgba(0, 0, 0, 0.08));
  vertical-align: middle;
}
.mono-text {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 0.82rem;
  word-break: break-all;
}
.row-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 0.35rem;
}
.field-row {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 0.6rem;
}
.badge--warn {
  background: rgba(245, 158, 11, 0.14);
  color: #b45309;
}
</style>
