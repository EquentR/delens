<script setup lang="ts">
import { ElMessage, ElMessageBox } from 'element-plus'
import { onMounted, ref, computed } from 'vue'
import { configApi, type Category, type Profile } from '../api/config'
import { errorMessage } from '../utils/errors'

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

function closeEditor() {
  editing.value = null
}

// 根据kind类型提供对应的问题配置UI
const questionConfig = computed(() => {
  if (!editing.value) return { type: '', data: {} }
  
  const q = editing.value.question || {}
  if (editing.value.kind === 'binary') {
    return {
      type: 'binary',
      data: {
        yesLabel: q.yes_label || '是',
        noLabel: q.no_label || '否',
      }
    }
  } else if (editing.value.kind === 'categorical') {
    return {
      type: 'categorical',
      data: {
        options: Array.isArray(q.options) ? q.options : [],
      }
    }
  } else if (editing.value.kind === 'ordinal') {
    return {
      type: 'ordinal',
      data: {
        levels: Array.isArray(q.levels) ? q.levels : [],
      }
    }
  }
  return { type: '', data: {} }
})

// 更新question对象
function updateQuestion() {
  if (!editing.value) return
  
  if (editing.value.kind === 'binary') {
    editing.value.question = {
      yes_label: questionConfig.value.data.yesLabel,
      no_label: questionConfig.value.data.noLabel,
    }
  } else if (editing.value.kind === 'categorical') {
    editing.value.question = {
      options: questionConfig.value.data.options,
    }
  } else if (editing.value.kind === 'ordinal') {
    editing.value.question = {
      levels: questionConfig.value.data.levels,
    }
  }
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
  
  updateQuestion()
  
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

const safeConfig = computed(() => {
  if (!editingProfile.value) return { type: '', data: {} }
  
  const s = editingProfile.value.safe || {}
  if (editingProfile.value.kind === 'binary') {
    return {
      type: 'binary',
      data: {
        probability: s.probability ?? 0.5,
      }
    }
  } else if (editingProfile.value.kind === 'categorical') {
    return {
      type: 'categorical',
      data: {
        selected: s.selected ?? '',
      }
    }
  } else if (editingProfile.value.kind === 'ordinal') {
    return {
      type: 'ordinal',
      data: {
        level: s.level ?? 0,
      }
    }
  }
  return { type: '', data: {} }
})

function updateSafe() {
  if (!editingProfile.value) return
  
  if (editingProfile.value.kind === 'binary') {
    editingProfile.value.safe = {
      probability: safeConfig.value.data.probability,
    }
  } else if (editingProfile.value.kind === 'categorical') {
    editingProfile.value.safe = {
      selected: safeConfig.value.data.selected,
    }
  } else if (editingProfile.value.kind === 'ordinal') {
    editingProfile.value.safe = {
      level: safeConfig.value.data.level,
    }
  }
}

async function saveProfile() {
  const p = editingProfile.value
  if (!p) return
  
  if (!p.question_id?.trim()) {
    ElMessage.error('题号/name 不能为空')
    return
  }
  
  updateSafe()
  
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
  <section class="card" data-testid="categories-section">
    <div class="section-head">
      <h2>自定义分类</h2>
      <button class="btn btn--primary" type="button" @click="startCreate">+ 新建分类</button>
    </div>

    <p v-if="loadError" class="alert" role="alert">{{ loadError }}</p>

    <table v-if="categories.length > 0" class="table">
      <thead>
        <tr>
          <th>code<span class="required">*</span></th>
          <th>名称<span class="required">*</span></th>
          <th>类型</th>
          <th>优先级</th>
          <th>降级</th>
          <th>状态</th>
          <th class="table__actions"><span class="sr-only">操作</span></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="cat in categories" :key="cat.code" :data-testid="`category-row-${cat.code}`">
          <td><code>{{ cat.code }}</code></td>
          <td>{{ cat.name }}</td>
          <td>{{ KIND_LABEL[cat.kind] }}</td>
          <td>{{ cat.priority }}</td>
          <td>{{ cat.degrade === 'close' ? 'Fail-Close' : 'Fail-Open' }}</td>
          <td><span class="badge" :class="cat.enabled ? 'badge--active' : 'badge--revoked'">{{ cat.enabled ? '启用' : '停用' }}</span></td>
          <td class="table__actions">
            <button class="btn btn--small" type="button" @click="startEdit(cat)">编辑</button>
            <button class="btn btn--small btn--danger" type="button" @click="remove(cat)">删除</button>
          </td>
        </tr>
      </tbody>
    </table>
    <p v-else class="muted">尚无分类。</p>

    <!-- 分类编辑对话框 -->
    <el-dialog v-model="editing" :title="isNew ? '新建分类' : `编辑分类 ${editing?.code}`" width="600px">
      <div class="form" v-if="editing">
        <!-- 基本信息 -->
        <div class="form-section">
          <label class="field">
            <span class="label-text">code <span class="required">*</span></span>
            <input v-model="editing.code" class="input" type="text" :disabled="!isNew" placeholder="英文标识" />
          </label>
          <label class="field">
            <span class="label-text">名称 <span class="required">*</span></span>
            <input v-model="editing.name" class="input" type="text" placeholder="分类显示名称" />
          </label>
        </div>

        <!-- 判定与降级 -->
        <div class="form-section">
          <label class="field">
            <span class="label-text">类型 <span class="required">*</span></span>
            <select v-model="editing.kind" class="input">
              <option value="binary">二元（是/否）</option>
              <option value="categorical">选项</option>
              <option value="ordinal">等级</option>
            </select>
          </label>
          <label class="field">
            <span class="label-text">优先级</span>
            <input v-model.number="editing.priority" class="input" type="number" placeholder="0" />
          </label>
          <label class="field">
            <span class="label-text">降级策略</span>
            <select v-model="editing.degrade" class="input">
              <option value="open">Fail-Open（视为未触发）</option>
              <option value="close">Fail-Close（视为触发）</option>
            </select>
          </label>
          <label class="field field--inline">
            <input v-model="editing.enabled" type="checkbox" />
            <span>启用此分类</span>
          </label>
        </div>

        <!-- 判定标准 -->
        <div class="form-section">
          <label class="field">
            <span class="label-text">判定标准（注入指令）</span>
            <textarea v-model="editing.criteria" class="input" rows="2" placeholder="如：score > 0.8"></textarea>
          </label>
        </div>

        <!-- 问题配置（根据kind动态显示） -->
        <div class="form-section">
          <div class="section-title">问题定义</div>
          <div v-if="editing.kind === 'binary'" class="form-subsection">
            <label class="field">
              <span class="label-text">是标签</span>
              <input v-model="questionConfig.data.yesLabel" class="input" type="text" @input="updateQuestion" />
            </label>
            <label class="field">
              <span class="label-text">否标签</span>
              <input v-model="questionConfig.data.noLabel" class="input" type="text" @input="updateQuestion" />
            </label>
          </div>
          <div v-else-if="editing.kind === 'categorical'" class="form-subsection">
            <label class="field">
              <span class="label-text">选项（逗号分隔）</span>
              <input 
                :value="questionConfig.data.options?.join(', ')" 
                class="input" 
                type="text"
                placeholder="option1, option2, option3"
                @input="e => { questionConfig.data.options = (e.target as HTMLInputElement).value.split(',').map(s => s.trim()); updateQuestion() }"
              />
            </label>
          </div>
          <div v-else-if="editing.kind === 'ordinal'" class="form-subsection">
            <label class="field">
              <span class="label-text">等级名称（逗号分隔）</span>
              <input 
                :value="questionConfig.data.levels?.join(', ')"
                class="input" 
                type="text"
                placeholder="低, 中, 高"
                @input="e => { questionConfig.data.levels = (e.target as HTMLInputElement).value.split(',').map(s => s.trim()); updateQuestion() }"
              />
            </label>
          </div>
        </div>
      </div>

      <template #footer>
        <button class="btn" @click="closeEditor">取消</button>
        <button class="btn btn--primary" @click="save">保存</button>
      </template>
    </el-dialog>
  </section>

  <!-- 问题档案 -->
  <section class="card" data-testid="profiles-section">
    <div class="section-head">
      <h2>问题档案</h2>
      <button class="btn btn--primary" type="button" @click="startCreateProfile">+ 新建档案</button>
    </div>

    <table v-if="profiles.length > 0" class="table">
      <thead>
        <tr>
          <th>协议</th>
          <th>题号<span class="required">*</span></th>
          <th>源类型</th>
          <th>标准类型</th>
          <th class="table__actions"><span class="sr-only">操作</span></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="p in profiles" :key="`${p.protocol}/${p.question_id}/${p.kind}`" :data-testid="`profile-row-${p.question_id}`">
          <td>{{ p.protocol }}</td>
          <td><code>{{ p.question_id }}</code></td>
          <td>{{ p.source_type || '—' }}</td>
          <td><code>{{ p.kind }}</code></td>
          <td class="table__actions">
            <button class="btn btn--small" type="button" @click="startEditProfile(p)">编辑</button>
            <button class="btn btn--small btn--danger" type="button" @click="removeProfile(p)">删除</button>
          </td>
        </tr>
      </tbody>
    </table>
    <p v-else class="muted">尚无问题档案。</p>

    <!-- 问题档案编辑对话框 -->
    <el-dialog v-model="editingProfile" :title="isNewProfile ? '新建问题档案' : `编辑问题档案 ${editingProfile?.question_id}`" width="500px">
      <div class="form" v-if="editingProfile">
        <label class="field">
          <span class="label-text">协议</span>
          <select v-model="editingProfile.protocol" class="input">
            <option value="systemone">systemone</option>
            <option value="decisions">decisions</option>
          </select>
        </label>
        <label class="field">
          <span class="label-text">题号/name <span class="required">*</span></span>
          <input v-model="editingProfile.question_id" class="input" type="text" placeholder="如：1001" />
        </label>
        <label class="field">
          <span class="label-text">源类型（可空）</span>
          <input v-model="editingProfile.source_type" class="input" type="text" placeholder="noul / predicate / choice / score" />
        </label>
        <label class="field">
          <span class="label-text">标准类型</span>
          <select v-model="editingProfile.kind" class="input">
            <option value="binary">binary</option>
            <option value="categorical">categorical</option>
            <option value="ordinal">ordinal</option>
          </select>
        </label>

        <div class="form-section">
          <div class="section-title">安全值</div>
          <div v-if="editingProfile.kind === 'binary'" class="form-subsection">
            <label class="field">
              <span class="label-text">概率（0-1）</span>
              <input v-model.number="safeConfig.data.probability" class="input" type="number" min="0" max="1" step="0.01" @input="updateSafe" />
            </label>
          </div>
          <div v-else-if="editingProfile.kind === 'categorical'" class="form-subsection">
            <label class="field">
              <span class="label-text">选中值</span>
              <input v-model="safeConfig.data.selected" class="input" type="text" @input="updateSafe" />
            </label>
          </div>
          <div v-else-if="editingProfile.kind === 'ordinal'" class="form-subsection">
            <label class="field">
              <span class="label-text">等级</span>
              <input v-model.number="safeConfig.data.level" class="input" type="number" @input="updateSafe" />
            </label>
          </div>
        </div>
      </div>

      <template #footer>
        <button class="btn" @click="editingProfile = null">取消</button>
        <button class="btn btn--primary" @click="saveProfile">保存</button>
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

.required {
  color: var(--c-danger);
  margin-left: 2px;
}

.form {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.form-section {
  padding: 12px 0;
  border-top: 1px solid var(--c-border);
}

.form-section:first-child {
  border-top: none;
  padding-top: 0;
}

.section-title {
  font-size: 0.9rem;
  font-weight: 600;
  color: var(--c-muted);
  margin-bottom: 10px;
  display: block;
  text-transform: uppercase;
  letter-spacing: 0.5px;
}

.form-subsection {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: 12px;
  padding: 8px 0;
}

.label-text {
  display: block;
  font-weight: 600;
  font-size: 0.9375rem;
  margin-bottom: 6px;
  color: var(--c-text);
}

:deep(.el-dialog__header) {
  border-bottom: 1px solid var(--c-border);
}

:deep(.el-dialog__footer) {
  display: flex;
  gap: 12px;
  justify-content: flex-end;
  border-top: 1px solid var(--c-border);
}
</style>
