<script setup lang="ts">
import AppLayout from '../components/AppLayout.vue'
</script>

<template>
  <AppLayout>
    <div class="card pending">
      <h1>等待管理员授权</h1>
      <p>你已通过身份验证，但账号尚未获得访问授权。请联系管理员授权后，刷新本页面继续。</p>
    </div>
  </AppLayout>
</template>