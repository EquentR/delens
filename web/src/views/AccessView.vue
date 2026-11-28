<script setup lang="ts">
import { onMounted, ref } from 'vue'
import {
  accessApi,
  type ApiKeyMeta,
  type CreatedKey,
  type TestResult,
  type UpstreamView,
} from '../api/access'
import AppLayout from '../components/AppLayout.vue'
import { errorMessage } from '../utils/errors'

const keys = ref<ApiKeyMeta[]>([])
const upstreams = ref<UpstreamView[]>([])
const loadError = ref('')
const notice = ref('')

// 签发对话框与单次明文展示。
const creating = ref(false)
const newName = ref('')
const createError = ref('')
const issued = ref<CreatedKey | null>(null)
const copied = ref(false)

// 上游编辑状态：按协议保存表单。
const forms = ref<Record<string, { base_url: string; timeout_ms: number; default_model: string; credential: string; clear: boolean }>>({})
const saveError = ref<Record<string, string>>({})
const testing = ref<Record<string, boolean>>({})
const testResults = ref<Record<string, TestResult>>({})

const PROTOCOL_LABEL: Record<string, string> = {
  systemone: 'System One',
  decisions: 'Decisions',
}

onMounted(async () => {
  await Promise.all([loadKeys(), loadUpstreams()])
})

async function loadKeys() {
  try {
    const res = await accessApi.listKeys()
    keys.value = res.api_keys
  } catch (err) {
    loadError.value = errorMessage(err)
  }
}

async function loadUpstreams() {
  try {
    const res = await accessApi.listUpstreams()
    upstreams.value = res.upstreams
    for (const u of res.upstreams) {
      if (!forms.value[u.protocol]) {
        forms.value[u.protocol] = {
          base_url: u.base_url,
          timeout_ms: u.timeout_ms || 10000,
          default_model: u.default_model || '',
          credential: '',
          clear: false,
        }
      } else {
        forms.value[u.protocol].base_url = u.base_url
        forms.value[u.protocol].default_model = u.default_model || ''
      }
    }
  } catch (err) {
    loadError.value = errorMessage(err)
  }
}

async function submitCreate() {
  if (creating.value) return
  createError.value = ''
  creating.value = true
  try {
    issued.value = await accessApi.createKey(newName.value.trim())
    newName.value = ''
    await loadKeys()
  } catch (err) {
    createError.value = errorMessage(err)
  } finally {
    creating.value = false
  }
}

function closeIssued() {
  issued.value = null
  copied.value = false
}

async function copyIssued() {
  if (!issued.value) return
  try {
    await navigator.clipboard.writeText(issued.value.key)
    copied.value = true
  } catch {
    copied.value = false
  }
}

async function disable(key: ApiKeyMeta) {
  notice.value = ''
  try {
    await accessApi.disableKey(key.id)
    notice.value = `已禁用密钥「${key.name || key.id}」`
    await loadKeys()
  } catch (err) {
    notice.value = errorMessage(err)
  }
}

async function saveUpstream(protocol: string) {
  const f = forms.value[protocol]
  if (!f) return
  saveError.value[protocol] = ''
  notice.value = ''
  const body: { base_url: string; timeout_ms: number; default_model: string; credential?: string | null } = {
    base_url: f.base_url.trim(),
    timeout_ms: f.timeout_ms,
    default_model: f.default_model.trim(),
  }
  if (f.clear) {
    body.credential = ''
  } else if (f.credential !== '') {
    body.credential = f.credential
  }
  try {
    await accessApi.putUpstream(protocol, body)
    notice.value = `已保存 ${PROTOCOL_LABEL[protocol] ?? protocol} 上游配置`
    f.credential = ''
    f.clear = false
    await loadUpstreams()
  } catch (err) {
    saveError.value[protocol] = errorMessage(err)
  }
}

async function testUpstream(protocol: string) {
  testing.value[protocol] = true
  try {
    const res = await accessApi.testUpstream(protocol)
    testResults.value[protocol] = res.test
  } catch (err) {
    testResults.value[protocol] = { outcome: 'network_error', message: errorMessage(err) }
  } finally {
    testing.value[protocol] = false
  }
}

function formatTime(value: string | null) {
  return value ? new Date(value).toLocaleString('zh-CN') : '—'
}

function sourceLabel(u: UpstreamView) {
  if (u.source === 'env') return u.env_overridden ? '环境变量（覆盖数据库配置）' : '环境变量'
  if (u.source === 'db') return '数据库'
  return '未配置'
}

const OUTCOME_LABEL: Record<TestResult['outcome'], string> = {
  reachable: '可达',
  auth_rejected: '凭证被拒绝',
  http_error: '上游错误',
  network_error: '网络失败',
  not_configured: '未配置',
}
</script>

