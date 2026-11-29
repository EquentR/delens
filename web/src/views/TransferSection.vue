<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { configApi, type ConfigStatus } from '../api/config'
import { errorMessage } from '../utils/errors'

const status = ref<ConfigStatus | null>(null)
const importText = ref('')
const prune = ref(false)
const busy = ref(false)
const importVisible = ref(false)
const exportVisible = ref(false)
const notice = ref('')
const error = ref('')
const problems = ref<string[]>([])
const preview = ref<Record<string, { added: number; updated_or_same: number; deleted: number }> | null>(null)
const lastSummary = ref<Record<string, { changed: number; deleted: number }> | null>(null)

onMounted(loadStatus)

async function loadStatus() {
  try {
    status.value = await configApi.status()
  } catch (err) {
    error.value = errorMessage(err)
  }
}

function openImport() {
  error.value = ''
  notice.value = ''
  problems.value = []
  preview.value = null
  lastSummary.value = null
  importVisible.value = true
}

async function dryRun() {
  await run(true)
}

async function apply() {
  await run(false)
}

async function run(dry: boolean) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  notice.value = ''
  problems.value = []
  preview.value = null
  lastSummary.value = null
  try {
    const res = await configApi.importConfig(importText.value, { dryRun: dry, prune: prune.value })
    if (dry) {
      preview.value = res.preview ?? null
      notice.value = '校验通过（未写入）。预览如下：'
    } else {
      lastSummary.value = res.summary ?? null
      notice.value = `导入完成（配置版本 ${res.version}）`
      await loadStatus()
    }
  } catch (err) {
    const e = err as Error & { problems?: string[] }
    error.value = errorMessage(err)
    problems.value = e.problems ?? []
  } finally {
    busy.value = false
  }
}

function downloadExport() {
  // 直接打开导出端点（浏览器下载附件）。
  window.open('/api/config/export', '_blank')
  exportVisible.value = false
}
</script>

<template>
  <section class="card" data-testid="status-section">
    <h2>生效状态</h2>
    <p v-if="error" class="alert" role="alert">{{ error }}</p>
    <div v-if="status" class="status-grid">
      <div><span class="muted">已提交版本</span><strong data-testid="committed-version">{{ status.committed_version ?? '—' }}</strong></div>
      <div><span class="muted">本实例生效版本</span><strong data-testid="snapshot-version">{{ status.snapshot?.version ?? '—' }}</strong></div>
      <div><span class="muted">快照就绪</span><strong>{{ status.snapshot?.ready ? '是' : '否' }}</strong></div>
      <div v-if="status.counts">
        <span class="muted">条目</span>
        <strong>规则 {{ status.counts.rules }} · 分类 {{ status.counts.categories }} · 档案 {{ status.counts.profiles }}</strong>
      </div>
    </div>
    <p v-if="status?.snapshot?.warnings?.length" class="alert">{{ status.snapshot.warnings.join('；') }}</p>
    <button class="btn btn--small" type="button" @click="loadStatus">刷新</button>
  </section>

  <section class="card" data-testid="transfer-section">
    <div class="transfer-bar">
      <h2>配置导入 / 导出</h2>
      <div>
        <el-button type="primary" data-testid="open-import" @click="openImport">导入配置</el-button>
        <el-button data-testid="open-export" @click="exportVisible = true">导出配置</el-button>
      </div>
    </div>
  </section>

  <el-dialog v-model="importVisible" title="导入配置" width="680px" destroy-on-close>
    <p class="muted">
      粘贴与 CLI <code>config import</code> 相同格式的 JSON。默认按键合并；勾选 prune 时只整体替换文件中出现的节。
    </p>
    <el-form label-position="top" @submit.prevent>
      <el-form-item label="配置 JSON">
        <el-input v-model="importText" type="textarea" :rows="10" class="mono" placeholder='{"rules": [], "categories": [], "profiles": []}' data-testid="import-text" />
      </el-form-item>
      <el-form-item>
        <el-checkbox v-model="prune" data-testid="import-prune">prune：整体替换文件中出现的节（删除库中多余条目）</el-checkbox>
      </el-form-item>
    </el-form>

    <el-alert v-if="notice" :title="notice" type="success" show-icon :closable="false" role="status" />
    <el-alert v-if="error" :title="error" type="error" show-icon :closable="false" role="alert" />
    <ul v-if="problems.length > 0" class="problems" data-testid="import-problems">
      <li v-for="(p, i) in problems" :key="i">{{ p }}</li>
    </ul>

    <el-table v-if="preview" :data="Object.entries(preview).map(([section, d]) => ({ section, ...d }))" data-testid="import-preview" style="margin-top: 0.75rem">
      <el-table-column prop="section" label="节" />
      <el-table-column prop="added" label="新增" />
      <el-table-column prop="updated_or_same" label="更新或不变" />
      <el-table-column prop="deleted" label="删除" />
    </el-table>

    <el-table v-if="lastSummary" :data="Object.entries(lastSummary).map(([section, d]) => ({ section, ...d }))" data-testid="import-summary" style="margin-top: 0.75rem">
      <el-table-column prop="section" label="节" />
      <el-table-column prop="changed" label="新增或修改" />
      <el-table-column prop="deleted" label="删除" />
    </el-table>

    <template #footer>
      <el-button @click="importVisible = false">关闭</el-button>
      <el-button :disabled="busy || importText.trim() === ''" :loading="busy" data-testid="import-dryrun" @click="dryRun">校验并预览</el-button>
      <el-button type="primary" :disabled="busy || importText.trim() === ''" data-testid="import-apply" @click="apply">实际导入</el-button>
    </template>
  </el-dialog>

  <el-dialog v-model="exportVisible" title="导出配置" width="480px">
    <p class="muted">导出当前全部规则、分类与档案为 JSON 文件，可再由 CLI 或本页导入。</p>
    <template #footer>
      <el-button @click="exportVisible = false">取消</el-button>
      <el-button type="primary" data-testid="export" @click="downloadExport">下载</el-button>
    </template>
  </el-dialog></template>

<style scoped>
.status-grid { display: flex; gap: 2rem; flex-wrap: wrap; margin: 0.5rem 0; }
.status-grid > div { display: flex; flex-direction: column; }
.mono { font-family: ui-monospace, monospace; font-size: 0.85em; width: 100%; }
.transfer-bar { display: flex; justify-content: space-between; align-items: center; }
.transfer-bar h2 { margin: 0; }
.problems { color: var(--c-danger, #c0392b); font-size: 0.9em; padding-left: 1.2em; }
</style>

