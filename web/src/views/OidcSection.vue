<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { authApi, type OIDCInfo } from '../api/auth'
import { errorMessage } from '../utils/errors'

const info = ref<OIDCInfo | null>(null)
const loadError = ref('')
const notice = ref('')
const saveError = ref('')
const busy = ref(false)
const confirmClear = ref(false)

// 表单。client_secret 只写不读：留空表示沿用（仅当 issuer 与 client id 不变）。
const form = ref({
  issuer: '',
  client_id: '',
  client_secret: '',
  redirect_uri: '',
  tenant_constraint: '',
})

onMounted(load)

async function load() {
  loadError.value = ''
  try {
    const res = await authApi.oidcConfig()
    info.value = res.oidc
    form.value.issuer = res.oidc.issuer
    form.value.client_id = res.oidc.client_id
    form.value.redirect_uri = res.oidc.redirect_uri || defaultRedirectURI()
    form.value.tenant_constraint = res.oidc.tenant_constraint
    form.value.client_secret = ''
  } catch (err) {
    loadError.value = errorMessage(err)
    form.value.redirect_uri = defaultRedirectURI()
  }
}

function defaultRedirectURI() {
  return `${window.location.origin}/auth/callback`
}

async function save() {
  if (busy.value) return
  busy.value = true
  saveError.value = ''
  notice.value = ''
  try {
    await authApi.putOidc({
      issuer: form.value.issuer.trim(),
      client_id: form.value.client_id.trim(),
      client_secret: form.value.client_secret,
      redirect_uri: form.value.redirect_uri.trim(),
      tenant_constraint: form.value.tenant_constraint.trim(),
    })
    notice.value = 'OIDC 配置已保存并启用；原有的单点登录会话已失效（本地密码会话不受影响）。'
    await load()
  } catch (err) {
    saveError.value = errorMessage(err)
  } finally {
    busy.value = false
  }
}

async function clear() {
  if (busy.value) return
  busy.value = true
  saveError.value = ''
  notice.value = ''
  try {
    await authApi.deleteOidc()
    notice.value = 'OIDC 配置已清除，单点登录入口已关闭。'
    confirmClear.value = false
    await load()
  } catch (err) {
    saveError.value = errorMessage(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section class="card" data-testid="oidc-section">
    <h2>单点登录（OIDC）</h2>
    <p class="lead">
      OIDC 是可选的外部身份绑定。配置并启用后，登录页会出现"使用单点登录"入口；首次 OIDC 登录的用户处于待授权状态。
      client secret 只写不读：留空表示沿用现有 secret（仅当 issuer 与 client id 不变时有效）。
    </p>

    <p v-if="notice" class="notice" role="status">{{ notice }}</p>
    <p v-if="loadError" class="alert" role="alert">{{ loadError }}</p>
    <p v-if="info" class="muted" data-testid="oidc-status">
      当前状态：{{ info.state === 'active' ? '已启用' : '未配置' }}
      <span v-if="info.has_secret">；已保存 client secret</span>
    </p>

    <form class="oidc-form" data-testid="oidc-form" @submit.prevent="save">
      <label class="field">
        <span>Issuer（https://…）</span>
        <input v-model="form.issuer" class="input" type="text" placeholder="https://idp.example.com" data-testid="oidc-issuer" />
      </label>
      <label class="field">
        <span>Client ID</span>
        <input v-model="form.client_id" class="input" type="text" data-testid="oidc-client-id" />
      </label>
      <label class="field">
        <span>Client Secret（{{ info?.has_secret ? '已配置，输入以替换；留空沿用' : '未配置' }}）</span>
        <input v-model="form.client_secret" class="input" type="password" autocomplete="new-password" data-testid="oidc-secret" />
      </label>
      <label class="field">
        <span>Redirect URI</span>
        <input v-model="form.redirect_uri" class="input" type="text" data-testid="oidc-redirect" />
      </label>
      <label class="field">
        <span>租户/域约束（可空，如 email_domain=example.com）</span>
        <input v-model="form.tenant_constraint" class="input" type="text" data-testid="oidc-tenant" />
      </label>

      <p v-if="saveError" class="alert" role="alert">{{ saveError }}</p>

      <div class="oidc-actions">
        <button class="btn" type="submit" :disabled="busy" data-testid="oidc-save">{{ busy ? '保存中…' : '保存并启用' }}</button>
        <button v-if="info?.state === 'active' && !confirmClear" class="btn btn--small btn--danger" type="button" data-testid="oidc-clear" @click="confirmClear = true">
          清除配置
        </button>
        <template v-if="confirmClear">
          <span class="muted">确认清除？单点登录将关闭。</span>
          <button class="btn btn--small btn--danger" type="button" :disabled="busy" data-testid="oidc-clear-confirm" @click="clear">确认清除</button>
          <button class="btn btn--small" type="button" @click="confirmClear = false">取消</button>
        </template>
      </div>
    </form>
  </section>
</template>

<style scoped>
.oidc-form {
  display: flex;
  flex-direction: column;
  gap: 0.6rem;
  margin-top: 0.75rem;
}
.oidc-actions {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  flex-wrap: wrap;
}
.field {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
}
</style>
