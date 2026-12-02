<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { configApi, type Category, type Rule } from '../api/config'
import { errorMessage } from '../utils/errors'

const rules = ref<Rule[]>([])
const search = ref('')
const loadError = ref('')
const notice = ref('')
const saveError = ref('')
const problems = ref<string[]>([])

// 盲测采样率（百分比 0~100，对应后端 0~1）。
const samplingPercent = ref(0)
const samplingSaving = ref(false)
const SAMPLE_PRESETS = [
  { label: '关闭 (0%)', percent: 0 },
  { label: '1%', percent: 1 },
  { label: '5%', percent: 5 },
  { label: '10%', percent: 10 },
]

// 编辑对话框：editing 非空即打开；id 为空表示新建。
const editing = ref<Rule | null>(null)
const isNew = ref(false)

const KIND_LABEL: Record<Rule['kind'], string> = {
  allow: '白名单',
  keyword: '关键词',
  regex: '正则',
}

// 各类型在表单中的文案：标签、占位提示与说明（命中即上送决策上游，白名单仅做区间豁免）。
const KIND_HINT: Record<Rule['kind'], { label: string; placeholder: string; help: string }> = {
  keyword: {
    label: '触发关键词',
    placeholder: '如：游戏、工资',
    help: '文本包含该词（忽略大小写）即命中，命中后请求上送决策上游审查。',
  },
  regex: {
    label: '正则表达式',
    placeholder: '如：1[3-9]\\d{9}',
    help: 'RE2 语法；命中后请求上送决策上游审查。保存时会校验能否编译。',
  },
  allow: {
    label: '豁免词',
    placeholder: '如：官方客服',
    help: '仅当某次关键词/正则命中被该词完全覆盖时才豁免，不会让整个请求放行。',
  },
}

// 分类下拉：已有分类 + 输入新 code 即时创建。
const categories = ref<Category[]>([])
const CODE_RE = /^[a-z][a-z0-9_]{1,62}$/

async function loadCategories() {
  try {
    categories.value = (await configApi.listCategories()).categories
  } catch {
    // 分类列表加载失败不阻塞规则编辑；仍可手输 code，由后端校验。
    categories.value = []
  }
}

// 确保分类存在：不存在则（经用户确认后）创建一个“仅规则归类”分类（inject=false）。返回是否可用。
async function ensureCategory(code: string): Promise<boolean> {
  if (!code || categories.value.some((c) => c.code === code)) return true
  if (!CODE_RE.test(code)) {
    ElMessage.error('分类 code 须以小写字母开头，只含小写字母、数字、下划线，长度 2–63')
    return false
  }
  try {
    await ElMessageBox.confirm(
      `分类 “${code}” 不存在，是否创建？将创建一个“仅规则归类”分类（不发往决策上游，仅用于审计归类）；如需发往上游审查，可稍后到“自定义分类”页开启“参与上游审查”并补充判定标准。`,
      '创建分类',
      { confirmButtonText: '创建', cancelButtonText: '取消', type: 'info' },
    )
  } catch {
    return false
  }
  try {
    await configApi.createCategory({
      code, name: code, criteria: '', enabled: true, inject: false, priority: 0,
      degrade: 'open', kind: 'binary', question: {}, backfill: null,
    })
    ElMessage.success(`已创建分类 ${code}（仅规则归类）`)
    await loadCategories()
    return true
  } catch (err) {
    ElMessage.error(errorMessage(err))
    return false
  }
}

async function onCategoryChange(code: string) {
  const r = editing.value
  if (!r) return
  if (!(await ensureCategory(code))) r.category_code = ''
}

// --- 自动 ID：前缀（类型）+ 内容哈希。同一内容永远得到同一 ID，天然幂等去重。 ---
const ID_PREFIX: Record<Rule['kind'], string> = { keyword: 'kw', regex: 'rx', allow: 'al' }

function normalizePattern(kind: Rule['kind'], pattern: string): string {
  const t = pattern.trim()
  return kind === 'regex' ? t : t.toLowerCase()
}

