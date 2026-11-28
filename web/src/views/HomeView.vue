<script setup lang="ts">
import { RouterLink } from 'vue-router'
import AppLayout from '../components/AppLayout.vue'
import { useSessionStore } from '../stores/session'

const session = useSessionStore()
</script>

<template>
  <AppLayout>
    <h1>DeLens / 决镜</h1>
    <p class="lead">决策 API 审计、成本控制与自定义风险分类网关。</p>
    <div class="card">
      <p>
        你好，<strong>{{ session.user?.display_name || session.user?.email }}</strong
        >。账号已获授权。控制台功能页面建设中。
      </p>
      <p v-if="session.user?.is_admin">
        你是管理员，可以在
        <RouterLink :to="{ name: 'users' }">用户管理</RouterLink>
        中授权或撤销其他用户。
      </p>
    </div>
  </AppLayout>
</template>