<script setup lang="ts">
import { ElMessageBox, ElNotification } from 'element-plus'
import { computed, onMounted, ref } from 'vue'
import {
  accessApi,
  type ApiKeyMeta,
  type CreatedKey,
  type PolicyGroupInput,
  type PolicyGroupView,
  type TestResult,
  type UpstreamAccountInput,
  type UpstreamAccountView,
} from '../api/access'
import { configApi, type Category } from '../api/config'
import AppLayout from '../components/AppLayout.vue'
import { errorMessage } from '../utils/errors'

const keys = ref<ApiKeyMeta[]>([])
const upstreamAccounts = ref<UpstreamAccountView[]>([])
const policyGroups = ref<PolicyGroupView[]>([])
const categories = ref<Category[]>([])
const bindingKeyIds = ref<Record<number, boolean>>({})
const loadError = ref('')

// 签发对话框与明文展示。
const showCreateDialog = ref(false)
const creating = ref(false)
const newName = ref('')
const newKeyPolicyGroupId = ref('')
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
  await Promise.all([loadKeys(), loadUpstreams(), loadPolicyGroups(), loadCategories()])
})

async function loadPolicyGroups() {
  try {
    const res = await accessApi.listPolicyGroups()
    policyGroups.value = res.policy_groups
  } catch (err) {
    ElNotification({
      title: '加载策略组失败',
      message: errorMessage(err),
      type: 'error',
      position: 'top-right',
      duration: 5000,
    })
  }
}

async function loadCategories() {
  try {
    const res = await configApi.listCategories()
    categories.value = res.categories
  } catch {
    // 分类列表仅用于策略组勾选建议，缺失时保持当前已选项不报错
  }
}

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
    const pgID = newKeyPolicyGroupId.value === '' ? null : Number(newKeyPolicyGroupId.value)
    issued.value = await accessApi.createKey(newName.value.trim(), pgID)
    copied.value = false
    showCreateDialog.value = false
    newName.value = ''
    newKeyPolicyGroupId.value = ''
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

function resetCreateKeyDialog() {
  newName.value = ''
  newKeyPolicyGroupId.value = ''
  createError.value = ''
}

function openCreateKeyDialog() {
  resetCreateKeyDialog()
  showCreateDialog.value = true
}

