<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import AppLayout from '../components/AppLayout.vue'

// 占位页：MC-02~MC-04 将在此填充实际功能。
const route = useRoute()
const title = computed(() => (route.meta.title as string) ?? '页面')
</script>

<template>
  <AppLayout>
    <h1>{{ title }}</h1>
    <div class="card">
      <p class="muted">建设中，将在后续里程碑交付。</p>
    </div>
  </AppLayout>
</template>