// cyrb53 哈希，输出 base36；仅用于生成稳定标识，不用于安全目的。
function hashText(str: string): string {
  let h1 = 0xdeadbeef
  let h2 = 0x41c6ce57
  for (let i = 0; i < str.length; i++) {
    const ch = str.charCodeAt(i)
    h1 = Math.imul(h1 ^ ch, 2654435761)
    h2 = Math.imul(h2 ^ ch, 1597334677)
  }
  h1 = Math.imul(h1 ^ (h1 >>> 16), 2246822507) ^ Math.imul(h2 ^ (h2 >>> 13), 3266489909)
  h2 = Math.imul(h2 ^ (h2 >>> 16), 2246822507) ^ Math.imul(h1 ^ (h1 >>> 13), 3266489909)
  return (4294967296 * (2097151 & h2) + (h1 >>> 0)).toString(36)
}

function makeRuleId(kind: Rule['kind'], pattern: string): string {
  return `${ID_PREFIX[kind]}-${hashText(normalizePattern(kind, pattern))}`
}

// --- 批量添加关键词 ---
const batchVisible = ref(false)
const batchText = ref('')
const batchCategory = ref('')
const batchPriority = ref(0)
const batchEnabled = ref(true)
const batchBusy = ref(false)
const batchError = ref('')
const batchProblems = ref<string[]>([])
const BATCH_MAX = 200

// 解析输入：按换行与常见分隔符切分，去空白，同批内忽略大小写去重；再剔除已存在的关键词。
const batchParsed = computed(() => {
  const existingIds = new Set(rules.value.map((r) => r.id))
  const existingWords = new Set(rules.value.filter((r) => r.kind === 'keyword').map((r) => r.pattern.trim().toLowerCase()))
  const seen = new Set<string>()
  const fresh: Rule[] = []
  let skipped = 0
  for (const raw of batchText.value.split(/[\n,，、;；]+/)) {
    const word = raw.trim()
    if (!word) continue
    const key = word.toLowerCase()
    if (seen.has(key)) continue
    seen.add(key)
    const id = makeRuleId('keyword', word)
    if (existingIds.has(id) || existingWords.has(key)) {
      skipped++
      continue
    }
    fresh.push({ id, kind: 'keyword', pattern: word, enabled: batchEnabled.value, category_code: batchCategory.value, priority: batchPriority.value })
  }
  return { fresh, skipped }
})

function startBatch() {
  loadCategories()
  batchText.value = ''
  batchCategory.value = ''
  batchPriority.value = 0
  batchEnabled.value = true
  batchError.value = ''
  batchProblems.value = []
  batchVisible.value = true
}

async function onBatchCategoryChange(code: string) {
  if (!(await ensureCategory(code))) batchCategory.value = ''
}

async function submitBatch() {
  if (batchParsed.value.fresh.length === 0 || batchBusy.value) return
  if (batchParsed.value.fresh.length > BATCH_MAX) {
    batchError.value = `单次最多添加 ${BATCH_MAX} 条，当前 ${batchParsed.value.fresh.length} 条`
    return
  }
  batchBusy.value = true
  batchError.value = ''
  batchProblems.value = []
  try {
    // 提交前重新拉取规则并重算“新增/跳过”：导入按 id 整行覆盖，
    // 用过期列表判断会把别处刚加的同名规则（分类/优先级/启用状态）静默覆盖。
    rules.value = (await configApi.listRules()).rules
    const list = batchParsed.value.fresh
    if (list.length === 0) {
      batchError.value = '这些关键词刚刚已被他处添加，无需再添加'
      return
    }
    // 走导入接口：一个事务、一次热更新；默认按键合并，不带 prune，不会删除已有规则。
    await configApi.importConfig(JSON.stringify({ rules: list }), { dryRun: false, prune: false })
    notice.value = `已批量添加 ${list.length} 条关键词${batchParsed.value.skipped ? `（跳过已存在 ${batchParsed.value.skipped} 条）` : ''}`
    batchVisible.value = false
    await load()
  } catch (err) {
    const e = err as Error & { problems?: string[] }
    batchError.value = errorMessage(err)
    batchProblems.value = e.problems ?? []
  } finally {
    batchBusy.value = false
  }
}
onMounted(() => {
  load()
  loadCategories()
  loadSampling()
})

