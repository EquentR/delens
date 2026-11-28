<script setup lang="ts">
import { useRouter } from 'vue-router'
import { useSessionStore } from '../stores/session'

// 守卫无法确认初始化状态或登录态时（服务不可用等）进入此页。
const session = useSessionStore()
const router = useRouter()

async function retry() {
  session.reset()
  await router.replace('/')
}
</script>

<template>
  <main class="page page--narrow page--center">
    <div class="card">
      <h1>暂时无法使用</h1>
      <p class="alert" role="alert">{{ session.loadError || '无法连接到服务，请稍后重试。' }}</p>
      <button class="btn btn--primary" type="button" data-testid="retry-button" @click="retry">重试</button>
    </div>
  </main>
</template>