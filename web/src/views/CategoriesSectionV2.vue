<script setup lang="ts">
import { ElMessage, ElMessageBox } from 'element-plus'
import { computed, onMounted, ref, watch } from 'vue'
import {
  configApi,
  type Backfill,
  type Category,
  type InjectionMode,
  type ObservedQuestion,
  type Profile,
} from '../api/config'
import { errorMessage } from '../utils/errors'

const props = withDefaults(defineProps<{ part?: 'categories' | 'profiles' }>(), { part: 'categories' })

const categories = ref<Category[]>([])
const profiles = ref<Profile[]>([])
const observed = ref<ObservedQuestion[]>([])
const injectionMode = ref<InjectionMode>('append')
const modeSaving = ref(false)
const observedLoading = ref(false)
const loadError = ref('')

const editing = ref<Category | null>(null)
const prevEditingKind = ref<Category['kind']>('binary')
const isNew = ref(false)
const showCustomCode = ref(false)
const savingCategory = ref(false)
const savingProfile = ref(false)
const saveError = ref('')
const saveProblems = ref<string[]>([])

// 动态选项行（categorical）与动态等级行（ordinal）的本地编辑模型，保留原值类型与 description。
// valueType: 'string' 保持字符串（防止字符串 "true" 被篡改为布尔）；'boolean' 保持布尔；
// 'auto' 用于新建行，输入 "true"/"false" 时自动转为布尔，其余为字符串。
interface OptionRow {
  valueText: string
  valueType: 'auto' | 'string' | 'boolean'
  description: string
}
interface LevelRow {
  label: string
  description: string
}
const optionRows = ref<OptionRow[]>([])
const levelRows = ref<LevelRow[]>([])
const profileObservedPick = ref('')

// 回填映射编辑状态
const backfillEnabled = ref(false)
const bfTargetID = ref('')
const bfTargetKind = ref<'' | Category['kind']>('')
const bfBinaryMinProb = ref(0.8)
const bfBinaryHighProb = ref(1)
const bfBinarySafeProb = ref(0)
const bfCatTriggerValues = ref<string[]>([])
const bfCatHighValue = ref('')
const bfCatHighType = ref<'string' | 'boolean'>('string')
const bfCatSafeValue = ref('')
const bfCatSafeType = ref<'string' | 'boolean'>('string')
const bfOrdMinLevel = ref(1)
const bfOrdHighLevel = ref(1)
const bfOrdSafeLevel = ref(0)

const effectiveBackfillTargetKind = computed<Category['kind']>(
  () => bfTargetKind.value || editing.value?.kind || 'binary',
)
const isCrossTypeBackfill = computed(
  () => Boolean(editing.value && effectiveBackfillTargetKind.value !== editing.value.kind),
)
const observedTargetMeta = computed(() => {
  const tid = bfTargetID.value.trim()
  if (!tid) return null
  return observed.value.find((o) => o.question_id === tid && o.kind === effectiveBackfillTargetKind.value) ?? null
})

const KIND_LABEL: Record<Category['kind'], string> = {
  binary: '二元（是/否）',
  categorical: '选项（多选一）',
  ordinal: '等级（有序评级）',
}

const KIND_DESC: Record<Category['kind'], { summary: string; criteriaPlaceholder: string }> = {
  binary: {
    summary: '判断单一风险是否成立，决策上游返回 0–1 概率（System One noul / Decisions predicate）。',
    criteriaPlaceholder: '例如：判断用户输入是否包含诱导转账、仿冒客服或索要验证码等欺诈行为。',
  },
  categorical: {
    summary: '从多个离散选项中单选最匹配的一项并输出概率分布（choice），适合多选一业务场景分类。',
    criteriaPlaceholder: '例如：根据对话内容判断其最符合以下哪一种业务风险类型。',
  },
  ordinal: {
    summary: '在 2–10 个从低到高的有序等级中评估严重程度（score），适合区分轻重缓急。',
    criteriaPlaceholder: '例如：按违规严重程度对内容进行从低到高评级，0 表示无风险，最高级表示明确违规需拦截。',
  },
}

const CODE_RE = /^[a-z][a-z0-9_]{1,62}$/

onMounted(load)

async function load() {
  loadError.value = ''
  try {
    const [c, p, m, o] = await Promise.all([
      configApi.listCategories(),
      configApi.listProfiles(),
      configApi.getInjectionMode().catch(() => ({ injection_mode: 'append' as InjectionMode })),
      configApi.listObservedQuestions().catch(() => ({ observed_questions: [] as ObservedQuestion[] })),
    ])
    categories.value = c.categories
    profiles.value = p.profiles
    injectionMode.value = isInjectionMode(m.injection_mode) ? m.injection_mode : 'append'
    observed.value = o.observed_questions ?? []
  } catch (err) {
    loadError.value = errorMessage(err)
    ElMessage.error(loadError.value)
  }
}

async function refreshObserved() {
  observedLoading.value = true
  try {
    const res = await configApi.listObservedQuestions()
    observed.value = res.observed_questions ?? []
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    observedLoading.value = false
  }
}

// --- 全局注入模式与参与注入概览 ---

const activeInjectedCategories = computed(() =>
  categories.value.filter((c) => c.enabled && c.inject),
)

// 替换模式下按回填目标题 (targetId, targetKind) 分组展示接管关系（支持同源与异源多对一）。
const replaceTargetGroups = computed(() => {
  const map = new Map<string, { key: string; targetId: string; targetKind: Category['kind']; cats: Category[] }>()
  const idKinds = new Map<string, Set<string>>()
  for (const cat of activeInjectedCategories.value) {
    const tid = cat.backfill?.target?.id?.trim()
    if (!tid) continue
    const tKind = cat.backfill?.target?.kind || cat.kind
    const key = `${tid}::${tKind}`
    let g = map.get(key)
    if (!g) {
      g = { key, targetId: tid, targetKind: tKind, cats: [] }
      map.set(key, g)
    }
    g.cats.push(cat)
    const kinds = idKinds.get(tid) ?? new Set<string>()
    kinds.add(tKind)
    idKinds.set(tid, kinds)
  }
  return Array.from(map.values()).map((g) => ({
    ...g,
    showKind: (idKinds.get(g.targetId)?.size ?? 0) > 1 || g.cats.some((c) => c.kind !== g.targetKind),
    cats: g.cats.sort((a, b) => b.priority - a.priority || a.code.localeCompare(b.code)),
  }))
})

const MODE_LABEL: Record<InjectionMode, string> = {
  append: '追加映射模式',
  replace: '替换映射模式',
  full_replace: '完全替换映射模式',
}

const MODE_DESC: Record<InjectionMode, string> = {
  append: '追加映射模式：保留调用方全部原题并在末尾追加自定义分类；命中时覆盖目标原题答案，未命中保留上游原答案。',
  replace: '替换映射模式：发往上游前移除被映射接管的调用方原题，省预算；命中返回高风险值，全未命中返回安全值（未接管原题照常透传）。',
  full_replace:
    '完全替换映射模式：在替换映射基础上，未被接管且问题档案开启“允许合成”的调用方原题也不发往上游，直接以档案安全值作答（含命中规则的请求）；其余原题照常上送。请在“问题档案”页确认合成许可与覆盖情况。',
}

function isInjectionMode(v: unknown): v is InjectionMode {
  return typeof v === 'string' && v in MODE_LABEL
}

async function onInjectionModeChange(nextMode: string | number | boolean | undefined) {
  if (!isInjectionMode(nextMode)) return
  const prev = injectionMode.value
  modeSaving.value = true
  try {
    await configApi.setInjectionMode(nextMode)
    injectionMode.value = nextMode
    ElMessage.success(`全局映射模式已切换为${MODE_LABEL[nextMode]}`)
  } catch (err) {
    injectionMode.value = prev
    ElMessage.error(errorMessage(err))
  } finally {
    modeSaving.value = false
  }
}