async function loadSampling() {
  const res = await configApi.getSampling().catch(() => null)
  if (res && typeof res.blind_sample_rate === 'number') {
    samplingPercent.value = Math.round(res.blind_sample_rate * 10000) / 100
  }
}

async function saveSampling(overridePercent?: number) {
  if (samplingSaving.value) return
  const pct = overridePercent ?? samplingPercent.value
  if (typeof pct !== 'number' || Number.isNaN(pct) || pct < 0 || pct > 100) {
    ElMessage.error('盲测采样比例必须在 0% 到 100% 之间')
    return
  }
  const rate = Math.round(pct * 100) / 10000
  samplingSaving.value = true
  try {
    await configApi.setSampling(rate)
    samplingPercent.value = Math.round(rate * 10000) / 100
    ElMessage.success(rate > 0 ? `盲测采样已设为 ${samplingPercent.value}%` : '盲测采样已关闭')
  } catch (err) {
    ElMessage.error(errorMessage(err))
  } finally {
    samplingSaving.value = false
  }
}

async function load() {
  loadError.value = ''
  try {
    const res = await configApi.listRules()
    rules.value = res.rules
  } catch (err) {
    loadError.value = errorMessage(err)
  }
}

function filtered() {
  const q = search.value.trim().toLowerCase()
  if (!q) return rules.value
  return rules.value.filter(
    (r) =>
      r.id.toLowerCase().includes(q) ||
      r.pattern.toLowerCase().includes(q) ||
      r.category_code.toLowerCase().includes(q),
  )
}

function blank(): Rule {
  return { id: '', kind: 'keyword', pattern: '', enabled: true, category_code: '', priority: 0 }
}

function startCreate() {
  loadCategories()
  isNew.value = true
  saveError.value = ''
  problems.value = []
  editing.value = blank()
}

function startEdit(rule: Rule) {
  loadCategories()
  isNew.value = false
  saveError.value = ''
  problems.value = []
  editing.value = { ...rule }
}

const dialogVisible = computed({
  get: () => editing.value !== null,
  set: (v: boolean) => { if (!v) editing.value = null },
})

function closeEditor() {
  editing.value = null
}

async function save() {
  const r = editing.value
  if (!r) return
  saveError.value = ''
  problems.value = []
  if (isNew.value) {
    r.pattern = r.pattern.trim()
    if (!r.pattern) {
      saveError.value = `${KIND_HINT[r.kind].label}不能为空`
      return
    }
    if (r.kind !== 'regex' && /[\r\n]/.test(r.pattern)) {
      saveError.value = '单个关键词或豁免词不能包含换行；如需一次添加多个，请使用「批量添加关键词」'
      return
    }
    r.id = makeRuleId(r.kind, r.pattern)
    if (rules.value.some((x) => x.id === r.id)) {
      saveError.value = '已存在相同内容的规则'
      return
    }
  }
  try {
    await configApi.putRule(r)
    notice.value = `已保存规则 ${r.id}`
    editing.value = null
    await load()
  } catch (err) {
    const e = err as Error & { problems?: string[] }
    saveError.value = errorMessage(err)
    problems.value = e.problems ?? []
  }
}

async function remove(rule: Rule) {
  notice.value = ''
  try {
    await configApi.deleteRule(rule.id)
    notice.value = `已删除规则 ${rule.id}`
    await load()
  } catch (err) {
    notice.value = errorMessage(err)
  }
}

async function toggle(rule: Rule) {
  try {
    await configApi.putRule({ ...rule, enabled: !rule.enabled })
    await load()
  } catch (err) {
    notice.value = errorMessage(err)
  }
}
</script>

