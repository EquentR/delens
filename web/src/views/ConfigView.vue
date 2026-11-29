<script setup lang="ts">
import AppLayout from '../components/AppLayout.vue'
import RulesSection from './RulesSection.vue'
import CategoriesSection from './CategoriesSectionV2.vue'
import TransferSection from './TransferSection.vue'

// 配置页按二级菜单拆成四个子页：导入导出（含生效状态）、规则、分类、问题档案。
type Section = 'transfer' | 'rules' | 'categories' | 'profiles'
withDefaults(defineProps<{ section?: Section }>(), { section: 'transfer' })

const TITLES: Record<Section, string> = {
  transfer: '配置导入导出',
  rules: '规则',
  categories: '自定义分类',
  profiles: '问题档案',
}
</script>

<template>
  <AppLayout>
    <h1>{{ TITLES[section] }}</h1>
    <p class="lead">保存后由热更新生效，生效状态见“配置导入导出”页。</p>
    <TransferSection v-if="section === 'transfer'" />
    <RulesSection v-else-if="section === 'rules'" />
    <CategoriesSection v-else :part="section" />
  </AppLayout>
</template>