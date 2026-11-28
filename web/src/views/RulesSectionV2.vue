<script setup lang="ts">
import { ElMessage, ElMessageBox } from 'element-plus'
import { onMounted, ref, computed } from 'vue'
import { configApi, type Rule } from '../api/config'
import { errorMessage } from '../utils/errors'

const rules = ref<Rule[]>([])
const search = ref('')
const editing = ref<Rule | null>(null)
const isNew = ref(false)

// 表格列显隐
const visibleColumns = ref({
  id: true,
  kind: true,
  pattern: true,
  category: true,
  priority: true,
  enabled: true,
})

const KIND_LABEL: Record<Rule['kind'], string> = {
  allow: '白名单',
  keyword: '关键词',
  regex: '正则',
}

onMounted(load)

async function load() {
  try {
    const res = await configApi.listRules()
    rules.value = res.rules
  } catch (err) {
    ElMessage.error(errorMessage(err))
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
  editing.value = blank()
  isNew.value = true
}

function startEdit(rule: Rule) {
  editing.value = { ...rule }
  isNew.value = false
}

function closeEditor() {
  editing.value = null
}

async function save() {
  const r = editing.value
  if (!r) return

  if (!r.id?.trim()) {
    ElMessage.error('ID 不能为空')
    return
  }

  try {
    await configApi.putRule(r)
    ElMessage.success(`已保存规则 ${r.id}`)
    editing.value = null
    await load()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

async function remove(rule: Rule) {
  try {
    await ElMessageBox.confirm(`确认删除规则 ${rule.id}?`, '删除确认', {
      confirmButtonText: '删除',
      cancelButtonText: '取消',
      type: 'warning',
    })
    await configApi.deleteRule(rule.id)
    ElMessage.success(`已删除规则 ${rule.id}`)
    await load()
  } catch (err) {
    if (err instanceof Error && err.message === 'cancel') return
    ElMessage.error(errorMessage(err))
  }
}

async function toggle(rule: Rule) {
  try {
    await configApi.putRule({ ...rule, enabled: !rule.enabled })
    ElMessage.success(`已${!rule.enabled ? '启用' : '停用'}规则 ${rule.id}`)
    await load()
  } catch (err) {
    ElMessage.error(errorMessage(err))
  }
}

// 表格列配置
const columns = computed(() => [
  { key: 'id', label: 'ID' },
  { key: 'kind', label: '类型' },
  { key: 'pattern', label: '模式' },
  { key: 'category', label: '分类' },
  { key: 'priority', label: '优先级' },
  { key: 'enabled', label: '状态' },
])
</script>

<template>
  <section class="card" data-testid="rules-section">
    <div class="section-head">
      <h2>规则</h2>
      <div class="section-head__actions">
        <input v-model="search" class="input" type="search" placeholder="搜索 id / 内容 / 分类" aria-label="搜索规则" />
        <button class="btn btn--primary" type="button" @click="startCreate">+ 新建规则</button>
      </div>
    </div>

    <!-- 列显隐开关 -->
    <details class="column-toggle">
      <summary>列显隐</summary>
      <div class="column-toggle__content">
        <label v-for="col in columns" :key="col.key" class="checkbox-label">
          <input v-model="visibleColumns[col.key]" type="checkbox" />
          <span>{{ col.label }}</span>
        </label>
      </div>
    </details>

    <table v-if="filtered().length > 0" class="table">
      <thead>
        <tr>
          <th v-if="visibleColumns.id">ID<span class="required">*</span></th>
          <th v-if="visibleColumns.kind">类型</th>
          <th v-if="visibleColumns.pattern">模式</th>
          <th v-if="visibleColumns.category">分类</th>
          <th v-if="visibleColumns.priority">优先级</th>
          <th v-if="visibleColumns.enabled">状态</th>
          <th class="table__actions"><span class="sr-only">操作</span></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="r in filtered()" :key="r.id" :data-testid="`rule-row-${r.id}`">
          <td v-if="visibleColumns.id"><code>{{ r.id }}</code></td>
          <td v-if="visibleColumns.kind">{{ KIND_LABEL[r.kind] }}</td>
          <td v-if="visibleColumns.pattern" class="pattern-cell"><code>{{ r.pattern }}</code></td>
          <td v-if="visibleColumns.category">{{ r.category_code || '—' }}</td>
          <td v-if="visibleColumns.priority">{{ r.priority }}</td>
          <td v-if="visibleColumns.enabled">
            <button
              class="badge badge--clickable"
              :class="r.enabled ? 'badge--active' : 'badge--revoked'"
              type="button"
              @click="toggle(r)"
            >
              {{ r.enabled ? '启用' : '停用' }}
            </button>
          </td>
          <td class="table__actions">
            <button class="btn btn--small" type="button" @click="startEdit(r)">编辑</button>
            <button class="btn btn--small btn--danger" type="button" @click="remove(r)">删除</button>
          </td>
        </tr>
      </tbody>
    </table>
    <p v-else class="muted">暂无匹配的规则。</p>

    <!-- 规则编辑对话框 -->
    <el-dialog v-model="editing" :title="isNew ? '新建规则' : `编辑规则 ${editing?.id}`" width="600px">
      <div class="form" v-if="editing">
        <label class="field">
          <span class="label-text">ID（唯一，字母数字与 - _）<span class="required">*</span></span>
          <input v-model="editing.id" class="input" type="text" :disabled="!isNew" placeholder="如：rule_001" />
        </label>
        <label class="field">
          <span class="label-text">类型<span class="required">*</span></span>
          <select v-model="editing.kind" class="input">
            <option value="keyword">关键词</option>
            <option value="regex">正则</option>
            <option value="allow">白名单</option>
          </select>
        </label>
        <label class="field">
          <span class="label-text">模式<span class="required">*</span></span>
          <textarea v-model="editing.pattern" class="input" rows="3" placeholder="输入关键词或正则表达式"></textarea>
        </label>
        <label class="field">
          <span class="label-text">关联分类 code</span>
          <input v-model="editing.category_code" class="input" type="text" placeholder="可选，如：fraud" />
        </label>
        <label class="field">
          <span class="label-text">优先级</span>
          <input v-model.number="editing.priority" class="input" type="number" placeholder="越大越优先" />
        </label>
        <label class="field field--inline">
          <input v-model="editing.enabled" type="checkbox" />
          <span>启用此规则</span>
        </label>
      </div>

      <template #footer>
        <button class="btn" @click="closeEditor">取消</button>
        <button class="btn btn--primary" @click="save">保存</button>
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

.section-head__actions {
  display: flex;
  gap: 10px;
  flex-wrap: wrap;
}

.section-head__actions .input {
  min-width: 200px;
}

.column-toggle {
  margin-bottom: 16px;
  padding: 8px 12px;
  background: #f9fafb;
  border: 1px solid var(--c-border);
  border-radius: 6px;
  cursor: pointer;
  user-select: none;
}

.column-toggle summary {
  font-weight: 500;
  color: var(--c-muted);
  font-size: 0.9rem;
}

.column-toggle__content {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(100px, 1fr));
  gap: 8px;
  padding-top: 10px;
  padding-bottom: 4px;
}

.checkbox-label {
  display: flex;
  align-items: center;
  gap: 6px;
  cursor: pointer;
  font-size: 0.9rem;
}

.checkbox-label input {
  cursor: pointer;
}

.pattern-cell {
  max-width: 300px;
  word-break: break-all;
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

.label-text {
  display: block;
  font-weight: 600;
  font-size: 0.9375rem;
  margin-bottom: 6px;
  color: var(--c-text);
}

.badge--clickable {
  cursor: pointer;
  border: none;
  padding: 4px 10px;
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
