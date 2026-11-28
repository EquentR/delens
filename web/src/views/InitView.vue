<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ApiError } from '../api/client'
import { useInitStore } from '../stores/init'
import { useSessionStore } from '../stores/session'
import { errorMessage } from '../utils/errors'
import { redirectTo } from '../utils/navigation'
import { isHttpUrl, validateRequired, validateTenantConstraint, validateUrl } from '../utils/validators'

const router = useRouter()
const session = useSessionStore()
const init = useInitStore()

// 表单只存在于组件内存中：secret 与令牌不进入 store、URL 或 Web Storage。
const form = reactive({
  issuer: '',
  client_id: '',
  client_secret: '',
  redirect_uri: `${window.location.origin}/auth/callback`,
  tenant_constraint: '',
  init_token: '',
})

type Field = keyof typeof form
const fieldErrors = reactive<Partial<Record<Field, string>>>({})
const serverError = ref('')
const submitting = ref(false)
const verifying = ref(false)

// 已提交配置（本次提交成功或页面重新进入时服务端已是该阶段）后展示验证步骤。
const configured = computed(() => session.initState === 'configured_unverified')

// 令牌离开页面前清空，不在内存中长期保留。
onBeforeUnmount(() => {
  form.init_token = ''
  form.client_secret = ''
})

function clearErrors() {
  for (const key of Object.keys(fieldErrors)) delete fieldErrors[key as Field]
  serverError.value = ''
}

function validateForm(): boolean {
  clearErrors()
  const checks: Array<[Field, string]> = [
    ['issuer', validateUrl(form.issuer, 'Issuer')],
    ['client_id', validateRequired(form.client_id, 'Client ID')],
    ['client_secret', validateRequired(form.client_secret, 'Client Secret')],
    ['redirect_uri', validateUrl(form.redirect_uri, 'Redirect URI')],
    ['tenant_constraint', validateTenantConstraint(form.tenant_constraint)],
    ['init_token', validateRequired(form.init_token, '初始化令牌')],
  ]
  for (const [field, message] of checks) if (message) fieldErrors[field] = message
  return Object.keys(fieldErrors).length === 0
}

// 服务端返回 404 说明初始化已被他人完成：刷新状态，由守卫重定向。
async function handleFailure(err: unknown) {
  if (err instanceof ApiError && err.status === 404) {
    await session.refreshInitState()
    await router.replace({ name: 'home' })
    return
  }
  serverError.value = errorMessage(err)
}

async function onSubmit() {
  if (submitting.value || !validateForm()) return
  const payload = {
    issuer: form.issuer.trim(),
    client_id: form.client_id.trim(),
    client_secret: form.client_secret,
    redirect_uri: form.redirect_uri.trim(),
    tenant_constraint: form.tenant_constraint.trim(),
  }
  // 提交后立即清空 secret：之后无论成功、失败都不再回显，需要重试时由用户重新输入。
  form.client_secret = ''
  submitting.value = true
  try {
    await init.submit(payload, form.init_token)
  } catch (err) {
    await handleFailure(err)
  } finally {
    submitting.value = false
  }
}

async function onVerify() {
  if (verifying.value) return
  clearErrors()
  const tokenError = validateRequired(form.init_token, '初始化令牌')
  if (tokenError) {
    fieldErrors.init_token = tokenError
    return
  }
  verifying.value = true
  try {
    const url = await init.startVerification(form.init_token)
    if (!isHttpUrl(url)) {
      serverError.value = '服务端返回的授权地址无效，已取消跳转'
      return
    }
    redirectTo(url)
  } catch (err) {
    await handleFailure(err)
  } finally {
    verifying.value = false
  }
}
</script>

<template>
  <main class="page page--narrow">
    <h1>DeLens 初始化</h1>
    <p class="lead">
      首次部署需要配置 OIDC 身份提供方。请填写下列信息，初始化令牌见服务启动日志。
      完成配置并通过一次验证登录后，该页面将关闭，验证者成为首个管理员。
    </p>

    <p v-if="serverError" class="alert" role="alert">{{ serverError }}</p>

    <form class="card form" novalidate autocomplete="off" @submit.prevent="onSubmit">
      <div class="field">
        <label for="issuer">Issuer（签发方地址）</label>
        <input id="issuer" v-model="form.issuer" name="issuer" type="url" placeholder="https://idp.example.com" />
        <p v-if="fieldErrors.issuer" class="field__error" data-error-for="issuer">{{ fieldErrors.issuer }}</p>
      </div>

      <div class="field">
        <label for="client_id">Client ID</label>
        <input id="client_id" v-model="form.client_id" name="client_id" type="text" autocomplete="off" />
        <p v-if="fieldErrors.client_id" class="field__error" data-error-for="client_id">{{ fieldErrors.client_id }}</p>
      </div>

      <div class="field">
        <label for="client_secret">Client Secret</label>
        <input
          id="client_secret"
          v-model="form.client_secret"
          name="client_secret"
          type="password"
          autocomplete="off"
        />
        <p class="field__hint">只写不读：提交后立即清空，不会再次显示；重新提交时需重新输入。</p>
        <p v-if="fieldErrors.client_secret" class="field__error" data-error-for="client_secret">
          {{ fieldErrors.client_secret }}
        </p>
      </div>

      <div class="field">
        <label for="redirect_uri">Redirect URI（回调地址）</label>
        <input id="redirect_uri" v-model="form.redirect_uri" name="redirect_uri" type="url" />
        <p class="field__hint">需与在身份提供方登记的回调地址完全一致。</p>
        <p v-if="fieldErrors.redirect_uri" class="field__error" data-error-for="redirect_uri">
          {{ fieldErrors.redirect_uri }}
        </p>
      </div>

      <div class="field">
        <label for="tenant_constraint">租户/域约束（可选）</label>
        <input
          id="tenant_constraint"
          v-model="form.tenant_constraint"
          name="tenant_constraint"
          type="text"
          placeholder="email_domain=example.com"
        />
        <p class="field__hint">格式为“名称=值1|值2”，多个条件以逗号分隔；留空表示不限制。</p>
        <p v-if="fieldErrors.tenant_constraint" class="field__error" data-error-for="tenant_constraint">
          {{ fieldErrors.tenant_constraint }}
        </p>
      </div>

      <div class="field">
        <label for="init_token">初始化令牌</label>
        <input id="init_token" v-model="form.init_token" name="init_token" type="password" autocomplete="off" />
        <p class="field__hint">首次启动时打印在服务日志中；遗失时重启服务可重新签发。</p>
        <p v-if="fieldErrors.init_token" class="field__error" data-error-for="init_token">
          {{ fieldErrors.init_token }}
        </p>
      </div>

      <button class="btn btn--primary" type="submit" :disabled="submitting">
        {{ submitting ? '提交中…' : configured ? '重新提交配置' : '提交配置' }}
      </button>
    </form>

    <section v-if="configured" class="card verify" data-testid="verify-panel">
      <h2>验证登录</h2>
      <p>
        配置已提交并通过 discovery 校验。请使用将成为首个管理员的账号完成一次验证登录；
        验证通过后初始化完成，初始化入口关闭。
      </p>
      <button class="btn btn--primary" type="button" data-testid="verify-button" :disabled="verifying" @click="onVerify">
        {{ verifying ? '正在跳转…' : '开始验证登录' }}
      </button>
      <p class="field__hint">
        验证完成后浏览器会停在回调地址并显示一段 JSON，属正常现象，请手动打开站点首页继续。
      </p>
    </section>
  </main>
</template>