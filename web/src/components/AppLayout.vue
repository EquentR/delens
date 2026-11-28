<script setup lang="ts">
import { Menu, MenuButton, MenuItem, MenuItems } from '@headlessui/vue'
import { ref } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { useSessionStore } from '../stores/session'
import { errorMessage } from '../utils/errors'

// 已登录页面的外框：顶栏（品牌、导航、用户菜单）与内容区。
const session = useSessionStore()
const router = useRouter()
const error = ref('')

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
      <nav v-if="session.user?.status === 'active'" class="topbar__nav" aria-label="主导航">
        <RouterLink :to="{ name: 'home' }">首页</RouterLink>
        <RouterLink v-if="session.user.is_admin" :to="{ name: 'users' }">用户管理</RouterLink>
      </nav>
      <Menu v-if="session.user" as="div" class="menu topbar__user">
        <MenuButton class="btn btn--small" data-testid="user-menu-button">
          {{ session.user.display_name || session.user.email }} ▾
        </MenuButton>
        <MenuItems class="menu__items menu__items--right">
          <MenuItem v-slot="{ active }" @click="logout">
            <button type="button" class="menu__item" :class="{ 'menu__item--active': active }">退出登录</button>
          </MenuItem>
        </MenuItems>
      </Menu>
    </div>
  </header>
  <main class="page">
    <p v-if="error" class="alert" role="alert">{{ error }}</p>
    <slot />
  </main>
</template>