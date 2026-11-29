<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { configApi, type ConfigStatus } from '../api/config'
import { errorMessage } from '../utils/errors'

const status = ref<ConfigStatus | null>(null)
const importText = ref('')
const prune = ref(false)
const busy = ref(false)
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
    <h2>导入 / 导出</h2>
    <p class="muted">
      粘贴与 CLI <code>config import</code> 相同格式的 JSON。默认按键合并；勾选 prune 时只整体替换文件中出现的节。
      导出文件可再由 CLI 或本页导入。
    </p>
    <textarea v-model="importText" class="input mono" rows="10" placeholder='{"rules": [], "categories": [], "profiles": []}' data-testid="import-text"></textarea>
    <label class="field field--inline">
      <input v-model="prune" type="checkbox" data-testid="import-prune" />
      <span>prune：整体替换文件中出现的节（删除库中多余条目）</span>
    </label>
    <div class="transfer-actions">
      <button class="btn" type="button" :disabled="busy || importText.trim() === ''" data-testid="import-dryrun" @click="dryRun">
        {{ busy ? '处理中…' : '校验并预览' }}
      </button>
      <button class="btn" type="button" :disabled="busy || importText.trim() === ''" data-testid="import-apply" @click="apply">
        实际导入
      </button>
      <button class="btn btn--small" type="button" data-testid="export" @click="downloadExport">导出配置</button>
    </div>

    <p v-if="notice" class="notice" role="status">{{ notice }}</p>
    <p v-if="error" class="alert" role="alert">{{ error }}</p>
    <ul v-if="problems.length > 0" class="problems" data-testid="import-problems">
      <li v-for="(p, i) in problems" :key="i">{{ p }}</li>
    </ul>

    <table v-if="preview" class="table" data-testid="import-preview">
      <thead><tr><th>节</th><th>新增</th><th>更新或不变</th><th>删除</th></tr></thead>
      <tbody>
        <tr v-for="(d, section) in preview" :key="section">
          <td>{{ section }}</td><td>{{ d.added }}</td><td>{{ d.updated_or_same }}</td><td>{{ d.deleted }}</td>
        </tr>
      </tbody>
    </table>

    <table v-if="lastSummary" class="table" data-testid="import-summary">
      <thead><tr><th>节</th><th>新增或修改</th><th>删除</th></tr></thead>
      <tbody>
        <tr v-for="(d, section) in lastSummary" :key="section">
          <td>{{ section }}</td><td>{{ d.changed }}</td><td>{{ d.deleted }}</td>
        </tr>
      </tbody>
    </table>
  </section>
</template>

<style scoped>
.status-grid { display: flex; gap: 2rem; flex-wrap: wrap; margin: 0.5rem 0; }
.status-grid > div { display: flex; flex-direction: column; }
.mono { font-family: ui-monospace, monospace; font-size: 0.85em; width: 100%; }
.transfer-actions { display: flex; gap: 0.5rem; margin: 0.6rem 0; }
.problems { color: var(--c-danger, #c0392b); font-size: 0.9em; padding-left: 1.2em; }
.field--inline { display: flex; align-items: center; gap: 0.4rem; }
</style>
