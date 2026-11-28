<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { configApi, type Rule } from '../api/config'
import { errorMessage } from '../utils/errors'

const rules = ref<Rule[]>([])
const search = ref('')
const loadError = ref('')
const notice = ref('')
const saveError = ref('')
const problems = ref<string[]>([])

// 编辑对话框：editing 非空即打开；id 为空表示新建。
const editing = ref<Rule | null>(null)
const isNew = ref(false)

const KIND_LABEL: Record<Rule['kind'], string> = {
  allow: '白名单',
  keyword: '关键词',
  regex: '正则',
}

onMounted(load)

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
  isNew.value = true
  saveError.value = ''
  problems.value = []
  editing.value = blank()
}

function startEdit(rule: Rule) {
  isNew.value = false
  saveError.value = ''
  problems.value = []
  editing.value = { ...rule }
}

function closeEditor() {
  editing.value = null
}

async function save() {
  const r = editing.value
  if (!r) return
  saveError.value = ''
  problems.value = []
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
  <section class="card" data-testid="rules-section">
    <div class="section-head">
      <h2>规则</h2>
      <div class="section-head__actions">
        <input v-model="search" class="input" type="search" placeholder="搜索 id / 内容 / 分类" aria-label="搜索规则" />
        <button class="btn" type="button" data-testid="create-rule" @click="startCreate">新建规则</button>
      </div>
    </div>

    <p v-if="notice" class="notice" role="status">{{ notice }}</p>
    <p v-if="loadError" class="alert" role="alert">{{ loadError }}</p>

    <table v-if="filtered().length > 0" class="table">
      <thead>
        <tr>
          <th>ID</th>
          <th>类型</th>
          <th>模式</th>
          <th>分类</th>
          <th>优先级</th>
          <th>状态</th>
          <th class="table__actions"><span class="sr-only">操作</span></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="r in filtered()" :key="r.id" :data-testid="`rule-row-${r.id}`">
          <td><code>{{ r.id }}</code></td>
          <td>{{ KIND_LABEL[r.kind] }}</td>
          <td class="pattern-cell"><code>{{ r.pattern }}</code></td>
          <td>{{ r.category_code || '—' }}</td>
          <td>{{ r.priority }}</td>
          <td>
            <button class="badge badge--clickable" :class="r.enabled ? 'badge--active' : 'badge--revoked'" type="button" @click="toggle(r)">
              {{ r.enabled ? '启用' : '停用' }}
            </button>
          </td>
          <td class="table__actions">
            <button class="btn btn--small" type="button" :data-testid="`edit-rule-${r.id}`" @click="startEdit(r)">编辑</button>
            <button class="btn btn--small btn--danger" type="button" :data-testid="`delete-rule-${r.id}`" @click="remove(r)">删除</button>
          </td>
        </tr>
      </tbody>
    </table>
    <p v-else class="muted">暂无匹配的规则。</p>

    <div v-if="editing" class="editor-backdrop" data-testid="rule-editor" @click.self="closeEditor">
      <div class="editor card">
        <h3>{{ isNew ? '新建规则' : `编辑规则 ${editing.id}` }}</h3>
        <label class="field">
          <span>ID（唯一，字母数字与 - _）</span>
          <input v-model="editing.id" class="input" type="text" :disabled="!isNew" data-testid="rule-id" />
        </label>
        <label class="field">
          <span>类型</span>
          <select v-model="editing.kind" class="input" data-testid="rule-kind">
            <option value="keyword">关键词</option>
            <option value="regex">正则</option>
            <option value="allow">白名单</option>
          </select>
        </label>
        <label class="field">
          <span>模式</span>
          <textarea v-model="editing.pattern" class="input" rows="2" data-testid="rule-pattern"></textarea>
        </label>
        <label class="field">
          <span>关联分类 code（可空）</span>
          <input v-model="editing.category_code" class="input" type="text" data-testid="rule-category" />
        </label>
        <label class="field">
          <span>优先级（越大越优先）</span>
          <input v-model.number="editing.priority" class="input" type="number" data-testid="rule-priority" />
        </label>
        <label class="field field--inline">
          <input v-model="editing.enabled" type="checkbox" data-testid="rule-enabled" />
          <span>启用</span>
        </label>

        <p v-if="saveError" class="alert" role="alert">{{ saveError }}</p>
        <ul v-if="problems.length > 0" class="problems" data-testid="rule-problems">
          <li v-for="(p, i) in problems" :key="i">{{ p }}</li>
        </ul>

        <div class="editor__actions">
          <button class="btn" type="button" data-testid="rule-save" @click="save">保存</button>
          <button class="btn btn--small" type="button" @click="closeEditor">取消</button>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.section-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 0.5rem;
  flex-wrap: wrap;
}
.section-head__actions {
  display: flex;
  gap: 0.5rem;
}
.pattern-cell {
  max-width: 22rem;
  overflow-wrap: anywhere;
}
.badge--clickable {
  cursor: pointer;
  border: none;
}
.editor-backdrop {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.4);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 30;
}
.editor {
  width: min(34rem, 92vw);
  max-height: 88vh;
  overflow: auto;
  display: flex;
  flex-direction: column;
  gap: 0.6rem;
}
.editor__actions {
  display: flex;
  gap: 0.5rem;
}
.problems {
  color: var(--danger, #c0392b);
  font-size: 0.9em;
  padding-left: 1.2em;
}
</style>
