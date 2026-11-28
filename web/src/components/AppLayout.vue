<script setup lang="ts">
import { Menu, MenuButton, MenuItem, MenuItems } from '@headlessui/vue'
import { computed, ref } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { useSessionStore } from '../stores/session'
import { errorMessage } from '../utils/errors'

// 已登录页面的外框：顶栏（品牌、用户菜单）、侧边导航骨架（总览/配置/接入/审计/系统）与内容区。
const session = useSessionStore()
const router = useRouter()
const error = ref('')

// 侧边导航骨架：配置/接入/审计页在 MC-02~MC-04 交付前展示"建设中"。
const navItems = computed(() => {
  const items = [
    { name: 'home', label: '总览', admin: false },
    { name: 'config', label: '配置', admin: true },
    { name: 'access', label: '接入', admin: true },
    { name: 'audit', label: '审计', admin: false },
    { name: 'users', label: '系统', admin: true },
  ]
  const isAdmin = session.user?.is_admin === true
  return items.filter((item) => !item.admin || isAdmin)
})

// 展示名：优先本地用户名，其次显示名与邮箱。
const displayName = computed(
  () => session.user?.username || session.user?.display_name || session.user?.email || '',
)

async function logout() {
  error.value = ''
  try {
    await session.logout()
    await router.replace({ name: 'login' })
  } catch (err) {
    error.value = errorMessage(err)
  }
}
</script>

<template>
  <header class="topbar">
    <div class="topbar__inner">
      <RouterLink class="topbar__brand" :to="{ name: 'home' }">DeLens / 决镜</RouterLink>
      <Menu v-if="session.user" as="div" class="menu topbar__user">
        <MenuButton class="btn btn--small" data-testid="user-menu-button"> {{ displayName }} ▾ </MenuButton>
        <MenuItems class="menu__items menu__items--right">
          <MenuItem v-slot="{ active }" @click="logout">
            <button type="button" class="menu__item" :class="{ 'menu__item--active': active }">退出登录</button>
          </MenuItem>
        </MenuItems>
      </Menu>
    </div>
  </header>
  <div class="shell">
    <nav v-if="session.user?.status === 'active'" class="sidenav" aria-label="主导航">
      <RouterLink v-for="item in navItems" :key="item.name" :to="{ name: item.name }" class="sidenav__link">
        {{ item.label }}
      </RouterLink>
    </nav>
    <main class="page">
      <p v-if="error" class="alert" role="alert">{{ error }}</p>
      <slot />
    </main>
  </div>
</template>