<template>
  <section class="card" data-testid="sampling-card">
    <div class="section-head">
      <div>
        <h3 style="margin: 0">盲测采样策略</h3>
        <div class="form-help">对未命中规则且原本可短路的请求，按比例抽样送往决策上游审查以评估规则召回能力；设为 0% 表示关闭。</div>
      </div>
      <div class="sampling-controls">
        <el-button-group>
          <el-button
            v-for="p in SAMPLE_PRESETS"
            :key="p.percent"
            size="small"
            :type="samplingPercent === p.percent ? 'primary' : 'default'"
            :disabled="samplingSaving"
            :data-testid="`sampling-preset-${p.percent}`"
            @click="saveSampling(p.percent)"
          >
            {{ p.label }}
          </el-button>
        </el-button-group>
        <el-input-number
          v-model="samplingPercent"
          :min="0"
          :max="100"
          :step="1"
          :precision="2"
          size="small"
          controls-position="right"
          aria-label="盲测采样百分比"
          data-testid="sampling-percent-input"
          style="width: 118px"
        />
        <span class="muted">%</span>
        <el-button type="primary" size="small" :loading="samplingSaving" data-testid="sampling-save" @click="saveSampling()">
          保存
        </el-button>
      </div>
    </div>
  </section>

  <section class="card" data-testid="rules-section">
    <div class="section-head">
      <h2>规则</h2>
      <div class="section-head__actions">
        <el-input v-model="search" clearable placeholder="搜索 id / 内容 / 分类" aria-label="搜索规则" style="width: 220px" />
        <el-button data-testid="batch-rule" @click="startBatch">批量添加关键词</el-button>
        <el-button type="primary" data-testid="create-rule" @click="startCreate">新建规则</el-button>
      </div>
    </div>

    <el-alert v-if="notice" :title="notice" type="success" show-icon :closable="false" role="status" style="margin: 0.5rem 0" />
    <el-alert v-if="loadError" :title="loadError" type="error" show-icon :closable="false" role="alert" style="margin: 0.5rem 0" />

    <el-table :data="filtered()" row-key="id" :row-class-name="({ row }: { row: Rule }) => `rule-row-${row.id}`">
      <template #empty>暂无匹配的规则。</template>
      <el-table-column label="ID" min-width="120"><template #default="{ row }"><code>{{ row.id }}</code></template></el-table-column>
      <el-table-column label="类型" width="90"><template #default="{ row }">{{ KIND_LABEL[row.kind as Rule['kind']] }}</template></el-table-column>
      <el-table-column label="模式" min-width="220" show-overflow-tooltip><template #default="{ row }"><code class="pattern-cell" :title="row.pattern">{{ row.pattern }}</code></template></el-table-column>
      <el-table-column label="分类" min-width="110"><template #default="{ row }">{{ row.category_code || '—' }}</template></el-table-column>
      <el-table-column prop="priority" label="优先级" width="90" />
      <el-table-column label="状态" width="90">
        <template #default="{ row }">
          <el-tag :type="row.enabled ? 'success' : 'info'" style="cursor: pointer" @click="toggle(row)">{{ row.enabled ? '启用' : '停用' }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column label="操作" width="140" fixed="right">
        <template #default="{ row }">
          <el-button size="small" link type="primary" :data-testid="`edit-rule-${row.id}`" @click="startEdit(row)">编辑</el-button>
          <el-button size="small" link type="danger" :data-testid="`delete-rule-${row.id}`" @click="remove(row)">删除</el-button>
        </template>
      </el-table-column>
    </el-table>

    <el-dialog v-model="dialogVisible" :title="isNew ? '新建规则' : `编辑规则 ${editing?.id ?? ''}`" width="520px" destroy-on-close>
      <el-form v-if="editing" label-position="top" data-testid="rule-editor" @submit.prevent="save">
        <el-alert type="info" show-icon :closable="false" style="margin-bottom: 16px"
          title="命中规则 = 请求上送决策上游审查；规则本身不会直接拦截或放行。" />
        <el-form-item v-if="!isNew" label="ID（由内容自动生成，审计中以此标识命中规则）">
          <code data-testid="rule-id">{{ editing.id }}</code>
        </el-form-item>
        <el-form-item label="类型" required>
          <el-radio-group v-model="editing.kind" data-testid="rule-kind">
            <el-radio-button value="keyword">关键词（触发上送）</el-radio-button>
            <el-radio-button value="regex">正则（触发上送）</el-radio-button>
            <el-radio-button value="allow">白名单（区间豁免）</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item :label="KIND_HINT[editing.kind].label" required>
          <el-input v-model="editing.pattern" type="textarea" :rows="2" :placeholder="KIND_HINT[editing.kind].placeholder" data-testid="rule-pattern" />
          <div class="form-help">{{ KIND_HINT[editing.kind].help }}</div>
        </el-form-item>
        <el-form-item v-if="editing.kind !== 'allow'" label="风险分类（可选，仅用于审计归类）">
          <el-select
            v-model="editing.category_code"
            filterable
            allow-create
            default-first-option
            clearable
            placeholder="选择已有分类，或输入新 code 创建"
            style="width: 100%"
            data-testid="rule-category"
            @change="onCategoryChange"
          >
            <el-option v-for="c in categories" :key="c.code" :label="`${c.name}（${c.code}）`" :value="c.code" />
          </el-select>
          <div class="form-help">命中后该分类 code 会记入审计；不影响向上游注入哪些问题。</div>
        </el-form-item>
        <el-form-item v-if="editing.kind !== 'allow'" label="优先级（越大越靠前，仅影响命中结果的排序）">
          <el-input-number v-model="editing.priority" data-testid="rule-priority" />
        </el-form-item>
        <el-form-item>
          <el-checkbox v-model="editing.enabled" data-testid="rule-enabled">启用</el-checkbox>
        </el-form-item>

        <el-alert v-if="saveError" :title="saveError" type="error" show-icon :closable="false" role="alert" />
        <ul v-if="problems.length > 0" class="problems" data-testid="rule-problems">
          <li v-for="(p, i) in problems" :key="i">{{ p }}</li>
        </ul>
      </el-form>
      <template #footer>
        <el-button @click="closeEditor">取消</el-button>
        <el-button type="primary" data-testid="rule-save" @click="save">保存</el-button>
      </template>
    </el-dialog>
    <el-dialog v-model="batchVisible" title="批量添加关键词" width="560px" destroy-on-close>
      <el-form label-position="top" @submit.prevent>
        <el-form-item label="关键词" required>
          <el-input
            v-model="batchText"
            type="textarea"
            :rows="8"
            placeholder="每行一个，也可用逗号、顿号分隔&#10;如：&#10;游戏&#10;工资"
            data-testid="batch-text"
          />
          <div class="form-help" data-testid="batch-summary">
            将添加 {{ batchParsed.fresh.length }} 条<template v-if="batchParsed.skipped">，已存在 {{ batchParsed.skipped }} 条将跳过</template>；
            关键词忽略大小写，命中后请求上送决策上游。
          </div>
        </el-form-item>
        <el-form-item label="风险分类（可选，仅用于审计归类）">
          <el-select
            v-model="batchCategory"
            filterable
            allow-create
            default-first-option
            clearable
            placeholder="选择已有分类，或输入新 code 创建"
            style="width: 100%"
            data-testid="batch-category"
            @change="onBatchCategoryChange"
          >
            <el-option v-for="c in categories" :key="c.code" :label="`${c.name}（${c.code}）`" :value="c.code" />
          </el-select>
        </el-form-item>
        <el-form-item label="优先级（整批共用）">
          <el-input-number v-model="batchPriority" />
        </el-form-item>
        <el-form-item>
          <el-checkbox v-model="batchEnabled">启用</el-checkbox>
        </el-form-item>
        <el-alert v-if="batchError" :title="batchError" type="error" show-icon :closable="false" role="alert" />
        <ul v-if="batchProblems.length > 0" class="problems" data-testid="batch-problems">
          <li v-for="(p, i) in batchProblems" :key="i">{{ p }}</li>
        </ul>
      </el-form>
      <template #footer>
        <el-button @click="batchVisible = false">取消</el-button>
        <el-button type="primary" :loading="batchBusy" :disabled="batchParsed.fresh.length === 0" data-testid="batch-submit" @click="submitBatch">
          添加 {{ batchParsed.fresh.length }} 条
        </el-button>
      </template>
    </el-dialog>
  </section>
</template>
<style scoped>
.form-help {
  margin-top: 4px;
  font-size: 0.8125rem;
  line-height: 1.4;
  color: var(--c-muted);
}
.section-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}
.section-head__actions {
  display: flex;
  gap: 10px;
  flex-wrap: wrap;
}
.sampling-controls {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.section-head__actions .input {
  min-width: 200px;
}
.pattern-cell {
  display: block;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.badge--clickable {
  cursor: pointer;
  border: none;
  padding: 4px 10px;
}
</style>