<template>
  <AppLayout>
    <h1>接入</h1>
    <p class="lead">管理调用方 API Key 与决策上游端点。密钥明文仅签发时展示一次；上游凭证只写不读。</p>

    <p v-if="notice" class="notice" role="status">{{ notice }}</p>
    <p v-if="loadError" class="alert" role="alert">{{ loadError }}</p>

    <section class="card">
      <h2>调用方 API Key</h2>
      <p class="muted">
        调用方请求决策入口时携带 <code>Authorization: Bearer dlns-…</code>。禁用立即生效；首版不提供轮换与过期。
      </p>

      <form class="key-form" data-testid="create-key-form" @submit.prevent="submitCreate">
        <input v-model="newName" class="input" type="text" maxlength="128" placeholder="密钥备注名称" aria-label="密钥名称" />
        <button class="btn" type="submit" :disabled="creating || newName.trim() === ''">
          {{ creating ? '签发中…' : '签发密钥' }}
        </button>
      </form>
      <p v-if="createError" class="alert" role="alert">{{ createError }}</p>

      <div v-if="issued" class="issued" data-testid="issued-key" role="status">
        <p><strong>密钥已签发，仅此一次显示，请立即复制保存：</strong></p>
        <div class="issued__row">
          <code class="issued__key">{{ issued.key }}</code>
          <button class="btn btn--small" type="button" @click="copyIssued">{{ copied ? '已复制' : '复制' }}</button>
        </div>
        <button class="btn btn--small" type="button" @click="closeIssued">我已保存，关闭</button>
      </div>

      <table v-if="keys.length > 0" class="table">
        <thead>
          <tr>
            <th>名称</th>
            <th>状态</th>
            <th>创建时间</th>
            <th>禁用时间</th>
            <th class="table__actions"><span class="sr-only">操作</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="k in keys" :key="k.id" :data-testid="`key-row-${k.id}`">
            <td>{{ k.name || '（未命名）' }}</td>
            <td>
              <span class="badge" :class="k.status === 'active' ? 'badge--active' : 'badge--revoked'">
                {{ k.status === 'active' ? '可用' : '已禁用' }}
              </span>
            </td>
            <td>{{ formatTime(k.created_at) }}</td>
            <td>{{ formatTime(k.disabled_at) }}</td>
            <td class="table__actions">
              <button
                v-if="k.status === 'active'"
                class="btn btn--small btn--danger"
                type="button"
                :data-testid="`disable-key-${k.id}`"
                @click="disable(k)"
              >
                禁用
              </button>
            </td>
          </tr>
        </tbody>
      </table>
      <p v-else class="muted">尚无密钥。</p>
    </section>

    <section v-for="u in upstreams" :key="u.protocol" class="card" :data-testid="`upstream-${u.protocol}`">
      <h2>{{ PROTOCOL_LABEL[u.protocol] ?? u.protocol }} 上游</h2>
      <p class="muted">
        来源：{{ sourceLabel(u) }}<span v-if="u.has_credential">；已配置凭证</span><span v-else>；未配置凭证</span>
      </p>
      <p v-if="u.env_overridden" class="alert" role="note">
        该协议的数据库配置当前被环境变量覆盖，界面修改不会生效；需移除环境变量并重启。
      </p>

      <form class="upstream-form" @submit.prevent="saveUpstream(u.protocol)">
        <label class="field">
          <span>上游地址</span>
          <input v-model="forms[u.protocol].base_url" class="input" type="text" placeholder="https://…" :disabled="u.env_overridden" />
        </label>
        <label class="field">
          <span>超时（毫秒）</span>
          <input v-model.number="forms[u.protocol].timeout_ms" class="input" type="number" min="0" max="120000" :disabled="u.env_overridden" />
        </label>
        <label class="field">
          <span>默认模型名（用于连接测试构造合法探测请求）</span>
          <input v-model="forms[u.protocol].default_model" class="input" type="text" placeholder="例如 jev-latest / gpt-6-luna" :disabled="u.env_overridden" data-testid="default-model" />
        </label>
        <label class="field">
          <span>凭证（留空保持不变；勾选清除则移除）</span>
          <input
            v-model="forms[u.protocol].credential"
            class="input"
            type="password"
            autocomplete="new-password"
            :placeholder="u.has_credential ? '已配置，输入以替换' : '未配置'"
            :disabled="u.env_overridden || forms[u.protocol].clear"
          />
        </label>
        <label class="field field--inline">
          <input v-model="forms[u.protocol].clear" type="checkbox" :disabled="u.env_overridden" />
          <span>清除凭证</span>
        </label>

        <div class="upstream-form__actions">
          <button class="btn" type="submit" :disabled="u.env_overridden">保存</button>
          <button class="btn btn--small" type="button" :disabled="testing[u.protocol]" @click="testUpstream(u.protocol)">
            {{ testing[u.protocol] ? '测试中…' : '连接测试' }}
          </button>
        </div>
      </form>

      <p v-if="saveError[u.protocol]" class="alert" role="alert">{{ saveError[u.protocol] }}</p>
      <p v-if="testResults[u.protocol]" class="notice" :data-testid="`test-result-${u.protocol}`" role="status">
        连接测试：{{ OUTCOME_LABEL[testResults[u.protocol].outcome] }}<span v-if="testResults[u.protocol].status">（HTTP {{ testResults[u.protocol].status }}）</span>
        — {{ testResults[u.protocol].message }}
      </p>
    </section>
  </AppLayout>
</template>

<style scoped>
.key-form {
  display: flex;
  gap: 0.5rem;
  margin: 0.75rem 0;
}
.issued {
  border: 1px solid var(--accent, #4a9);
  border-radius: 6px;
  padding: 0.75rem;
  margin: 0.75rem 0;
}
.issued__row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  margin: 0.5rem 0;
}
.issued__key {
  word-break: break-all;
  user-select: all;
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
</style>
