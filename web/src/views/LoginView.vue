<script setup lang="ts">
import { reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ApiError } from '../api/client'
import { authApi } from '../api/auth'
import { useSessionStore } from '../stores/session'
import { errorMessage } from '../utils/errors'
import { validatePassword, validateUsername } from '../utils/validators'

const router = useRouter()
const session = useSessionStore()

const form = reactive({ username: '', password: '' })
const fieldErrors = reactive<{ username?: string; password?: string }>({})
const serverError = ref('')
const submitting = ref(false)

function validate(): boolean {
  fieldErrors.username = validateUsername(form.username)
  fieldErrors.password = validatePassword(form.password)
  return !fieldErrors.username && !fieldErrors.password
}

async function onSubmit() {
  serverError.value = ''
  if (submitting.value || !validate()) return
  submitting.value = true
  const password = form.password
  // 提交后立即清空密码输入：无论成败都不再回显。
  form.password = ''
  try {
    const { user } = await authApi.login(form.username.trim(), password)
    session.user = user
    // 待授权用户由守卫送到 /pending；其余进首页。
    await router.replace({ name: user.status === 'pending' ? 'pending' : 'home' })
  } catch (err) {
    if (err instanceof ApiError && err.status === 403 && err.code === 'pending_authorization') {
      // 服务端对 pending 账号不签发会话，这里提示后停留（用户实际未登录）。
      serverError.value = err.message
    } else {
      serverError.value = errorMessage(err)
    }
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <main class="page page--narrow page--center">
    <div class="card login">
      <img class="login__logo" src="/favicon.svg" alt="" width="56" height="56" aria-hidden="true" />
      <h1>DeLens / 决镜</h1>
      <p class="lead">请使用本地账号登录管理控制台。</p>

      <p v-if="serverError" class="alert" role="alert">{{ serverError }}</p>

      <form class="form" novalidate autocomplete="off" @submit.prevent="onSubmit">
        <div class="field">
          <label for="username">用户名</label>
          <input id="username" v-model="form.username" name="username" type="text" autocomplete="username" />
          <p v-if="fieldErrors.username" class="field__error" data-error-for="username">{{ fieldErrors.username }}</p>
        </div>
        <div class="field">
          <label for="password">密码</label>
          <input
            id="password"
            v-model="form.password"
            name="password"
            type="password"
            autocomplete="current-password"
          />
          <p v-if="fieldErrors.password" class="field__error" data-error-for="password">{{ fieldErrors.password }}</p>
        </div>
        <button class="btn btn--primary btn--block" type="submit" data-testid="login-submit" :disabled="submitting">
          {{ submitting ? '登录中…' : '登录' }}
        </button>
      </form>

      <!-- OIDC 是可选登录方式：未配置或不可用时隐藏。整页跳转到后端 /auth/login。 -->
      <div v-if="session.oidcActive" class="login__oidc">
        <hr />
        <a class="btn btn--block" href="/auth/login" data-testid="oidc-login-link">使用单点登录（OIDC）登录</a>
      </div>
    </div>
  </main>
</template>
