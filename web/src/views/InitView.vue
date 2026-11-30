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

// 表单只存在于组件内存中：密码不进入 store、URL 或 Web Storage。
const form = reactive({ username: '', password: '', confirm: '' })
const fieldErrors = reactive<{ username?: string; password?: string; confirm?: string }>({})
const serverError = ref('')
const submitting = ref(false)

function validate(): boolean {
  fieldErrors.username = validateUsername(form.username)
  fieldErrors.password = validatePassword(form.password)
  fieldErrors.confirm = form.confirm !== form.password ? '两次输入的密码不一致' : ''
  return !fieldErrors.username && !fieldErrors.password && !fieldErrors.confirm
}

async function onSubmit() {
  serverError.value = ''
  if (submitting.value || !validate()) return
  submitting.value = true
  const password = form.password
  // 提交后立即清空密码输入。
  form.password = ''
  form.confirm = ''
  try {
    await authApi.register(form.username.trim(), password)
    // 注册成功：初始化入口已关闭，引导用户去登录。
    await session.refreshInitState()
    await router.replace({ name: 'login' })
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) {
      // 注册入口已被他人抢先关闭：刷新状态，由守卫重定向。
      await session.refreshInitState()
      await router.replace({ name: 'login' })
      return
    }
    serverError.value = errorMessage(err)
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <main class="page page--narrow">
    <div class="brand-heading">
      <img class="brand-heading__logo" src="/favicon.svg" alt="" width="40" height="40" aria-hidden="true" />
      <h1>DeLens 初始化</h1>
    </div>
    <p class="lead">
      首次部署需要注册首个本地管理员。请设置用户名与密码；注册完成后本页面将永久关闭。
      请确保在首次启动后立即完成注册，或经防火墙隔离未初始化的实例。
    </p>

    <p v-if="serverError" class="alert" role="alert">{{ serverError }}</p>

    <form class="card form" novalidate autocomplete="off" @submit.prevent="onSubmit">
      <div class="field">
        <label for="username">用户名</label>
        <input id="username" v-model="form.username" name="username" type="text" autocomplete="off" />
        <p class="field__hint">3–64 个字符，仅限字母、数字、点、下划线和连字符。</p>
        <p v-if="fieldErrors.username" class="field__error" data-error-for="username">{{ fieldErrors.username }}</p>
      </div>

      <div class="field">
        <label for="password">密码</label>
        <input id="password" v-model="form.password" name="password" type="password" autocomplete="new-password" />
        <p class="field__hint">至少 12 个字符。</p>
        <p v-if="fieldErrors.password" class="field__error" data-error-for="password">{{ fieldErrors.password }}</p>
      </div>

      <div class="field">
        <label for="confirm">确认密码</label>
        <input id="confirm" v-model="form.confirm" name="confirm" type="password" autocomplete="new-password" />
        <p v-if="fieldErrors.confirm" class="field__error" data-error-for="confirm">{{ fieldErrors.confirm }}</p>
      </div>

      <button class="btn btn--primary" type="submit" data-testid="register-submit" :disabled="submitting">
        {{ submitting ? '注册中…' : '注册首个管理员' }}
      </button>
    </form>
  </main>
</template>
