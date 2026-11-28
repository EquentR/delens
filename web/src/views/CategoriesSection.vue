<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { configApi, type Category, type Profile } from '../api/config'
import { errorMessage } from '../utils/errors'

const categories = ref<Category[]>([])
const profiles = ref<Profile[]>([])
const loadError = ref('')
const notice = ref('')
const editing = ref<Category | null>(null)
const isNew = ref(false)
const saveError = ref('')
const problems = ref<string[]>([])
const editingProfile = ref<Profile | null>(null)
const isNewProfile = ref(false)
const profileError = ref('')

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
  }
}

function blank(): Category {
  return {
    code: '', name: '', criteria: '', enabled: true, priority: 0, degrade: 'open', kind: 'binary',
    question: {}, backfill: null,
  }
}

function startCreate() {
  isNew.value = true
  saveError.value = ''
  problems.value = []
  editing.value = blank()
}

function startEdit(cat: Category) {
  isNew.value = false
  saveError.value = ''
  problems.value = []
  editing.value = JSON.parse(JSON.stringify(cat)) as Category
}

function closeEditor() {
  editing.value = null
}

// 编辑器内 question/backfill 的 JSON 文本视图（高级编辑）。
const questionJSON = ref('')
const backfillJSON = ref('')
const jsonError = ref('')

function syncJSON() {
  if (!editing.value) return
  questionJSON.value = JSON.stringify(editing.value.question ?? {}, null, 2)
  backfillJSON.value = editing.value.backfill ? JSON.stringify(editing.value.backfill, null, 2) : ''
  jsonError.value = ''
}

function openEditor(cat: Category | null) {
  if (cat) startEdit(cat)
  else startCreate()
  // 等 editing 赋值后同步 JSON 视图。
  setTimeout(syncJSON, 0)
}

async function save() {
  const cat = editing.value
  if (!cat) return
  saveError.value = ''
  problems.value = []
  jsonError.value = ''
  try {
    cat.question = JSON.parse(questionJSON.value || '{}')
  } catch {
    jsonError.value = '问题定义不是有效 JSON'
    return
  }
  try {
    cat.backfill = backfillJSON.value.trim() === '' ? null : JSON.parse(backfillJSON.value)
  } catch {
    jsonError.value = '回填映射不是有效 JSON'
    return
  }
  try {
    if (isNew.value) await configApi.createCategory(cat)
    else await configApi.updateCategory(cat)
    notice.value = `已保存分类 ${cat.code}`
    editing.value = null
    await load()
  } catch (err) {
    const e = err as Error & { problems?: string[] }
    saveError.value = errorMessage(err)
    problems.value = e.problems ?? []
  }
}

async function remove(cat: Category) {
  notice.value = ''
  try {
    await configApi.deleteCategory(cat.code)
    notice.value = `已删除分类 ${cat.code}`
    await load()
  } catch (err) {
    const e = err as Error & { references?: string[] }
    const refs = e.references && e.references.length > 0 ? `（引用规则：${e.references.join('、')}）` : ''
    notice.value = errorMessage(err) + refs
  }
}

// --- 问题档案 ---

function blankProfile(): Profile {
  return { protocol: 'systemone', question_id: '', kind: 'binary', safe: {} }
}

function startCreateProfile() {
  isNewProfile.value = true
  profileError.value = ''
  editingProfile.value = blankProfile()
  safeJSON.value = '{}'
}

function startEditProfile(p: Profile) {
  isNewProfile.value = false
  profileError.value = ''
  editingProfile.value = JSON.parse(JSON.stringify(p)) as Profile
  safeJSON.value = JSON.stringify(p.safe ?? {}, null, 2)
}

const safeJSON = ref('{}')

async function saveProfile() {
  const p = editingProfile.value
  if (!p) return
  profileError.value = ''
  try {
    p.safe = JSON.parse(safeJSON.value || '{}')
  } catch {
    profileError.value = '安全值不是有效 JSON'
    return
  }
  try {
    await configApi.putProfile(p)
    notice.value = `已保存问题档案 ${p.question_id}`
    editingProfile.value = null
    await load()
  } catch (err) {
    profileError.value = errorMessage(err)
  }
}

async function removeProfile(p: Profile) {
  notice.value = ''
  try {
    await configApi.deleteProfile(p)
    notice.value = `已删除问题档案 ${p.question_id}`
    await load()
  } catch (err) {
    notice.value = errorMessage(err)
  }
}
</script>