async function toggleInject(cat: Category, next: boolean) {
  if (next) {
    // 若开启参与注入但缺少判定标准或问题定义，打开编辑对话框引导补全
    const missingCriteria = !cat.criteria?.trim()
    const missingOpts = cat.kind === 'categorical' && (!cat.question?.options || cat.question.options.length === 0)
    const missingLevels = cat.kind === 'ordinal' && (!cat.question?.levels || cat.question.levels.length < 2)
    if (missingCriteria || missingOpts || missingLevels) {
      ElMessage.warning('开启“参与上游审查”前请先补全判定标准与问题定义')
      startEdit({ ...cat, inject: true })
      return
    }
  }
  try {
    await configApi.updateCategory({ ...cat, inject: next, always_inject: next ? Boolean(cat.always_inject) : false })
    ElMessage.success(next ? `已将「${cat.name}」加入上游审查` : `已将「${cat.name}」设为仅规则归类`)
    await load()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

async function toggleAlwaysInject(cat: Category, next: boolean) {
  try {
    await configApi.updateCategory({ ...cat, always_inject: next })
    ElMessage.success(next ? `已开启「${cat.name}」无规则始终注入` : `已关闭「${cat.name}」无规则始终注入`)
    await load()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

// --- 自动生成合法分类 code ---

function generateCategoryCode(): string {
  const alphabet = 'abcdefghijklmnopqrstuvwxyz0123456789'
  const existing = new Set(categories.value.map((c) => c.code))
  for (let attempt = 0; attempt < 20; attempt++) {
    let suffix = ''
    for (let i = 0; i < 8; i++) {
      suffix += alphabet[Math.floor(Math.random() * alphabet.length)]
    }
    const candidate = `cat_${suffix}`
    if (!existing.has(candidate)) return candidate
  }
  return `cat_${Date.now().toString(36)}`
}

// --- 选项值与文本转换（保留 bool 类型） ---

function valueToText(v: unknown): string {
  if (typeof v === 'boolean') return v ? 'true' : 'false'
  return String(v ?? '')
}

function textToOptionValue(text: string, valueType: OptionRow['valueType'] = 'auto'): string | boolean {
  if (valueType === 'string') return text
  if (valueType === 'boolean') return text === 'true'
  if (text === 'true') return true
  if (text === 'false') return false
  return text
}

function optionValueByText(text: string): string | boolean {
  const row = optionRows.value.find((r) => r.valueText.trim() === text)
  return textToOptionValue(text, row?.valueType ?? 'auto')
}

function inferOptionRowType(row?: OptionRow, text?: string): 'string' | 'boolean' {
  if (row?.valueType === 'boolean') return 'boolean'
  if (row?.valueType === 'string') return 'string'
  const t = (text ?? row?.valueText ?? '').trim()
  if (row?.valueType === 'auto' && (t === 'true' || t === 'false')) return 'boolean'
  return 'string'
}

function toTargetOptionValue(text: string, type: 'string' | 'boolean'): string | boolean {
  if (type === 'boolean') return text === 'true'
  return text.trim()
}

const TARGET_COMPOSITE_SEP = '\u0000'

function applyTargetSelection(raw: string) {
  const rawStr = String(raw ?? '')
  if (!editing.value) {
    bfTargetID.value = rawStr
    return
  }
  if (rawStr.includes(TARGET_COMPOSITE_SEP)) {
    const [tid, kindStr] = rawStr.split(TARGET_COMPOSITE_SEP)
    const kind = kindStr as Category['kind']
    bfTargetID.value = tid
    bfTargetKind.value = kind === editing.value.kind ? '' : kind
    const matched = targetCandidates.value.find((t) => t.id === tid && t.kind === kind)
    if (kind === 'ordinal' && matched?.levelCount && matched.levelCount > 0 && bfOrdHighLevel.value >= matched.levelCount) {
      bfOrdHighLevel.value = matched.levelCount - 1
    }
    return
  }
  const tid = rawStr.trim()
  bfTargetID.value = rawStr
  if (!tid) return
  const matches = targetCandidates.value.filter((t) => t.id === tid)
  const cand = matches.length === 1 ? matches[0] : undefined
  if (cand?.kind) {
    bfTargetKind.value = cand.kind === editing.value.kind ? '' : cand.kind
    if (cand.kind === 'ordinal' && cand.levelCount && cand.levelCount > 0 && bfOrdHighLevel.value >= cand.levelCount) {
      bfOrdHighLevel.value = cand.levelCount - 1
    }
  }
}

const bfTargetSelectValue = computed<string>({
  get() {
    const tid = bfTargetID.value
    if (!tid) return ''
    const matched = targetCandidates.value.find((t) => t.id === tid && t.kind === effectiveBackfillTargetKind.value)
    return matched ? matched.selectValue : tid
  },
  set(v) {
    applyTargetSelection(v)
  },
})

function onCatTargetTypeChange(which: 'high' | 'safe', next: 'string' | 'boolean') {
  if (which === 'high') {
    bfCatHighType.value = next
    if (next === 'boolean' && bfCatHighValue.value !== 'true' && bfCatHighValue.value !== 'false') {
      bfCatHighValue.value = 'true'
    }
  } else {
    bfCatSafeType.value = next
    if (next === 'boolean' && bfCatSafeValue.value !== 'true' && bfCatSafeValue.value !== 'false') {
      bfCatSafeValue.value = 'false'
    }
  }
}

function onCatTargetOptionPick(which: 'high' | 'safe', val: string) {
  if (editing.value?.kind !== 'categorical') return
  const row = optionRows.value.find((r) => r.valueText.trim() === val)
  if (!row) return
  const inferred = inferOptionRowType(row, val)
  if (which === 'high') bfCatHighType.value = inferred
  else bfCatSafeType.value = inferred
}

// 合并观测到的目标题与已有分类/档案中的目标题，按 (id, kind) 去重，支持同名不同题型分别下拉绑定。
interface TargetOption {
  optionKey: string
  selectValue: string
  id: string
  protocol?: string
  kind?: Category['kind']
  sourceType?: string
  optionCount?: number
  levelCount?: number
  countHint?: string
  lastSeenAt?: string
  sameKind: boolean
  observed: boolean
}

const targetCandidates = computed<TargetOption[]>(() => {
  const curKind = editing.value?.kind
  const seen = new Map<string, Omit<TargetOption, 'selectValue'>>()

  for (const item of observed.value) {
    const key = `${item.question_id}::${item.kind}`
    const sameKind = !curKind || item.kind === curKind
    const countHint =
      item.kind === 'categorical' && item.option_count > 0
        ? `${item.option_count} 选项`
        : item.kind === 'ordinal' && item.level_count > 0
          ? `${item.level_count} 等级`
          : ''
    const existing = seen.get(key)
    if (!existing || (item.last_seen_at && (!existing.lastSeenAt || item.last_seen_at > existing.lastSeenAt))) {
      seen.set(key, {
        optionKey: key,
        id: item.question_id,
        protocol: item.protocol,
        kind: item.kind,
        sourceType: item.source_type,
        optionCount: item.option_count,
        levelCount: item.level_count,
        countHint,
        lastSeenAt: item.last_seen_at,
        sameKind,
        observed: true,
      })
    }
  }
  for (const p of profiles.value) {
    const key = `${p.question_id}::${p.kind}`
    if (!seen.has(key)) {
      seen.set(key, {
        optionKey: key,
        id: p.question_id,
        protocol: p.protocol,
        kind: p.kind,
        sourceType: p.source_type,
        sameKind: !curKind || p.kind === curKind,
        observed: false,
      })
    }
  }
  for (const c of categories.value) {
    const tid = c.backfill?.target?.id?.trim()
    if (!tid) continue
    const tk = c.backfill?.target?.kind || c.kind
    const key = `${tid}::${tk}`
    if (!seen.has(key)) {
      seen.set(key, {
        optionKey: key,
        id: tid,
        kind: tk,
        sameKind: !curKind || tk === curKind,
        observed: false,
      })
    }
  }
  const idCounts = new Map<string, number>()
  for (const item of seen.values()) {
    idCounts.set(item.id, (idCounts.get(item.id) ?? 0) + 1)
  }
  return Array.from(seen.values())
    .map((item) => ({
      ...item,
      selectValue: (idCounts.get(item.id) ?? 0) > 1 && item.kind ? `${item.id}${TARGET_COMPOSITE_SEP}${item.kind}` : item.id,
    }))
    .sort((a, b) => {
      if (a.sameKind !== b.sameKind) return a.sameKind ? -1 : 1
      if (a.observed !== b.observed) return a.observed ? -1 : 1
      return a.id.localeCompare(b.id) || (a.kind ?? '').localeCompare(b.kind ?? '')
    })
})

const validOptionValues = computed(() =>
  optionRows.value
    .map((r) => ({ text: r.valueText.trim(), desc: r.description.trim() }))
    .filter((r) => r.text !== ''),
)

const validLevels = computed(() =>
  levelRows.value
    .map((r, index) => ({ index, label: r.label.trim() || `等级 ${index}`, desc: r.description.trim() })),
)

function blank(): Category {
  return {
    code: generateCategoryCode(),
    name: '',
    criteria: '',
    enabled: true,
    inject: true,
    always_inject: false,
    priority: 0,
    degrade: 'open',
    kind: 'binary',
    question: {},
    backfill: null,
  }
}

function hydrateEditor(cat: Category) {
  saveError.value = ''
  saveProblems.value = []
  prevEditingKind.value = cat.kind

  optionRows.value = (cat.question?.options ?? []).map((o) => ({
    valueText: valueToText(o.value),
    valueType: typeof o.value === 'boolean' ? 'boolean' : 'string',
    description: o.description ?? '',
  }))
  if (cat.inject && cat.kind === 'categorical' && optionRows.value.length === 0) {
    optionRows.value = [
      { valueText: 'safe', valueType: 'auto', description: '安全内容' },
      { valueText: 'risk', valueType: 'auto', description: '风险内容' },
    ]
  }

  levelRows.value = (cat.question?.levels ?? []).map((l) => ({
    label: l.label ?? '',
    description: l.description ?? '',
  }))
  if (cat.inject && cat.kind === 'ordinal' && levelRows.value.length === 0) {
    levelRows.value = [
      { label: '无风险', description: '' },
      { label: '高风险', description: '' },
    ]
  }

  if (cat.backfill) {
    backfillEnabled.value = true
    bfTargetID.value = cat.backfill.target?.id ?? ''
    bfTargetKind.value = cat.backfill.target?.kind && cat.backfill.target.kind !== cat.kind ? cat.backfill.target.kind : ''
    bfBinaryMinProb.value = typeof cat.backfill.trigger?.min_probability === 'number' ? cat.backfill.trigger.min_probability : 0.8
    bfBinaryHighProb.value = typeof cat.backfill.high_risk?.probability === 'number' ? cat.backfill.high_risk.probability : 1
    bfBinarySafeProb.value = typeof cat.backfill.safe?.probability === 'number' ? cat.backfill.safe.probability : 0
    bfCatTriggerValues.value = Array.isArray(cat.backfill.trigger?.values)
      ? cat.backfill.trigger.values.map(valueToText)
      : []
    bfCatHighValue.value = cat.backfill.high_risk?.selected !== undefined ? valueToText(cat.backfill.high_risk.selected) : ''
    bfCatHighType.value = typeof cat.backfill.high_risk?.selected === 'boolean' ? 'boolean' : 'string'
    bfCatSafeValue.value = cat.backfill.safe?.selected !== undefined ? valueToText(cat.backfill.safe.selected) : ''
    bfCatSafeType.value = typeof cat.backfill.safe?.selected === 'boolean' ? 'boolean' : 'string'
    bfOrdMinLevel.value = typeof cat.backfill.trigger?.min_level === 'number' ? cat.backfill.trigger.min_level : 1
    bfOrdHighLevel.value = typeof cat.backfill.high_risk?.level === 'number' ? cat.backfill.high_risk.level : Math.max(1, levelRows.value.length - 1)
    bfOrdSafeLevel.value = typeof cat.backfill.safe?.level === 'number' ? cat.backfill.safe.level : 0
  } else {
    backfillEnabled.value = false
    resetBackfillDefaults(cat.kind)
  }
}

function resetBackfillTriggerDefaults() {
  bfBinaryMinProb.value = 0.8
  const opts = validOptionValues.value
  bfCatTriggerValues.value = opts.length > 1 ? [opts[opts.length - 1].text] : opts.length === 1 ? [opts[0].text] : []
  const maxLvl = Math.max(0, levelRows.value.length - 1)
  bfOrdMinLevel.value = Math.min(1, maxLvl)
}

function resetBackfillTargetDefaults() {
  bfBinaryHighProb.value = 1
  bfBinarySafeProb.value = 0
  const opts = validOptionValues.value
  const highText = opts.length > 1 ? opts[opts.length - 1].text : opts[0]?.text ?? ''
  const safeText = opts[0]?.text ?? ''
  const highRow = optionRows.value.find((r) => r.valueText.trim() === highText)
  const safeRow = optionRows.value.find((r) => r.valueText.trim() === safeText)
  bfCatHighValue.value = highText
  bfCatHighType.value = inferOptionRowType(highRow, highText)
  bfCatSafeValue.value = safeText
  bfCatSafeType.value = inferOptionRowType(safeRow, safeText)
  const maxLvl = Math.max(0, levelRows.value.length - 1)
  bfOrdHighLevel.value = Math.max(1, maxLvl)
  bfOrdSafeLevel.value = 0
}

function resetBackfillDefaults(kind: Category['kind']) {
  bfTargetID.value = ''
  bfTargetKind.value = ''
  resetBackfillTriggerDefaults()
  resetBackfillTargetDefaults()
  void kind
}

function startCreate() {
  const cat = blank()
  editing.value = cat
  isNew.value = true
  showCustomCode.value = false
  hydrateEditor(cat)
  refreshObserved()
}

function startEdit(cat: Category) {
  const cloned = JSON.parse(JSON.stringify(cat)) as Category
  if (typeof cloned.inject !== 'boolean') cloned.inject = cloned.backfill !== null
  if (typeof cloned.always_inject !== 'boolean') cloned.always_inject = false
  editing.value = cloned
  isNew.value = false
  showCustomCode.value = false
  hydrateEditor(cloned)
  refreshObserved()
}

const categoryDialog = computed({
  get: () => editing.value !== null,
  set: (v: boolean) => { if (!v) editing.value = null },
})
const profileDialog = computed({
  get: () => editingProfile.value !== null,
  set: (v: boolean) => { if (!v) editingProfile.value = null },
})

function closeEditor() {
  editing.value = null
}

function addOptionRow() {
  optionRows.value.push({ valueText: '', valueType: 'auto', description: '' })
}

function removeOptionRow(idx: number) {
  optionRows.value.splice(idx, 1)
}

function addLevelRow() {
  if (levelRows.value.length >= 10) return
  levelRows.value.push({ label: '', description: '' })
}

function removeLevelRow(idx: number) {
  levelRows.value.splice(idx, 1)
}

function moveLevelRow(idx: number, delta: -1 | 1) {
  const next = idx + delta
  if (next < 0 || next >= levelRows.value.length) return
  const [item] = levelRows.value.splice(idx, 1)
  levelRows.value.splice(next, 0, item)
}

// 同步清理：删除或修改源分类选项/等级后，仅清理源侧触发条件，不再篡改可能指向调用方目标题的回填值模板（P3-13）。
watch(validOptionValues, (opts) => {
  const allowed = new Set(opts.map((o) => o.text))
  bfCatTriggerValues.value = bfCatTriggerValues.value.filter((v) => allowed.has(v))
})

watch(
  () => levelRows.value.length,
  (n) => {
    const maxIdx = Math.max(0, n - 1)
    if (bfOrdMinLevel.value > maxIdx) bfOrdMinLevel.value = maxIdx
  },
)

function onInjectChange(enabled: boolean) {
  if (!editing.value) return
  if (!enabled) {
    editing.value.always_inject = false
    return
  }
  if (editing.value.kind === 'categorical' && optionRows.value.length === 0) {
    optionRows.value = [
      { valueText: 'safe', valueType: 'auto', description: '安全内容' },
      { valueText: 'risk', valueType: 'auto', description: '风险内容' },
    ]
  } else if (editing.value.kind === 'ordinal' && levelRows.value.length < 2) {
    levelRows.value = [
      { label: '无风险', description: '' },
      { label: '高风险', description: '' },
    ]
  }
}

function onKindChange() {
  if (!editing.value) return
  const oldKind = prevEditingKind.value
  const newKind = editing.value.kind
  prevEditingKind.value = newKind
  if (newKind === 'binary') {
    editing.value.question = {}
  } else if (newKind === 'categorical') {
    if (optionRows.value.length === 0) {
      optionRows.value = [
        { valueText: 'safe', valueType: 'auto', description: '安全内容' },
        { valueText: 'risk', valueType: 'auto', description: '风险内容' },
      ]
    }
  } else if (newKind === 'ordinal') {
    if (levelRows.value.length < 2) {
      levelRows.value = [
        { label: '无风险', description: '' },
        { label: '高风险', description: '' },
      ]
    }
  }
  if (backfillEnabled.value) {
    // 切换源分类类型仅重置源侧触发条件，保留用户已填目标值；若原本已绑定目标题且隐式继承旧源类型，显式锁定旧目标类型。
    resetBackfillTriggerDefaults()
    if (bfTargetID.value.trim()) {
      if (bfTargetKind.value === '' && oldKind !== newKind) {
        bfTargetKind.value = oldKind
      } else if (bfTargetKind.value === newKind) {
        bfTargetKind.value = ''
      }
    } else {
      resetBackfillTargetDefaults()
    }
  }
}

function onBackfillToggle(enabled: boolean) {
  if (enabled && editing.value) {
    resetBackfillDefaults(editing.value.kind)
  }
}

function buildPayload(cat: Category): Category {
  const out: Category = {
    code: cat.code.trim(),
    name: cat.name.trim(),
    criteria: cat.criteria.trim(),
    enabled: cat.enabled,
    inject: cat.inject,
    always_inject: Boolean(cat.inject && cat.always_inject),
    priority: cat.priority,
    degrade: cat.degrade,
    kind: cat.kind,
    question: {},
    overrides: cat.overrides,
    backfill: null,
  }

  // 当分类未开启参与注入（仅规则归类）时，原样保留已有的 question/backfill，避免静默清空或写入默认占位数据。
  if (!cat.inject) {
    out.question = cat.question ?? {}
    out.backfill = cat.backfill ?? null
    return out
  }

  if (cat.kind === 'categorical') {
    const opts = optionRows.value
      .map((r) => ({ valueText: r.valueText.trim(), valueType: r.valueType, description: r.description.trim() }))
      .filter((r) => r.valueText !== '')
      .map((r) => {
        const obj: { value: unknown; description?: string } = { value: textToOptionValue(r.valueText, r.valueType) }
        if (r.description) obj.description = r.description
        return obj
      })
    if (opts.length > 0) {
      out.question = { options: opts }
    }
  } else if (cat.kind === 'ordinal') {
    const lvls = levelRows.value
      .map((r) => ({ label: r.label.trim(), description: r.description.trim() }))
      .filter((r) => r.label !== '')
      .map((r) => {
        const obj: { label: string; description?: string } = { label: r.label }
        if (r.description) obj.description = r.description
        return obj
      })
    if (lvls.length > 0) {
      out.question = { levels: lvls }
    }
  }

  if (backfillEnabled.value) {
    const targetKind = effectiveBackfillTargetKind.value
    const target: Backfill['target'] = { id: bfTargetID.value.trim() }
    if (targetKind !== cat.kind) {
      target.kind = targetKind
    }
    const trigger: Backfill['trigger'] =
      cat.kind === 'binary'
        ? { min_probability: bfBinaryMinProb.value ?? 0.8 }
        : cat.kind === 'categorical'
          ? { values: bfCatTriggerValues.value.map(optionValueByText) }
          : { min_level: bfOrdMinLevel.value }
    const high_risk: Backfill['high_risk'] =
      targetKind === 'binary'
        ? { probability: bfBinaryHighProb.value ?? 1 }
        : targetKind === 'categorical'
          ? { selected: toTargetOptionValue(bfCatHighValue.value, bfCatHighType.value) }
          : { level: bfOrdHighLevel.value }
    const safe: Backfill['safe'] =
      targetKind === 'binary'
        ? { probability: bfBinarySafeProb.value ?? 0 }
        : targetKind === 'categorical'
          ? { selected: toTargetOptionValue(bfCatSafeValue.value, bfCatSafeType.value) }
          : { level: bfOrdSafeLevel.value }
    out.backfill = { target, trigger, high_risk, safe }
  }

  return out
}

async function save() {
  const cat = editing.value
  if (!cat || savingCategory.value) return
  saveError.value = ''
  saveProblems.value = []

  if (cat.inject && cat.kind === 'categorical') {
    if (optionRows.value.some((r) => !r.valueText.trim())) {
      saveError.value = '存在空的选项值，请填写完整或删除空行'
      ElMessage.error(saveError.value)
      return
    }
  }
  if (cat.inject && cat.kind === 'ordinal') {
    if (levelRows.value.some((r) => !r.label.trim())) {
      saveError.value = '存在空的等级名称，请填写完整或删除空行（避免等级索引偏移）'
      ElMessage.error(saveError.value)
      return
    }
    if (levelRows.value.length < 2 || levelRows.value.length > 10) {
      saveError.value = '等级数量须在 2–10 之间'
      ElMessage.error(saveError.value)
      return
    }
  }

  const payload = buildPayload(cat)

  if (!payload.code || !CODE_RE.test(payload.code)) {
    saveError.value = 'code 须以小写字母开头，只含小写字母、数字、下划线，长度 2–63'
    ElMessage.error(saveError.value)
    return
  }
  if (!payload.name) {
    saveError.value = '名称不能为空'
    ElMessage.error(saveError.value)
    return
  }
  if (payload.inject && !payload.criteria) {
    saveError.value = '参与上游审查的分类必须填写判定标准'
    ElMessage.error(saveError.value)
    return
  }
  if (payload.backfill) {
    const tid = payload.backfill.target.id
    if (!tid) {
      saveError.value = '开启映射回填后，请指定或选择调用方目标题 ID'
      ElMessage.error(saveError.value)
      return
    }
    if (tid.startsWith('__delens_') || tid.length > 256) {
      saveError.value = '调用方目标题 ID 不得以 __delens_ 开头且不超过 256 字符'
      ElMessage.error(saveError.value)
      return
    }
    const tKind = payload.backfill.target.kind || payload.kind
    if (tKind === 'categorical') {
      const hr = payload.backfill.high_risk.selected
      const sf = payload.backfill.safe.selected
      if ((typeof hr === 'string' && !hr) || hr === undefined || (typeof sf === 'string' && !sf) || sf === undefined) {
        saveError.value = '目标题为选项类型时，请填写高风险与安全回填选项值'
        ElMessage.error(saveError.value)
        return
      }
    } else if (tKind === 'ordinal') {
      const hr = payload.backfill.high_risk.level
      const sf = payload.backfill.safe.level
      if (!Number.isInteger(hr) || (hr as number) < 0 || (hr as number) > 9 || !Number.isInteger(sf) || (sf as number) < 0 || (sf as number) > 9) {
        saveError.value = '目标题为等级类型时，高风险与安全回填等级须为 0–9 的整数'
        ElMessage.error(saveError.value)
        return
      }
    }
  }

  savingCategory.value = true
  try {
    if (isNew.value) await configApi.createCategory(payload)
    else await configApi.updateCategory(payload)
    ElMessage.success(`已保存分类 ${payload.name}（${payload.code}）`)
    editing.value = null
    await load()
  } catch (err) {
    const e = err as Error & { problems?: string[] }
    saveError.value = errorMessage(err)
    saveProblems.value = e.problems ?? []
    ElMessage.error(saveError.value)
  } finally {
    savingCategory.value = false
  }
}

async function remove(cat: Category) {
  try {
    await ElMessageBox.confirm(`确认删除分类 ${cat.name}（${cat.code}）?`, '删除确认', {
      confirmButtonText: '删除',
      cancelButtonText: '取消',
      type: 'warning',
    })
    await configApi.deleteCategory(cat.code)
    ElMessage.success(`已删除分类 ${cat.code}`)
    await load()
  } catch (err) {
    if (err instanceof Error && err.message === 'cancel') return
    if (err === 'cancel') return
    ElMessage.error(errorMessage(err))
  }
}

function roleTag(cat: Category): { label: string; type: 'info' | 'warning' | 'primary' } {
  if (!cat.inject) return { label: '仅规则归类', type: 'info' }
  if (!cat.backfill) return { label: '仅审计观测', type: 'warning' }
  const targetKind = cat.backfill.target?.kind
  const crossHint = targetKind && targetKind !== cat.kind ? `（${cat.kind}→${targetKind}）` : ''
  return { label: `映射回填 → ${cat.backfill.target?.id ?? ''}${crossHint}`, type: 'primary' }
}

function formatShortTime(iso?: string): string {
  if (!iso) return ''
  try {
    return new Date(iso).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
  } catch {
    return ''
  }
}

// --- 问题档案 ---

function blankProfile(): Profile {
  return { protocol: 'systemone', question_id: '', kind: 'binary', safe: { probability: 0 }, synthesize: false }
}

// 协议原生源类型与标准类型的对应关系（与后端 risk/profile.go 的 sourceTypes 一致）。
const PROFILE_SOURCE_TYPES: Record<Profile['protocol'], { value: string; kind: Profile['kind'] }[]> = {
  systemone: [
    { value: 'noul', kind: 'binary' },
    { value: 'choice', kind: 'categorical' },
    { value: 'score', kind: 'ordinal' },
  ],
  decisions: [
    { value: 'predicate', kind: 'binary' },
    { value: 'choice', kind: 'categorical' },
    { value: 'score', kind: 'ordinal' },
  ],
}

const editingProfile = ref<Profile | null>(null)
const isNewProfile = ref(false)
// categorical 安全值的本地编辑模型：保留值类型，兼容 Decisions 布尔选项。
const profileSelectedText = ref('')
const profileSelectedType = ref<'string' | 'boolean'>('string')

function loadProfileSelected(p: Profile | null) {
  const sel = p?.kind === 'categorical' ? p.safe?.selected : undefined
  profileSelectedType.value = typeof sel === 'boolean' ? 'boolean' : 'string'
  profileSelectedText.value = typeof sel === 'boolean' ? (sel ? 'true' : 'false') : String(sel ?? '')
}

function startCreateProfile(prefill?: ObservedQuestion) {
  const p = blankProfile()
  if (prefill) {
    p.protocol = prefill.protocol
    p.question_id = prefill.question_id
    p.source_type = prefill.source_type
    p.kind = prefill.kind
  }
  editingProfile.value = p
  if (prefill) onProfileKindChange()
  loadProfileSelected(editingProfile.value)
  isNewProfile.value = true
  profileObservedPick.value = ''
  refreshObserved()
}

function startEditProfile(p: Profile) {
  editingProfile.value = { synthesize: false, ...(JSON.parse(JSON.stringify(p)) as Profile) }
  loadProfileSelected(editingProfile.value)
  isNewProfile.value = false
  profileObservedPick.value = ''
  refreshObserved()
}

const profileSourceTypeOptions = computed(() =>
  editingProfile.value ? PROFILE_SOURCE_TYPES[editingProfile.value.protocol] : [],
)

function onProfileProtocolChange() {
  const p = editingProfile.value
  if (!p || !p.source_type) return
  if (!PROFILE_SOURCE_TYPES[p.protocol].some((st) => st.value === p.source_type)) p.source_type = ''
}

function onProfileSourceTypeChange(v: string) {
  const p = editingProfile.value
  if (!p) return
  const st = PROFILE_SOURCE_TYPES[p.protocol].find((x) => x.value === v)
  if (st && st.kind !== p.kind) {
    p.kind = st.kind
    onProfileKindChange()
  }
}

// 已观测到的同协议、同题号、同类型调用方题（用于等级范围与选项数提示）。
const profileObservedMeta = computed(() => {
  const p = editingProfile.value
  if (!p) return null
  const qid = p.question_id?.trim()
  return observed.value.find((o) => o.protocol === p.protocol && o.question_id === qid && o.kind === p.kind) ?? null
})

const profileLevelMax = computed(() => {
  const n = profileObservedMeta.value?.level_count ?? 0
  return n > 0 ? n - 1 : 9
})

function formatProfileSafe(p: Profile): string {
  const safe = p.safe ?? {}
  if (p.kind === 'binary') return `概率 ${safe.probability ?? '—'}`
  if (p.kind === 'categorical') {
    return typeof safe.selected === 'boolean' ? `选中 ${safe.selected}（布尔）` : `选中 ${String(safe.selected ?? '—')}`
  }
  return `等级 ${safe.level ?? '—'}`
}

// --- 完全替换覆盖情况（静态推断，ADR-0011 / 规格 §7.6） ---

type CoverageSource = 'takeover' | 'synthesize' | 'upstream'

const COVERAGE_LABEL: Record<CoverageSource, string> = {
  takeover: '分类接管',
  synthesize: '档案合成',
  upstream: '照常上送',
}

function findProfileFor(o: ObservedQuestion): Profile | undefined {
  return profiles.value.find(
    (p) =>
      p.protocol === o.protocol &&
      p.question_id === o.question_id &&
      p.kind === o.kind &&
      (!p.source_type || p.source_type === o.source_type),
  )
}

const coverageRows = computed(() =>
  observed.value.map((o) => {
    const takers = activeInjectedCategories.value.filter(
      (c) => c.backfill?.target?.id?.trim() === o.question_id && (c.backfill.target.kind || c.kind) === o.kind,
    )
    const profile = findProfileFor(o)
    let source: CoverageSource = 'upstream'
    let detail = profile ? '档案未开启“允许合成”' : '无问题档案'
    if (takers.length > 0) {
      source = 'takeover'
      detail = takers.map((c) => c.name).join('、')
    } else if (profile?.synthesize) {
      source = 'synthesize'
      detail = formatProfileSafe(profile)
    }
    return { key: observedKey(o), observed: o, source, detail, profile }
  }),
)

const coverageCounts = computed(() => {
  const counts: Record<CoverageSource, number> = { takeover: 0, synthesize: 0, upstream: 0 }
  for (const r of coverageRows.value) counts[r.source]++
  return counts
})

function observedKey(item: ObservedQuestion): string {
  return `${item.protocol}/${item.kind}/${item.question_id}`
}

function onProfileObservedSelect(key: string) {
  const hit = observed.value.find((it) => observedKey(it) === key)
  if (!hit || !editingProfile.value) return
  editingProfile.value.protocol = hit.protocol
  editingProfile.value.question_id = hit.question_id
  editingProfile.value.source_type = hit.source_type
  editingProfile.value.kind = hit.kind
  onProfileKindChange()
  loadProfileSelected(editingProfile.value)
}

// 安全值编辑：直接绑定 editingProfile.safe 的对应字段（形状与后端 risk.Value 一致：
// binary=probability、categorical=selected、ordinal=level），切换类型时重置为对应单字段。
function onProfileKindChange() {
  if (!editingProfile.value) return
  if (editingProfile.value.kind === 'binary') {
    editingProfile.value.safe = { probability: 0 }
  } else if (editingProfile.value.kind === 'categorical') {
    editingProfile.value.safe = { selected: '' }
    profileSelectedText.value = ''
    profileSelectedType.value = 'string'
  } else if (editingProfile.value.kind === 'ordinal') {
    editingProfile.value.safe = { level: 0 }
  }
}

async function saveProfile() {
  const p = editingProfile.value
  if (!p || savingProfile.value) return

  const qid = p.question_id?.trim() ?? ''
  if (!qid) {
    ElMessage.error('题号/name 不能为空')
    return
  }
  p.question_id = qid
  p.synthesize = Boolean(p.synthesize)
  if (!p.source_type) delete p.source_type
  if (p.kind === 'categorical') {
    if (profileSelectedType.value === 'boolean') {
      p.safe = { selected: profileSelectedText.value === 'true' }
    } else {
      const text = profileSelectedText.value.trim()
      if (!text) {
        ElMessage.error('安全值的选中值不能为空')
        return
      }
      p.safe = { selected: text }
    }
  }

  savingProfile.value = true
  try {
    await configApi.putProfile(p)
    ElMessage.success(`已保存问题档案 ${p.question_id}`)
    editingProfile.value = null
    await load()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    savingProfile.value = false
  }
}

async function removeProfile(p: Profile) {
  try {
    await ElMessageBox.confirm(`确认删除问题档案 ${p.question_id}?`, '删除确认', {
      confirmButtonText: '删除',
      cancelButtonText: '取消',
      type: 'warning',
    })
    await configApi.deleteProfile(p)
    ElMessage.success(`已删除问题档案 ${p.question_id}`)
    await load()
  } catch (err) {
    if (err instanceof Error && err.message === 'cancel') return
    if (err === 'cancel') return
    ElMessage.error(errorMessage(err))
  }
}
</script>

<template>
  <!-- 自定义分类 -->
  <div v-if="props.part === 'categories'" data-testid="categories-section">
    <!-- 全局注入策略面板 -->
    <section class="card strategy-card" data-testid="injection-strategy-card">
      <div class="section-head">
        <div>
          <h3 style="margin: 0">全局映射模式</h3>
          <div class="form-help">控制开启“参与上游审查”且配置了回填映射的分类如何改写发往决策上游的请求与返回响应。</div>
        </div>
        <el-radio-group
          :model-value="injectionMode"
          :disabled="modeSaving"
          data-testid="injection-mode-group"
          @change="onInjectionModeChange"
        >
          <el-radio-button value="append">追加映射模式</el-radio-button>
          <el-radio-button value="replace">替换映射模式</el-radio-button>
          <el-radio-button value="full_replace">完全替换映射模式</el-radio-button>
        </el-radio-group>
      </div>

      <el-alert
        type="info"
        show-icon
        :closable="false"
        style="margin-top: 12px"
        :title="MODE_DESC[injectionMode]"
      />

      <div class="active-summary" data-testid="active-injected-summary">
        <span class="summary-label">当前参与上游审查（{{ activeInjectedCategories.length }}）：</span>
        <template v-if="activeInjectedCategories.length > 0">
          <el-tag
            v-for="cat in activeInjectedCategories"
            :key="cat.code"
            closable
            size="small"
            style="margin-right: 6px; margin-bottom: 4px"
            @close="toggleInject(cat, false)"
          >
            {{ cat.name }}<span v-if="cat.always_inject">（始终）</span><span v-if="cat.backfill?.target?.id"> → {{ cat.backfill.target.id }}</span>
          </el-tag>
        </template>
        <span v-else class="form-help">暂无参与上游审查的分类（未开启“参与注入”的分类仅作规则归类，不会发往上游）。</span>
      </div>

      <div v-if="injectionMode !== 'append' && replaceTargetGroups.length > 0" class="replace-groups" data-testid="replace-target-groups">
        <span class="summary-label">替换接管关系：</span>
        <span v-for="g in replaceTargetGroups" :key="g.key" class="replace-group-pill">
          <code>{{ g.targetId }}</code><template v-if="g.showKind">（{{ g.targetKind }}）</template> ← {{ g.cats.map((c) => c.name).join('、') }}
        </span>
      </div>
    </section>

    <section class="card">
      <div class="section-head">
        <h2>自定义分类</h2>
        <el-button type="primary" data-testid="create-category" @click="startCreate">+ 新建分类</el-button>
      </div>

      <el-alert v-if="loadError" :title="loadError" type="error" show-icon :closable="false" role="alert" style="margin: 0.5rem 0" />

      <el-table :data="categories" row-key="code" :row-class-name="({ row }: { row: Category }) => `category-row-${row.code}`">
        <template #empty>尚无分类。</template>
        <el-table-column label="名称 / 标识" min-width="180">
          <template #default="{ row }">
            <div class="cat-name-cell">
              <strong>{{ row.name }}</strong>
              <code class="cat-code-sub">{{ row.code }}</code>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="角色" min-width="160">
          <template #default="{ row }">
            <el-tag :type="roleTag(row).type" size="small">{{ roleTag(row).label }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="类型" width="130">
          <template #default="{ row }">{{ KIND_LABEL[row.kind as Category['kind']] }}</template>
        </el-table-column>
        <el-table-column label="参与注入" width="100">
          <template #default="{ row }">
            <el-switch
              :model-value="row.inject"
              :disabled="!row.enabled"
              :data-testid="`toggle-inject-${row.code}`"
              @change="(v: string | number | boolean) => toggleInject(row, Boolean(v))"
            />
          </template>
        </el-table-column>
        <el-table-column label="始终注入" width="100">
          <template #default="{ row }">
            <el-switch
              :model-value="Boolean(row.always_inject)"
              :disabled="!row.enabled || !row.inject"
              :data-testid="`toggle-always-inject-${row.code}`"
              @change="(v: string | number | boolean) => toggleAlwaysInject(row, Boolean(v))"
            />
          </template>
        </el-table-column>
        <el-table-column prop="priority" label="优先级" width="85" />
        <el-table-column label="降级" width="105">
          <template #default="{ row }">{{ row.degrade === 'close' ? 'Fail-Close' : 'Fail-Open' }}</template>
        </el-table-column>
        <el-table-column label="状态" width="85">
          <template #default="{ row }">
            <el-tag :type="row.enabled ? 'success' : 'info'">{{ row.enabled ? '启用' : '停用' }}</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="130" fixed="right">
          <template #default="{ row }">
            <el-button size="small" link type="primary" :data-testid="`edit-category-${row.code}`" @click="startEdit(row)">编辑</el-button>
            <el-button size="small" link type="danger" @click="remove(row)">删除</el-button>
          </template>
        </el-table-column>
      </el-table>

      <!-- 分类编辑对话框 -->
      <el-dialog v-model="categoryDialog" :title="isNew ? '新建分类' : `编辑分类 ${editing?.name ?? ''}`" width="680px" destroy-on-close>
        <el-form v-if="editing" label-position="top" @submit.prevent="save">
          <el-form-item label="分类名称" required>
            <el-input v-model="editing.name" placeholder="如：欺诈风险、竞品引流" data-testid="category-name" />
            <div class="form-help">
              仅用于管理端展示，不会发往决策上游。标识 code：<code>{{ editing.code }}</code>
              <el-button
                v-if="isNew"
                link
                type="primary"
                size="small"
                data-testid="toggle-custom-code"
                @click="showCustomCode = !showCustomCode"
              >
                {{ showCustomCode ? '收起自定义' : '自定义标识' }}
              </el-button>
            </div>
          </el-form-item>

          <el-form-item v-if="isNew && showCustomCode" label="自定义 code（高级，须匹配 ^[a-z][a-z0-9_]{1,62}$）">
            <el-input v-model="editing.code" placeholder="英文标识，如 fraud_risk" data-testid="category-code" />
            <div class="form-help">作为规则引用、审计标识与注入题号后缀（__delens_code），创建后不可修改。</div>
          </el-form-item>

          <div class="switch-row">
            <el-checkbox v-model="editing.enabled">启用此分类</el-checkbox>
            <el-checkbox
              v-model="editing.inject"
              data-testid="category-inject"
              @change="(v: string | number | boolean) => onInjectChange(Boolean(v))"
            >
              参与上游审查（发往决策上游）
            </el-checkbox>
            <el-checkbox
              v-if="editing.inject"
              v-model="editing.always_inject"
              data-testid="category-always-inject"
            >
              无规则命中也始终注入
            </el-checkbox>
          </div>
          <div v-if="editing.inject && editing.always_inject" class="form-help" style="margin-bottom: 12px">
            开启后，即使请求未命中任何关键词/正则规则且未命中盲测采样，只要本分类适用于该请求（纯审计观测，或原请求包含其回填目标题），也会阻止本地短路并通过转发路径注入上游审查。
          </div>

          <el-alert
            v-if="!editing.inject"
            type="info"
            show-icon
            :closable="false"
            style="margin-bottom: 14px"
            title="当前为“仅规则归类”模式：仅用于规则分组、审计归类与降级聚合，不会被发往决策上游。"
          />

          <template v-if="editing.inject">
            <el-form-item label="问题类型" required>
              <el-radio-group v-model="editing.kind" data-testid="category-kind" @change="onKindChange">
                <el-radio-button value="binary">二元（是/否）</el-radio-button>
                <el-radio-button value="categorical">选项（多选一）</el-radio-button>
                <el-radio-button value="ordinal">等级（有序评级）</el-radio-button>
              </el-radio-group>
              <div class="form-help">{{ KIND_DESC[editing.kind].summary }}</div>
            </el-form-item>

            <!-- categorical 动态选项编辑器 -->
            <el-form-item v-if="editing.kind === 'categorical'" label="选项定义（至少 1 项，支持字符串或布尔 true/false）" required>
              <div class="dynamic-list" data-testid="category-options-editor">
                <div v-for="(row, idx) in optionRows" :key="idx" class="dynamic-row" :data-testid="`option-row-${idx}`">
                  <el-input
                    v-model="row.valueText"
                    placeholder="选项值（如 scam / true）"
                    :data-testid="`option-value-${idx}`"
                    style="width: 180px"
                  />
                  <el-input
                    v-model="row.description"
                    placeholder="选项说明（发往上游供判别参考，如：涉及诈骗或诱导交易）"
                    :data-testid="`option-desc-${idx}`"
                    style="flex: 1"
                  />
                  <el-button
                    size="small"
                    type="danger"
                    link
                    :disabled="optionRows.length <= 1"
                    :data-testid="`option-remove-${idx}`"
                    @click="removeOptionRow(idx)"
                  >
                    删除
                  </el-button>
                </div>
                <el-button size="small" data-testid="option-add" @click="addOptionRow">+ 添加选项</el-button>
              </div>
            </el-form-item>

            <!-- ordinal 动态等级编辑器 -->
            <el-form-item v-else-if="editing.kind === 'ordinal'" label="等级定义（2–10 级，顺序从低到高）" required>
              <div class="dynamic-list" data-testid="category-levels-editor">
                <div v-for="(row, idx) in levelRows" :key="idx" class="dynamic-row" :data-testid="`level-row-${idx}`">
                  <span class="level-index">{{ idx }}</span>
                  <el-input
                    v-model="row.label"
                    placeholder="等级名称（如：无风险 / 严重）"
                    :data-testid="`level-label-${idx}`"
                    style="width: 170px"
                  />
                  <el-input
                    v-model="row.description"
                    placeholder="等级说明（可选，发往上游供判别参考）"
                    :data-testid="`level-desc-${idx}`"
                    style="flex: 1"
                  />
                  <el-button size="small" link :disabled="idx === 0" @click="moveLevelRow(idx, -1)">上移</el-button>
                  <el-button size="small" link :disabled="idx === levelRows.length - 1" @click="moveLevelRow(idx, 1)">下移</el-button>
                  <el-button
                    size="small"
                    type="danger"
                    link
                    :disabled="levelRows.length <= 2"
                    :data-testid="`level-remove-${idx}`"
                    @click="removeLevelRow(idx)"
                  >
                    删除
                  </el-button>
                </div>
                <el-button size="small" :disabled="levelRows.length >= 10" data-testid="level-add" @click="addLevelRow">+ 添加等级</el-button>
              </div>
            </el-form-item>

            <el-form-item label="判定标准（发往决策上游的判别指令）" required>
              <el-input
                v-model="editing.criteria"
                type="textarea"
                :rows="3"
                :placeholder="KIND_DESC[editing.kind].criteriaPlaceholder"
                data-testid="category-criteria"
              />
              <div class="form-help">上游决策模型依据此自然语言指令进行语义风险判定。</div>
            </el-form-item>

            <!-- 回填映射区（可选） -->
            <div class="backfill-box">
              <el-checkbox
                v-model="backfillEnabled"
                data-testid="category-backfill-toggle"
                @change="(v: string | number | boolean) => onBackfillToggle(Boolean(v))"
              >
                映射回填到调用方问题（不开启则仅记录审计，不改写调用方响应）
              </el-checkbox>

              <div v-if="backfillEnabled" class="backfill-fields">
                <el-form-item label="调用方目标题 ID（支持同类与跨类型多对一：多个分类可指向同一目标题）" required>
                  <div class="target-row">
                    <el-select
                      v-model="bfTargetSelectValue"
                      filterable
                      allow-create
                      default-first-option
                      clearable
                      placeholder="从已观测的调用方目标题选择，或直接输入题号/name"
                      style="flex: 1"
                      data-testid="backfill-target-id"
                    >
                      <el-option
                        v-for="t in targetCandidates"
                        :key="t.optionKey"
                        :label="t.id"
                        :value="t.selectValue"
                      >
                        <div class="obs-opt">
                          <span><code>{{ t.id }}</code></span>
                          <span class="obs-meta">
                            <el-tag v-if="t.protocol" size="small" type="info">{{ t.protocol }}</el-tag>
                            <el-tag v-if="t.kind" size="small" :type="t.sameKind ? 'success' : 'warning'">
                              {{ KIND_LABEL[t.kind] }}<template v-if="!t.sameKind">（跨类型）</template>
                            </el-tag>
                            <span v-if="t.countHint">{{ t.countHint }}</span>
                            <span v-if="t.lastSeenAt">{{ formatShortTime(t.lastSeenAt) }}</span>
                          </span>
                        </div>
                      </el-option>
                    </el-select>
                    <el-button size="small" :loading="observedLoading" data-testid="refresh-observed" @click="refreshObserved">刷新观测</el-button>
                  </div>
                  <div class="form-help">仅当调用方原请求包含该题且标准题型匹配时才会注入此分类；选中已观测目标题会自动带出目标题型。</div>
                </el-form-item>

                <el-form-item label="调用方目标题类型（留默认则与当前分类一致；异类目标支持跨类型回填）">
                  <div class="target-row">
                    <el-select v-model="bfTargetKind" style="width: 240px" data-testid="backfill-target-kind">
                      <el-option value="" :label="`跟随分类类型（${KIND_LABEL[editing.kind]}）`" />
                      <el-option value="binary" label="二元（binary）" />
                      <el-option value="categorical" label="选项（categorical）" />
                      <el-option value="ordinal" label="等级（ordinal）" />
                    </el-select>
                    <el-tag v-if="isCrossTypeBackfill" size="small" type="warning" data-testid="cross-type-badge">
                      跨类型：{{ editing.kind }} → {{ effectiveBackfillTargetKind }}
                    </el-tag>
                  </div>
                </el-form-item>

                <!-- 1. 触发条件（始终跟随源分类类型 editing.kind） -->
                <div class="bf-section">
                  <el-form-item v-if="editing.kind === 'binary'" label="触发条件：源分类概率 ≥">
                    <el-input-number v-model="bfBinaryMinProb" :min="0" :max="1" :step="0.05" />
                  </el-form-item>
                  <el-form-item v-else-if="editing.kind === 'categorical'" label="触发条件：源分类命中任一选项">
                    <el-select v-model="bfCatTriggerValues" multiple placeholder="选择触发选项" style="width: 100%">
                      <el-option v-for="o in validOptionValues" :key="o.text" :label="o.desc ? `${o.text}（${o.desc}）` : o.text" :value="o.text" />
                    </el-select>
                  </el-form-item>
                  <el-form-item v-else-if="editing.kind === 'ordinal'" label="触发条件：源分类等级 ≥">
                    <el-select v-model="bfOrdMinLevel" style="width: 100%">
                      <el-option v-for="l in validLevels" :key="l.index" :label="`${l.index} - ${l.label}`" :value="l.index" />
                    </el-select>
                  </el-form-item>
                </div>

                <!-- 2. 回填值模板（跟随目标题类型 effectiveBackfillTargetKind） -->
                <div v-if="effectiveBackfillTargetKind === 'binary'" class="bf-grid bf-grid--2" data-testid="backfill-target-binary">
                  <el-form-item label="触发时回填（目标高风险概率）">
                    <el-input-number v-model="bfBinaryHighProb" :min="0" :max="1" :step="0.05" />
                  </el-form-item>
                  <el-form-item label="未触发安全值（替换模式用）">
                    <el-input-number v-model="bfBinarySafeProb" :min="0" :max="1" :step="0.05" />
                  </el-form-item>
                </div>

                <div v-else-if="effectiveBackfillTargetKind === 'categorical'" class="bf-grid bf-grid--2" data-testid="backfill-target-categorical">
                  <el-form-item label="触发时回填（目标高风险选项值）">
                    <div class="target-row">
                      <el-select
                        :model-value="bfCatHighType"
                        style="width: 82px"
                        data-testid="backfill-cat-high-type"
                        @update:model-value="(v: 'string' | 'boolean') => onCatTargetTypeChange('high', v)"
                      >
                        <el-option label="文本" value="string" />
                        <el-option label="布尔" value="boolean" />
                      </el-select>
                      <el-select
                        v-if="bfCatHighType === 'boolean'"
                        v-model="bfCatHighValue"
                        style="flex: 1"
                        data-testid="backfill-cat-high"
                      >
                        <el-option label="true" value="true" />
                        <el-option label="false" value="false" />
                      </el-select>
                      <el-select
                        v-else-if="editing.kind === 'categorical' && validOptionValues.length > 0"
                        v-model="bfCatHighValue"
                        filterable
                        allow-create
                        default-first-option
                        placeholder="选择或输入调用方目标选项值"
                        style="flex: 1"
                        data-testid="backfill-cat-high"
                        @change="(v: string) => onCatTargetOptionPick('high', v)"
                      >
                        <el-option v-for="o in validOptionValues" :key="o.text" :label="o.text" :value="o.text" />
                      </el-select>
                      <el-input
                        v-else
                        v-model="bfCatHighValue"
                        placeholder="输入调用方目标题的选项值，如 block"
                        style="flex: 1"
                        data-testid="backfill-cat-high"
                      />
                    </div>
                  </el-form-item>
                  <el-form-item label="未触发安全值（目标安全选项值，替换模式用）">
                    <div class="target-row">
                      <el-select
                        :model-value="bfCatSafeType"
                        style="width: 82px"
                        data-testid="backfill-cat-safe-type"
                        @update:model-value="(v: 'string' | 'boolean') => onCatTargetTypeChange('safe', v)"
                      >
                        <el-option label="文本" value="string" />
                        <el-option label="布尔" value="boolean" />
                      </el-select>
                      <el-select
                        v-if="bfCatSafeType === 'boolean'"
                        v-model="bfCatSafeValue"
                        style="flex: 1"
                        data-testid="backfill-cat-safe"
                      >
                        <el-option label="true" value="true" />
                        <el-option label="false" value="false" />
                      </el-select>
                      <el-select
                        v-else-if="editing.kind === 'categorical' && validOptionValues.length > 0"
                        v-model="bfCatSafeValue"
                        filterable
                        allow-create
                        default-first-option
                        placeholder="选择或输入调用方目标选项值"
                        style="flex: 1"
                        data-testid="backfill-cat-safe"
                        @change="(v: string) => onCatTargetOptionPick('safe', v)"
                      >
                        <el-option v-for="o in validOptionValues" :key="o.text" :label="o.text" :value="o.text" />
                      </el-select>
                      <el-input
                        v-else
                        v-model="bfCatSafeValue"
                        placeholder="输入调用方目标题的选项值，如 allow"
                        style="flex: 1"
                        data-testid="backfill-cat-safe"
                      />
                    </div>
                  </el-form-item>
                </div>

                <div v-else-if="effectiveBackfillTargetKind === 'ordinal'" class="bf-grid bf-grid--2" data-testid="backfill-target-ordinal">
                  <el-form-item label="触发时回填（目标高风险等级索引 0–9）">
                    <el-input-number v-model="bfOrdHighLevel" :min="0" :max="9" :step="1" :precision="0" style="width: 100%" data-testid="backfill-ord-high" />
                  </el-form-item>
                  <el-form-item label="未触发安全值（目标安全等级索引 0–9）">
                    <el-input-number v-model="bfOrdSafeLevel" :min="0" :max="9" :step="1" :precision="0" style="width: 100%" data-testid="backfill-ord-safe" />
                  </el-form-item>
                </div>
                <div v-if="effectiveBackfillTargetKind === 'ordinal' && observedTargetMeta && observedTargetMeta.level_count > 0" class="form-help">
                  已观测到目标题 <code>{{ observedTargetMeta.question_id }}</code> 共 {{ observedTargetMeta.level_count }} 个等级（合法索引范围 0–{{ observedTargetMeta.level_count - 1 }}）。
                </div>
                <div v-if="effectiveBackfillTargetKind === 'categorical' && observedTargetMeta && observedTargetMeta.option_count > 0" class="form-help">
                  已观测到目标题 <code>{{ observedTargetMeta.question_id }}</code> 共 {{ observedTargetMeta.option_count }} 个选项；请确保填写值与调用方原题选项精确一致。
                </div>
                <div class="form-help">
                  说明：在全局“替换映射模式”下，当接管该目标题的所有分类均未触发时，网关将使用此处安全值合成返回答案；若目标值拼写错误或等级越界，替换模式会自动安全退回保留调用方原题。
                </div>
              </div>
            </div>
          </template>

          <div class="meta-grid">
            <el-form-item label="降级策略">
              <el-select v-model="editing.degrade" style="width: 100%">
                <el-option label="Fail-Open（异常视为未触发）" value="open" />
                <el-option label="Fail-Close（异常视为触发）" value="close" />
              </el-select>
            </el-form-item>
            <el-form-item label="优先级（越大越优先）">
              <el-input-number v-model="editing.priority" style="width: 100%" />
            </el-form-item>
          </div>

          <el-alert v-if="saveError" :title="saveError" type="error" show-icon :closable="false" role="alert" style="margin-top: 8px" />
          <ul v-if="saveProblems.length > 0" class="problems">
            <li v-for="(p, i) in saveProblems" :key="i">{{ p }}</li>
          </ul>
        </el-form>

        <template #footer>
          <el-button @click="closeEditor">取消</el-button>
          <el-button type="primary" :loading="savingCategory" data-testid="category-save" @click="save">保存</el-button>
        </template>
      </el-dialog>
    </section>
  </div>

  <!-- 问题档案 -->
  <div v-else>
  <section class="card" data-testid="profiles-section">
    <div class="section-head">
      <h2>问题档案</h2>
      <el-button type="primary" data-testid="create-profile" @click="startCreateProfile()">+ 新建档案</el-button>
    </div>
    <div class="form-help" style="margin-bottom: 8px">
      问题档案为调用方问题声明安全值，用于：短路（未命中规则时不调用上游）、上游整体失败时的 Fail-Open 安全响应，以及开启“允许合成”后完全替换映射模式下的档案合成。
    </div>

    <el-table :data="profiles" :row-key="(p: Profile) => `${p.protocol}/${p.question_id}/${p.kind}`" :row-class-name="({ row }: { row: Profile }) => `profile-row-${row.question_id}`">
      <template #empty>尚无问题档案。</template>
      <el-table-column prop="protocol" label="协议" width="120" />
      <el-table-column label="题号" min-width="130"><template #default="{ row }"><code>{{ row.question_id }}</code></template></el-table-column>
      <el-table-column label="源类型" min-width="100"><template #default="{ row }">{{ row.source_type || '—' }}</template></el-table-column>
      <el-table-column label="标准类型" min-width="110"><template #default="{ row }"><code>{{ row.kind }}</code></template></el-table-column>
      <el-table-column label="安全值" min-width="140"><template #default="{ row }"><span data-testid="profile-safe-cell">{{ formatProfileSafe(row) }}</span></template></el-table-column>
      <el-table-column label="允许合成" width="100">
        <template #default="{ row }">
          <el-tag v-if="row.synthesize" size="small" type="warning">允许</el-tag>
          <span v-else class="form-help">否</span>
        </template>
      </el-table-column>
      <el-table-column label="操作" width="140" fixed="right">
        <template #default="{ row }">
          <el-button size="small" link type="primary" @click="startEditProfile(row)">编辑</el-button>
          <el-button size="small" link type="danger" @click="removeProfile(row)">删除</el-button>
        </template>
      </el-table-column>
    </el-table>

    <!-- 问题档案编辑对话框 -->
    <el-dialog v-model="profileDialog" :title="isNewProfile ? '新建问题档案' : `编辑问题档案 ${editingProfile?.question_id ?? ''}`" width="580px" destroy-on-close>
      <el-form v-if="editingProfile" label-position="top" @submit.prevent="saveProfile">
        <el-form-item label="从已观测的调用方目标题快速选择（自动填充协议、题号与类型）">
          <div class="target-row">
            <el-select
              v-model="profileObservedPick"
              filterable
              clearable
              placeholder="搜索并选择已观测的调用方目标题"
              style="flex: 1"
              data-testid="profile-observed-select"
              @change="(v: string) => onProfileObservedSelect(v)"
            >
              <el-option
                v-for="item in observed"
                :key="observedKey(item)"
                :label="`${item.question_id}（${item.protocol} · ${KIND_LABEL[item.kind]}）`"
                :value="observedKey(item)"
              >
                <div class="obs-opt">
                  <span><code>{{ item.question_id }}</code></span>
                  <span class="obs-meta">
                    <el-tag size="small" type="info">{{ item.protocol }}</el-tag>
                    <el-tag size="small" type="success">{{ KIND_LABEL[item.kind] }}</el-tag>
                    <span v-if="item.last_seen_at">{{ formatShortTime(item.last_seen_at) }}</span>
                  </span>
                </div>
              </el-option>
            </el-select>
            <el-button size="small" :loading="observedLoading" @click="refreshObserved">刷新观测</el-button>
          </div>
        </el-form-item>
        <el-form-item label="协议">
          <el-radio-group v-model="editingProfile.protocol" @change="onProfileProtocolChange">
            <el-radio-button value="systemone">systemone</el-radio-button>
            <el-radio-button value="decisions">decisions</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item label="题号/name" required>
          <el-input v-model="editingProfile.question_id" placeholder="如：1001" data-testid="profile-question-id" />
        </el-form-item>
        <el-form-item label="标准类型">
          <el-radio-group v-model="editingProfile.kind" @change="onProfileKindChange">
            <el-radio-button value="binary">binary</el-radio-button>
            <el-radio-button value="categorical">categorical</el-radio-button>
            <el-radio-button value="ordinal">ordinal</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item label="源类型（可空，留空表示不约束源类型）">
          <el-select
            v-model="editingProfile.source_type"
            clearable
            placeholder="不约束"
            style="width: 100%"
            data-testid="profile-source-type"
            @change="(v: string) => onProfileSourceTypeChange(v)"
          >
            <el-option v-for="st in profileSourceTypeOptions" :key="st.value" :label="`${st.value}（${st.kind}）`" :value="st.value" />
          </el-select>
        </el-form-item>
        <el-form-item v-if="editingProfile.kind === 'binary'" label="安全值：概率（0-1）">
          <el-input-number v-model="editingProfile.safe.probability" :min="0" :max="1" :step="0.01" />
        </el-form-item>
        <el-form-item v-else-if="editingProfile.kind === 'categorical'" label="安全值：选中值">
          <div class="target-row" style="width: 100%">
            <el-select v-model="profileSelectedType" style="width: 120px" data-testid="profile-selected-type">
              <el-option label="字符串" value="string" />
              <el-option label="布尔" value="boolean" />
            </el-select>
            <el-select v-if="profileSelectedType === 'boolean'" v-model="profileSelectedText" style="flex: 1" data-testid="profile-selected-bool">
              <el-option label="true" value="true" />
              <el-option label="false" value="false" />
            </el-select>
            <el-input v-else v-model="profileSelectedText" style="flex: 1" placeholder="调用方该题的选项键" data-testid="profile-selected-text" />
          </div>
          <div class="form-help">
            须与调用方该题的选项键完全一致（DeLens 不记录选项文本，无法下拉选择）<template v-if="profileObservedMeta?.option_count">；已观测到 {{ profileObservedMeta.option_count }} 个选项</template>。
          </div>
        </el-form-item>
        <el-form-item v-else-if="editingProfile.kind === 'ordinal'" label="安全值：等级">
          <el-input-number v-model="editingProfile.safe.level" :min="0" :max="profileLevelMax" :step="1" :precision="0" data-testid="profile-level" />
          <div class="form-help" style="margin-left: 8px">
            <template v-if="profileObservedMeta?.level_count">已观测到 {{ profileObservedMeta.level_count }} 个等级，合法范围 0 ~ {{ profileLevelMax }}</template>
            <template v-else>合法范围 0 ~ 9（尚未观测到该题，保存后以实际请求为准）</template>
          </div>
        </el-form-item>
        <el-form-item label="允许在完全替换中合成">
          <el-switch v-model="editingProfile.synthesize" data-testid="profile-synthesize" />
          <div class="form-help" style="margin-left: 8px">
            开启后，完全替换映射模式下未被分类接管的该题不再发往上游，直接返回上方安全值，命中规则的请求也一样。仅当确认该题被答为安全值可接受时开启。
          </div>
        </el-form-item>
      </el-form>

      <template #footer>
        <el-button @click="editingProfile = null">取消</el-button>
        <el-button type="primary" :loading="savingProfile" data-testid="profile-save" @click="saveProfile">保存</el-button>
      </template>
    </el-dialog>
  </section>

  <section class="card" data-testid="profile-coverage">
    <div class="section-head">
      <div>
        <h2>完全替换覆盖情况</h2>
        <div class="form-help">
          按已观测的调用方题推断完全替换映射模式下每题的答案来源。仅依据当前配置静态推断：实际请求中接管仍受题数预算、回填试渲染与策略组分类子集影响，接管失败的题会照常上送。
        </div>
      </div>
      <el-button size="small" :loading="observedLoading" @click="refreshObserved">刷新观测</el-button>
    </div>
    <div class="active-summary" data-testid="profile-coverage-summary">
      <el-tag size="small" type="success" style="margin-right: 6px">分类接管 {{ coverageCounts.takeover }}</el-tag>
      <el-tag size="small" type="warning" style="margin-right: 6px">档案合成 {{ coverageCounts.synthesize }}</el-tag>
      <el-tag size="small" type="info">照常上送 {{ coverageCounts.upstream }}</el-tag>
    </div>
    <el-table :data="coverageRows" row-key="key" :row-class-name="({ row }: { row: { observed: ObservedQuestion } }) => `coverage-row-${row.observed.question_id}`">
      <template #empty>尚无观测到的调用方题；调用方请求经过网关后自动出现。</template>
      <el-table-column label="协议" width="110"><template #default="{ row }">{{ row.observed.protocol }}</template></el-table-column>
      <el-table-column label="题号" min-width="130"><template #default="{ row }"><code>{{ row.observed.question_id }}</code></template></el-table-column>
      <el-table-column label="类型" width="130"><template #default="{ row }">{{ KIND_LABEL[row.observed.kind as Category['kind']] }}</template></el-table-column>
      <el-table-column label="答案来源" width="110">
        <template #default="{ row }">
          <el-tag size="small" :type="row.source === 'takeover' ? 'success' : row.source === 'synthesize' ? 'warning' : 'info'" data-testid="coverage-source">
            {{ COVERAGE_LABEL[row.source as CoverageSource] }}
          </el-tag>
        </template>
      </el-table-column>
      <el-table-column label="说明" min-width="180"><template #default="{ row }">{{ row.detail }}</template></el-table-column>
      <el-table-column label="操作" width="120" fixed="right">
        <template #default="{ row }">
          <el-button v-if="row.profile" size="small" link type="primary" @click="startEditProfile(row.profile)">编辑档案</el-button>
          <el-button v-else size="small" link type="primary" data-testid="coverage-create-profile" @click="startCreateProfile(row.observed)">新建档案</el-button>
        </template>
      </el-table-column>
    </el-table>
  </section>
  </div>
</template>

<style scoped>
.section-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}
.strategy-card {
  margin-bottom: 16px;
}
.active-summary {
  margin-top: 12px;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
}
.replace-groups {
  margin-top: 8px;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  font-size: 0.85rem;
}
.replace-group-pill {
  padding: 2px 8px;
  border-radius: 4px;
  background: var(--el-fill-color-light);
}
.summary-label {
  font-size: 0.85rem;
  font-weight: 500;
  color: var(--el-text-color-regular);
}
.cat-name-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.cat-code-sub {
  font-size: 0.78rem;
  color: var(--el-text-color-secondary);
}
.switch-row {
  display: flex;
  gap: 20px;
  margin-bottom: 12px;
  flex-wrap: wrap;
}
.dynamic-list {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.dynamic-row {
  display: flex;
  align-items: center;
  gap: 8px;
}
.level-index {
  width: 24px;
  text-align: center;
  font-weight: 600;
  color: var(--el-text-color-secondary);
}
.backfill-box {
  border: 1px solid var(--el-border-color-lighter);
  border-radius: 6px;
  padding: 12px 14px;
  margin-bottom: 14px;
  background: var(--el-fill-color-blank);
}
.backfill-fields {
  margin-top: 12px;
}
.target-row {
  display: flex;
  gap: 8px;
  width: 100%;
  align-items: center;
}
.obs-opt {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  width: 100%;
}
.obs-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 0.78rem;
  color: var(--el-text-color-secondary);
}
.bf-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
}
.bf-grid--2 {
  grid-template-columns: repeat(2, minmax(0, 1fr));
}
.bf-section {
  margin-bottom: 4px;
}
.meta-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
.form-help {
  margin-top: 4px;
  font-size: 0.8125rem;
  line-height: 1.4;
  color: var(--c-muted, var(--el-text-color-secondary));
}
.observed-chips {
  display: flex;
  flex-wrap: wrap;
}
.problems {
  margin: 8px 0 0;
  padding-left: 18px;
  color: var(--el-color-danger);
  font-size: 0.85rem;
}
</style>
