<script setup lang="ts">
import { ElMessage, ElMessageBox } from 'element-plus'
import { onMounted, ref, computed } from 'vue'
import { configApi, type Category, type Profile } from '../api/config'
import { errorMessage } from '../utils/errors'

const props = withDefaults(defineProps<{ part?: 'categories' | 'profiles' }>(), { part: 'categories' })

const categories = ref<Category[]>([])
const profiles = ref<Profile[]>([])
const loadError = ref('')

const editing = ref<Category | null>(null)
const isNew = ref(false)

const KIND_LABEL: Record<Category['kind'], string> = {
  binary: '二元（是否）',
  categorical: '选项',
  ordinal: '等级',
}

onMounted(load)

async function load() {
  loadError.value = ''
  try {
    const [c, p] = await Promise.all([configApi.listCategories(), configApi.listProfiles()])
    categories.value = c.categories
    profiles.value = p.profiles
  } catch (err) {
    loadError.value = errorMessage(err)
    ElMessage.error(loadError.value)
  }
}

function blank(): Category {
  return {
    code: '', name: '', criteria: '', enabled: true, priority: 0, degrade: 'open', kind: 'binary',
    question: {}, backfill: null,
  }
}

function startCreate() {
  editing.value = blank()
  isNew.value = true
}

function startEdit(cat: Category) {
  editing.value = JSON.parse(JSON.stringify(cat)) as Category
  isNew.value = false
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

// --- 问题定义编辑（B2 类型保真）---
// 后端 risk.QuestionDef：binary 无附加字段；categorical 的 options 是
// [{value, description}] 对象数组；ordinal 的 levels 是 [{label, description}] 对象数组。
// 输入框以逗号分隔的文本编辑，保存时映射为对象数组，绝不出产字符串数组或虚构字段。

// 选项值与文本的互相表示：bool 值以 "true"/"false" 文本参与编辑，其他类型用字符串本身。
// 映射回对象时按文本匹配已有选项——命中则保留原 value 类型与 description，
// 未命中才按文本构造新选项（"true"/"false" 文本还原为 bool）。
function optionText(o: unknown): string {
  if (typeof o === 'object' && o !== null) {
    return String((o as { value?: unknown }).value ?? '')
  }
  return String(o)
}

function textToOptionValue(text: string): string | boolean {
  if (text === 'true') return true
  if (text === 'false') return false
  return text
}

// optionsText 是 categorical 选项的逗号分隔文本视图（从 editing.question.options 导出）。
const optionsText = computed({
  get() {
    const opts = editing.value?.question?.options
    if (!Array.isArray(opts)) return ''
    return opts.map(optionText).join(', ')
  },
  set(text: string) {
    if (!editing.value) return
    const existing = Array.isArray(editing.value.question?.options) ? editing.value.question.options : []
    const byText = new Map(existing.filter((o) => typeof o === 'object' && o !== null).map((o) => [optionText(o), o as { value: unknown; description?: string }]))
    const values = text.split(',').map((s) => s.trim()).filter((s) => s !== '')
    editing.value.question = {
      ...editing.value.question,
      options: values.map((v) => {
        const hit = byText.get(v)
        if (hit) return hit // 保留原 value 类型与 description
        return { value: textToOptionValue(v) }
      }),
    }
  },
})

// levelsText 是 ordinal 等级的逗号分隔文本视图。编辑时按 label 文本匹配已有等级，
// 保留其 description；未命中才构造新等级。
const levelsText = computed({
  get() {
    const levels = editing.value?.question?.levels
    if (!Array.isArray(levels)) return ''
    return levels.map((l) => (typeof l === 'object' && l !== null ? String((l as { label?: unknown }).label ?? '') : String(l))).join(', ')
  },
  set(text: string) {
    if (!editing.value) return
    const existing = Array.isArray(editing.value.question?.levels) ? editing.value.question.levels : []
    const byLabel = new Map(existing.filter((l) => typeof l === 'object' && l !== null).map((l) => [String((l as { label?: unknown }).label ?? ''), l as { label: string; description?: string }]))
    const labels = text.split(',').map((s) => s.trim()).filter((s) => s !== '')
    editing.value.question = {
      ...editing.value.question,
      levels: labels.map((label) => byLabel.get(label) ?? { label }),
    }
  },
})

// 切换类型时清理另一类型的字段，避免串型污染。
function onKindChange() {
  if (!editing.value) return
  if (editing.value.kind === 'binary') {
    // binary 无附加字段：清空整个 question。
    editing.value.question = {}
    return
  }
  const q = { ...editing.value.question }
  if (editing.value.kind === 'categorical') {
    delete q.levels
  } else if (editing.value.kind === 'ordinal') {
    delete q.options
  }
  editing.value.question = q
}

async function save() {
  const cat = editing.value
  if (!cat) return

  if (!cat.code?.trim()) {
    ElMessage.error('code 不能为空')
    return
  }
  if (!cat.name?.trim()) {
    ElMessage.error('名称不能为空')
    return
  }

  try {
    if (isNew.value) await configApi.createCategory(cat)
    else await configApi.updateCategory(cat)
    ElMessage.success(`已保存分类 ${cat.code}`)
    editing.value = null
    await load()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

async function remove(cat: Category) {
  try {
    await ElMessageBox.confirm(`确认删除分类 ${cat.code}?`, '删除确认', {
      confirmButtonText: '删除',
      cancelButtonText: '取消',
      type: 'warning',
    })
    await configApi.deleteCategory(cat.code)
    ElMessage.success(`已删除分类 ${cat.code}`)
    await load()
  } catch (err) {
    if (err instanceof Error && err.message === 'cancel') return
    ElMessage.error(errorMessage(err))
  }
}

// --- 问题档案 ---

function blankProfile(): Profile {
  return { protocol: 'systemone', question_id: '', kind: 'binary', safe: {} }
}

const editingProfile = ref<Profile | null>(null)
const isNewProfile = ref(false)

function startCreateProfile() {
  editingProfile.value = blankProfile()
  isNewProfile.value = true
}

function startEditProfile(p: Profile) {
  editingProfile.value = JSON.parse(JSON.stringify(p)) as Profile
  isNewProfile.value = false
}

// 安全值编辑：直接绑定 editingProfile.safe 的对应字段（形状与后端 risk.Value 一致：
// binary=probability、categorical=selected、ordinal=level），切换类型时重置为对应单字段。
function onProfileKindChange() {
  if (!editingProfile.value) return
  if (editingProfile.value.kind === 'binary') {
    editingProfile.value.safe = { probability: 0 }
  } else if (editingProfile.value.kind === 'categorical') {
    editingProfile.value.safe = { selected: '' }
  } else if (editingProfile.value.kind === 'ordinal') {
    editingProfile.value.safe = { level: 0 }
  }
}

async function saveProfile() {
  const p = editingProfile.value
  if (!p) return

  if (!p.question_id?.trim()) {
    ElMessage.error('题号/name 不能为空')
    return
  }

  try {
    await configApi.putProfile(p)
    ElMessage.success(`已保存问题档案 ${p.question_id}`)
    editingProfile.value = null
    await load()
  } catch (err) {
    ElMessage.error(errorMessage(err))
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
    ElMessage.error(errorMessage(err))
  }
}
</script>

<template>
  <!-- 自定义分类 -->
  <section v-if="props.part === 'categories'" class="card" data-testid="categories-section">
    <div class="section-head">
      <h2>自定义分类</h2>
      <el-button type="primary" data-testid="create-category" @click="startCreate">+ 新建分类</el-button>
    </div>

    <el-alert v-if="loadError" :title="loadError" type="error" show-icon :closable="false" role="alert" style="margin: 0.5rem 0" />

    <el-table :data="categories" row-key="code" :row-class-name="({ row }: { row: Category }) => `category-row-${row.code}`">
      <template #empty>尚无分类。</template>
      <el-table-column label="code" min-width="130"><template #default="{ row }"><code>{{ row.code }}</code></template></el-table-column>
      <el-table-column prop="name" label="名称" min-width="130" />
      <el-table-column label="类型" width="130"><template #default="{ row }">{{ KIND_LABEL[row.kind as Category['kind']] }}</template></el-table-column>
      <el-table-column prop="priority" label="优先级" width="90" />
      <el-table-column label="降级" width="110"><template #default="{ row }">{{ row.degrade === 'close' ? 'Fail-Close' : 'Fail-Open' }}</template></el-table-column>
      <el-table-column label="状态" width="90">
        <template #default="{ row }"><el-tag :type="row.enabled ? 'success' : 'info'">{{ row.enabled ? '启用' : '停用' }}</el-tag></template>
      </el-table-column>
      <el-table-column label="操作" width="140" fixed="right">
        <template #default="{ row }">
          <el-button size="small" link type="primary" :data-testid="`edit-category-${row.code}`" @click="startEdit(row)">编辑</el-button>
          <el-button size="small" link type="danger" @click="remove(row)">删除</el-button>
        </template>
      </el-table-column>
    </el-table>

    <!-- 分类编辑对话框 -->
    <el-dialog v-model="categoryDialog" :title="isNew ? '新建分类' : `编辑分类 ${editing?.code ?? ''}`" width="600px" destroy-on-close>
      <el-form v-if="editing" label-position="top" @submit.prevent="save">
        <el-form-item label="code" required>
          <el-input v-model="editing.code" :disabled="!isNew" placeholder="英文标识，如 fraud_risk" data-testid="category-code" />
        </el-form-item>
        <el-form-item label="名称" required>
          <el-input v-model="editing.name" placeholder="分类显示名称" data-testid="category-name" />
        </el-form-item>
        <el-form-item label="类型" required>
          <el-radio-group v-model="editing.kind" data-testid="category-kind" @change="onKindChange">
            <el-radio-button value="binary">二元（是/否）</el-radio-button>
            <el-radio-button value="categorical">选项</el-radio-button>
            <el-radio-button value="ordinal">等级</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item v-if="editing.kind === 'categorical'" label="选项（逗号分隔）">
          <el-input v-model="optionsText" placeholder="option1, option2, option3" data-testid="category-options" />
        </el-form-item>
        <el-form-item v-else-if="editing.kind === 'ordinal'" label="等级名称（逗号分隔，从低到高）">
          <el-input v-model="levelsText" placeholder="低, 中, 高" data-testid="category-levels" />
        </el-form-item>
        <el-form-item label="判定标准（注入指令）">
          <el-input v-model="editing.criteria" type="textarea" :rows="2" placeholder="如：score > 0.8" />
        </el-form-item>
        <el-form-item label="降级策略">
          <el-select v-model="editing.degrade" style="width: 100%">
            <el-option label="Fail-Open（视为未触发）" value="open" />
            <el-option label="Fail-Close（视为触发）" value="close" />
          </el-select>
        </el-form-item>
        <el-form-item label="优先级">
          <el-input-number v-model="editing.priority" />
        </el-form-item>
        <el-form-item>
          <el-checkbox v-model="editing.enabled">启用此分类</el-checkbox>
        </el-form-item>
      </el-form>

      <template #footer>
        <el-button @click="closeEditor">取消</el-button>
        <el-button type="primary" data-testid="category-save" @click="save">保存</el-button>
      </template>
    </el-dialog>
  </section>

  <!-- 问题档案 -->
  <section v-else class="card" data-testid="profiles-section">
    <div class="section-head">
      <h2>问题档案</h2>
      <el-button type="primary" data-testid="create-profile" @click="startCreateProfile">+ 新建档案</el-button>
    </div>

    <el-table :data="profiles" :row-key="(p: Profile) => `${p.protocol}/${p.question_id}/${p.kind}`" :row-class-name="({ row }: { row: Profile }) => `profile-row-${row.question_id}`">
      <template #empty>尚无问题档案。</template>
      <el-table-column prop="protocol" label="协议" width="130" />
      <el-table-column label="题号" min-width="130"><template #default="{ row }"><code>{{ row.question_id }}</code></template></el-table-column>
      <el-table-column label="源类型" min-width="120"><template #default="{ row }">{{ row.source_type || '—' }}</template></el-table-column>
      <el-table-column label="标准类型" min-width="120"><template #default="{ row }"><code>{{ row.kind }}</code></template></el-table-column>
      <el-table-column label="操作" width="140" fixed="right">
        <template #default="{ row }">
          <el-button size="small" link type="primary" @click="startEditProfile(row)">编辑</el-button>
          <el-button size="small" link type="danger" @click="removeProfile(row)">删除</el-button>
        </template>
      </el-table-column>
    </el-table>

    <!-- 问题档案编辑对话框 -->
    <el-dialog v-model="profileDialog" :title="isNewProfile ? '新建问题档案' : `编辑问题档案 ${editingProfile?.question_id ?? ''}`" width="500px" destroy-on-close>
      <el-form v-if="editingProfile" label-position="top" @submit.prevent="saveProfile">
        <el-form-item label="协议">
          <el-radio-group v-model="editingProfile.protocol">
            <el-radio-button value="systemone">systemone</el-radio-button>
            <el-radio-button value="decisions">decisions</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item label="题号/name" required>
          <el-input v-model="editingProfile.question_id" placeholder="如：1001" data-testid="profile-question-id" />
        </el-form-item>
        <el-form-item label="源类型（可空）">
          <el-input v-model="editingProfile.source_type" placeholder="noul / predicate / choice / score" />
        </el-form-item>
        <el-form-item label="标准类型">
          <el-radio-group v-model="editingProfile.kind" @change="onProfileKindChange">
            <el-radio-button value="binary">binary</el-radio-button>
            <el-radio-button value="categorical">categorical</el-radio-button>
            <el-radio-button value="ordinal">ordinal</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item v-if="editingProfile.kind === 'binary'" label="安全值：概率（0-1）">
          <el-input-number v-model="editingProfile.safe.probability" :min="0" :max="1" :step="0.01" />
        </el-form-item>
        <el-form-item v-else-if="editingProfile.kind === 'categorical'" label="安全值：选中值">
          <el-input v-model="editingProfile.safe.selected" />
        </el-form-item>
        <el-form-item v-else-if="editingProfile.kind === 'ordinal'" label="安全值：等级">
          <el-input-number v-model="editingProfile.safe.level" />
        </el-form-item>
      </el-form>

      <template #footer>
        <el-button @click="editingProfile = null">取消</el-button>
        <el-button type="primary" data-testid="profile-save" @click="saveProfile">保存</el-button>
      </template>
    </el-dialog>
  </section>
</template>

<style scoped>
.section-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}
</style>