<template>
  <section class="card" data-testid="categories-section">
    <div class="section-head">
      <h2>自定义分类</h2>
      <button class="btn" type="button" data-testid="create-category" @click="openEditor(null)">新建分类</button>
    </div>
    <p v-if="notice" class="notice" role="status">{{ notice }}</p>
    <p v-if="loadError" class="alert" role="alert">{{ loadError }}</p>

    <table v-if="categories.length > 0" class="table">
      <thead>
        <tr><th>code</th><th>名称</th><th>类型</th><th>优先级</th><th>降级</th><th>状态</th><th class="table__actions"><span class="sr-only">操作</span></th></tr>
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
            <button class="btn btn--small" type="button" :data-testid="`edit-category-${cat.code}`" @click="openEditor(cat)">编辑</button>
            <button class="btn btn--small btn--danger" type="button" :data-testid="`delete-category-${cat.code}`" @click="remove(cat)">删除</button>
          </td>
        </tr>
      </tbody>
    </table>
    <p v-else class="muted">尚无分类。</p>

    <div v-if="editing" class="editor-backdrop" data-testid="category-editor" @click.self="closeEditor">
      <div class="editor card">
        <h3>{{ isNew ? '新建分类' : `编辑分类 ${editing.code}` }}</h3>
        <div class="editor__grid">
          <label class="field"><span>code</span><input v-model="editing.code" class="input" :disabled="!isNew" data-testid="cat-code" /></label>
          <label class="field"><span>名称</span><input v-model="editing.name" class="input" data-testid="cat-name" /></label>
          <label class="field"><span>类型</span>
            <select v-model="editing.kind" class="input" data-testid="cat-kind">
              <option value="binary">二元（是否）</option>
              <option value="categorical">选项</option>
              <option value="ordinal">等级</option>
            </select>
          </label>
          <label class="field"><span>优先级</span><input v-model.number="editing.priority" class="input" type="number" /></label>
          <label class="field"><span>降级策略</span>
            <select v-model="editing.degrade" class="input">
              <option value="open">Fail-Open（视为未触发）</option>
              <option value="close">Fail-Close（视为触发）</option>
            </select>
          </label>
          <label class="field field--inline"><input v-model="editing.enabled" type="checkbox" /><span>启用</span></label>
        </div>
        <label class="field"><span>判定标准（注入指令）</span><textarea v-model="editing.criteria" class="input" rows="2"></textarea></label>
        <label class="field">
          <span>问题定义（JSON：options / levels）</span>
          <textarea v-model="questionJSON" class="input mono" rows="5" data-testid="cat-question"></textarea>
        </label>
        <label class="field">
          <span>回填映射（JSON；留空表示无，缺失会被校验拒绝）</span>
          <textarea v-model="backfillJSON" class="input mono" rows="6" data-testid="cat-backfill"></textarea>
        </label>

        <p v-if="jsonError" class="alert" role="alert">{{ jsonError }}</p>
        <p v-if="saveError" class="alert" role="alert">{{ saveError }}</p>
        <ul v-if="problems.length > 0" class="problems"><li v-for="(p, i) in problems" :key="i">{{ p }}</li></ul>

        <div class="editor__actions">
          <button class="btn" type="button" data-testid="cat-save" @click="save">保存</button>
          <button class="btn btn--small" type="button" @click="closeEditor">取消</button>
        </div>
      </div>
    </div>
  </section>

  <section class="card" data-testid="profiles-section">
    <div class="section-head">
      <h2>问题档案</h2>
      <button class="btn" type="button" data-testid="create-profile" @click="startCreateProfile">新建档案</button>
    </div>
    <table v-if="profiles.length > 0" class="table">
      <thead>
        <tr><th>协议</th><th>题号 / name</th><th>源类型</th><th>标准类型</th><th>安全值</th><th class="table__actions"><span class="sr-only">操作</span></th></tr>
      </thead>
      <tbody>
        <tr v-for="p in profiles" :key="`${p.protocol}/${p.question_id}/${p.kind}`" :data-testid="`profile-row-${p.question_id}`">
          <td>{{ p.protocol }}</td>
          <td><code>{{ p.question_id }}</code></td>
          <td>{{ p.source_type || '—' }}</td>
          <td>{{ p.kind }}</td>
          <td><code>{{ JSON.stringify(p.safe) }}</code></td>
          <td class="table__actions">
            <button class="btn btn--small" type="button" @click="startEditProfile(p)">编辑</button>
            <button class="btn btn--small btn--danger" type="button" @click="removeProfile(p)">删除</button>
          </td>
        </tr>
      </tbody>
    </table>
    <p v-else class="muted">尚无问题档案。</p>

    <div v-if="editingProfile" class="editor-backdrop" data-testid="profile-editor" @click.self="editingProfile = null">
      <div class="editor card">
        <h3>{{ isNewProfile ? '新建问题档案' : `编辑问题档案 ${editingProfile.question_id}` }}</h3>
        <div class="editor__grid">
          <label class="field"><span>协议</span>
            <select v-model="editingProfile.protocol" class="input">
              <option value="systemone">systemone</option>
              <option value="decisions">decisions</option>
            </select>
          </label>
          <label class="field"><span>题号 / name</span><input v-model="editingProfile.question_id" class="input" data-testid="profile-qid" /></label>
          <label class="field"><span>源类型（可空）</span><input v-model="editingProfile.source_type" class="input" placeholder="noul / predicate / choice / score" /></label>
          <label class="field"><span>标准类型</span>
            <select v-model="editingProfile.kind" class="input">
              <option value="binary">binary</option>
              <option value="categorical">categorical</option>
              <option value="ordinal">ordinal</option>
            </select>
          </label>
        </div>
        <label class="field">
          <span>安全值（JSON：probability / selected / level）</span>
          <textarea v-model="safeJSON" class="input mono" rows="3" data-testid="profile-safe"></textarea>
        </label>
        <p v-if="profileError" class="alert" role="alert">{{ profileError }}</p>
        <div class="editor__actions">
          <button class="btn" type="button" data-testid="profile-save" @click="saveProfile">保存</button>
          <button class="btn btn--small" type="button" @click="editingProfile = null">取消</button>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.section-head { display: flex; justify-content: space-between; align-items: center; }
.editor-backdrop { position: fixed; inset: 0; background: rgba(0,0,0,0.4); display: flex; align-items: center; justify-content: center; z-index: 30; }
.editor { width: min(40rem, 94vw); max-height: 90vh; overflow: auto; display: flex; flex-direction: column; gap: 0.6rem; }
.editor__grid { display: grid; grid-template-columns: 1fr 1fr; gap: 0.6rem; }
.editor__actions { display: flex; gap: 0.5rem; }
.mono { font-family: ui-monospace, monospace; font-size: 0.85em; }
.problems { color: var(--danger, #c0392b); font-size: 0.9em; padding-left: 1.2em; }
.field { display: flex; flex-direction: column; gap: 0.25rem; }
.field--inline { flex-direction: row; align-items: center; gap: 0.4rem; }
</style>