function closeIssued() {
  issued.value = null
  copied.value = false
  showCreateDialog.value = false
  resetCreateKeyDialog()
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

// 调用方策略组编辑/新建/绑定状态。
const pgDialogOpen = ref(false)
const editingPgId = ref<number | null>(null)
const pgSaving = ref(false)
const pgDialogError = ref('')
const pgForm = ref<{
  name: string
  description: string
  injection_mode: '' | 'append' | 'replace' | 'full_replace'
  categoriesInherit: boolean
  selectedCodes: string[]
  rateInherit: boolean
  blind_sample_rate: number | string
}>({
  name: '',
  description: '',
  injection_mode: '',
  categoriesInherit: true,
  selectedCodes: [],
  rateInherit: true,
  blind_sample_rate: '0',
})

const selectableCategories = computed(() => {
  const map = new Map<string, { code: string; name: string; active: boolean }>()
  for (const cat of categories.value) {
    map.set(cat.code, { code: cat.code, name: cat.name, active: cat.enabled && cat.inject })
  }
  for (const code of pgForm.value.selectedCodes) {
    if (!map.has(code)) {
      map.set(code, { code, name: code, active: false })
    }
  }
  return Array.from(map.values())
})

function openCreatePolicyGroup() {
  editingPgId.value = null
  pgDialogError.value = ''
  pgForm.value = {
    name: '',
    description: '',
    injection_mode: '',
    categoriesInherit: true,
    selectedCodes: categories.value.filter((c) => c.enabled && c.inject).map((c) => c.code),
    rateInherit: true,
    blind_sample_rate: '0',
  }
  pgDialogOpen.value = true
}

function openEditPolicyGroup(pg: PolicyGroupView) {
  editingPgId.value = pg.id
  pgDialogError.value = ''
  pgForm.value = {
    name: pg.name,
    description: pg.description ?? '',
    injection_mode: pg.injection_mode ?? '',
    categoriesInherit: pg.category_codes === null,
    selectedCodes: pg.category_codes ? [...pg.category_codes] : [],
    rateInherit: pg.blind_sample_rate === null,
    blind_sample_rate: pg.blind_sample_rate === null ? '0' : String(pg.blind_sample_rate),
  }
  pgDialogOpen.value = true
}

function togglePgCategory(code: string, checked: boolean) {
  const set = new Set(pgForm.value.selectedCodes)
  if (checked) {
    set.add(code)
  } else {
    set.delete(code)
  }
  pgForm.value.selectedCodes = Array.from(set)
}

async function submitPolicyGroup() {
  if (pgSaving.value) return
  pgDialogError.value = ''
  const name = pgForm.value.name.trim()
  if (!name || Array.from(name).length > 100) {
    pgDialogError.value = '请填写策略组名称且不超过 100 字'
    return
  }
  let blindRate: number | null = null
  if (!pgForm.value.rateInherit) {
    const raw = String(pgForm.value.blind_sample_rate).trim()
    const parsed = Number(raw)
    if (raw === '' || Number.isNaN(parsed) || parsed < 0 || parsed > 1) {
      pgDialogError.value = '盲测采样率必须在 0 到 1 之间'
      return
    }
    blindRate = parsed
  }
  const payload: PolicyGroupInput = {
    name,
    description: pgForm.value.description.trim(),
    injection_mode: pgForm.value.injection_mode,
    category_codes: pgForm.value.categoriesInherit ? null : [...pgForm.value.selectedCodes],
    blind_sample_rate: blindRate,
  }
  pgSaving.value = true
  try {
    if (editingPgId.value === null) {
      await accessApi.createPolicyGroup(payload)
      ElNotification({ title: '已创建', message: `策略组「${name}」已创建`, type: 'success', position: 'top-right', duration: 3000 })
    } else {
      await accessApi.updatePolicyGroup(editingPgId.value, payload)
      ElNotification({ title: '已更新', message: `策略组「${name}」已更新`, type: 'success', position: 'top-right', duration: 3000 })
    }
    pgDialogOpen.value = false
    await Promise.all([loadPolicyGroups(), loadKeys()])
  } catch (err) {
    pgDialogError.value = errorMessage(err)
  } finally {
    pgSaving.value = false
  }
}

async function removePolicyGroup(pg: PolicyGroupView) {
  try {
    await ElMessageBox.confirm(`确认删除策略组「${pg.name}」吗？若仍有密钥绑定该策略组，将无法删除。`, '确认删除', {
      type: 'warning',
      confirmButtonText: '确认删除',
      cancelButtonText: '取消',
    })
  } catch {
    return
  }
  try {
    await accessApi.deletePolicyGroup(pg.id)
    ElNotification({ title: '已删除', message: `策略组「${pg.name}」已删除`, type: 'success', position: 'top-right', duration: 3000 })
    await loadPolicyGroups()
  } catch (err) {
    ElNotification({ title: '删除失败', message: errorMessage(err), type: 'error', position: 'top-right', duration: 5000 })
  }
}

function isPolicyGroupInList(id?: number | null) {
  if (id == null) return false
  return policyGroups.value.some((pg) => pg.id === id)
}

async function onChangeKeyPolicyGroup(row: ApiKeyMeta, rawValue: string, el: HTMLSelectElement) {
  if (bindingKeyIds.value[row.id]) return
  const nextID = rawValue === '' ? null : Number(rawValue)
  bindingKeyIds.value[row.id] = true
  try {
    const res = await accessApi.setKeyPolicyGroup(row.id, nextID)
    if (res?.api_key) {
      row.policy_group_id = res.api_key.policy_group_id ?? nextID
      if (res.api_key.policy_group_name !== undefined) {
        row.policy_group_name = res.api_key.policy_group_name
      }
    } else {
      row.policy_group_id = nextID
    }
    ElNotification({
      title: '已更新',
      message: `密钥「${row.name || row.id}」策略绑定已更新`,
      type: 'success',
      position: 'top-right',
      duration: 3000,
    })
    await loadKeys()
  } catch (err) {
    el.value = row.policy_group_id == null ? '' : String(row.policy_group_id)
    ElNotification({ title: '绑定失败', message: errorMessage(err), type: 'error', position: 'top-right', duration: 5000 })
  } finally {
    bindingKeyIds.value[row.id] = false
  }
}

function formatPgCategoryScope(pg: PolicyGroupView) {
  if (pg.category_codes === null) return '继承全局'
  if (pg.category_codes.length === 0) return '不注入（空列表）'
  return pg.category_codes.join(', ')
}

function formatPgSampleRate(rate: number | null) {
  if (rate === null) return '继承全局'
  return `${Math.round(rate * 1000) / 10}% (${rate})`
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

      <button class="btn btn--primary" type="button" data-testid="open-create-key" @click="openCreateKeyDialog" style="margin-bottom: 1rem;">
        + 签发密钥
      </button>

      <!-- 签发密钥对话框 -->
      <el-dialog v-model="showCreateDialog" title="签发新密钥" width="500px" :close-on-click-modal="false" @closed="resetCreateKeyDialog">
        <form @submit.prevent="submitCreate">
          <label class="field" style="margin-bottom: 1rem;">
            <span>密钥备注名称</span>
            <input v-model="newName" class="input" type="text" maxlength="128" placeholder="例如：测试应用" aria-label="密钥名称" autofocus data-testid="create-key-input" />
          </label>
          <label class="field" style="margin-bottom: 1rem;">
            <span>绑定策略组（可选）</span>
            <select v-model="newKeyPolicyGroupId" class="input" aria-label="绑定策略组" data-testid="create-key-policy-group">
              <option value="">默认（继承全局配置）</option>
              <option v-for="pg in policyGroups" :key="pg.id" :value="String(pg.id)">{{ pg.name }}</option>
            </select>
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
          <el-table-column label="策略组" min-width="175">
            <template #default="{ row }">
              <select
                class="input input--compact"
                :disabled="Boolean(bindingKeyIds[row.id])"
                :value="row.policy_group_id == null ? '' : String(row.policy_group_id)"
                :aria-label="`密钥 ${row.name || row.id} 策略组`"
                :data-testid="`key-policy-select-${row.id}`"
                @change="onChangeKeyPolicyGroup(row, ($event.target as HTMLSelectElement).value, $event.target as HTMLSelectElement)"
              >
                <option value="">默认（继承全局）</option>
                <option v-if="row.policy_group_id != null && !isPolicyGroupInList(row.policy_group_id)" :value="String(row.policy_group_id)">
                  {{ row.policy_group_name || `策略组 #${row.policy_group_id}` }}
                </option>
                <option v-for="pg in policyGroups" :key="pg.id" :value="String(pg.id)">{{ pg.name }}</option>
              </select>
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

    <!-- 调用方策略组部分：仅覆写注入模式、注入分类与盲测采样率 -->
    <section class="card" data-testid="policy-groups-section">
      <div class="card__head">
        <div>
          <h2>调用方策略组</h2>
          <p class="muted">为不同 API Key 绑定差异化策略：可覆写注入模式、启用分类范围与盲测采样率；留空或勾选继承时沿用全局配置。</p>
        </div>
        <button class="btn btn--primary" type="button" data-testid="add-policy-group-btn" @click="openCreatePolicyGroup">
          新增策略组
        </button>
      </div>

      <p v-if="policyGroups.length === 0" class="muted">暂无策略组，所有 API Key 默认使用全局设置。</p>

      <div v-else class="upstream-table-wrap">
        <table class="data-table">
          <thead>
            <tr>
              <th>名称 / 说明</th>
              <th>注入模式</th>
              <th>注入分类范围</th>
              <th>盲测采样率</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="pg in policyGroups" :key="pg.id" :data-testid="`policy-group-row-${pg.id}`">
              <td>
                <div><strong>{{ pg.name }}</strong></div>
                <div v-if="pg.description" class="muted">{{ pg.description }}</div>
              </td>
              <td>{{ pg.injection_mode || '继承全局' }}</td>
              <td>{{ formatPgCategoryScope(pg) }}</td>
              <td>{{ formatPgSampleRate(pg.blind_sample_rate) }}</td>
              <td class="row-actions">
                <button class="btn btn--small" type="button" :data-testid="`edit-policy-group-${pg.id}`" @click="openEditPolicyGroup(pg)">
                  编辑
                </button>
                <button class="btn btn--small btn--danger" type="button" :data-testid="`delete-policy-group-${pg.id}`" @click="removePolicyGroup(pg)">
                  删除
                </button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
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

    <!-- 策略组新建/编辑对话框 -->
    <el-dialog
      v-model="pgDialogOpen"
      :title="editingPgId === null ? '新增策略组' : '编辑策略组'"
      width="560px"
      :close-on-click-modal="false"
    >
      <form class="upstream-form" @submit.prevent="submitPolicyGroup">
        <label class="field">
          <span>策略组名称</span>
          <input v-model="pgForm.name" class="input" type="text" maxlength="100" data-testid="pg-form-name" />
        </label>
        <label class="field">
          <span>说明（可选）</span>
          <input v-model="pgForm.description" class="input" type="text" maxlength="500" data-testid="pg-form-desc" />
        </label>
        <label class="field">
          <span>注入模式（injection_mode）</span>
          <select v-model="pgForm.injection_mode" class="input" data-testid="pg-form-mode">
            <option value="">继承全局设置</option>
            <option value="append">追加（append）</option>
            <option value="replace">替换（replace）</option>
            <option value="full_replace">完全替换（full_replace）</option>
          </select>
        </label>

        <div class="pg-fieldset">
          <label class="field field--inline">
            <input v-model="pgForm.categoriesInherit" type="checkbox" data-testid="pg-form-cat-inherit" />
            <span>注入分类范围：继承全局启用且可注入分类</span>
          </label>
          <div v-if="!pgForm.categoriesInherit" class="pg-cat-grid">
            <p v-if="selectableCategories.length === 0" class="muted">暂无可选分类；留空即表示该组不注入任何自定义分类。</p>
            <label v-for="cat in selectableCategories" :key="cat.code" class="field field--inline">
              <input
                type="checkbox"
                :checked="pgForm.selectedCodes.includes(cat.code)"
                :data-testid="`pg-cat-checkbox-${cat.code}`"
                @change="togglePgCategory(cat.code, ($event.target as HTMLInputElement).checked)"
              />
              <span>
                {{ cat.name }} ({{ cat.code }})<template v-if="!cat.active"> [当前全局未开启/未注入]</template>
              </span>
            </label>
          </div>
        </div>

        <div class="pg-fieldset">
          <label class="field field--inline">
            <input v-model="pgForm.rateInherit" type="checkbox" data-testid="pg-form-rate-inherit" />
            <span>盲测采样率：继承全局采样率</span>
          </label>
          <label v-if="!pgForm.rateInherit" class="field">
            <span>覆盖采样率（0.0 到 1.0）</span>
            <input
              v-model="pgForm.blind_sample_rate"
              class="input"
              type="number"
              min="0"
              max="1"
              step="0.01"
              data-testid="pg-form-rate"
            />
          </label>
        </div>

        <p v-if="pgDialogError" class="alert" role="alert">{{ pgDialogError }}</p>

        <div class="upstream-form__actions">
          <button class="btn" type="button" @click="pgDialogOpen = false">取消</button>
          <button class="btn btn--primary" type="submit" :disabled="pgSaving" data-testid="pg-form-submit">
            {{ pgSaving ? '保存中…' : '保存' }}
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
.input--compact {
  padding: 0.28rem 0.45rem;
  font-size: 0.85rem;
  min-width: 140px;
}
.pg-fieldset {
  border: 1px solid var(--c-border, rgba(0, 0, 0, 0.1));
  border-radius: 6px;
  padding: 0.65rem 0.75rem;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}
.pg-cat-grid {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem 1rem;
  padding-left: 1.25rem;
}
</style>
