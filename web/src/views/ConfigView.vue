<script setup lang="ts">
import AppLayout from '../components/AppLayout.vue'
import RulesSection from './RulesSection.vue'
import CategoriesSection from './CategoriesSectionV2.vue'
import TransferSection from './TransferSection.vue'
</script>

<template>
  <AppLayout>
    <h1>配置</h1>
    <p class="lead">管理规则、自定义分类、问题档案与配置导入导出。保存后由热更新生效，生效状态见下方卡片。</p>
    <TransferSection />
    <RulesSection />
    <CategoriesSection />
  </AppLayout>
</template>
