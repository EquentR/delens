<script setup lang="ts">
import { Menu, MenuButton, MenuItem, MenuItems } from '@headlessui/vue'
import { computed, ref } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { useSessionStore } from '../stores/session'
import { errorMessage } from '../utils/errors'

// 已登录页面的外框：顶栏（品牌、用户菜单）、侧边导航骨架（总览/配置/接入/审计/系统）与内容区。
const session = useSessionStore()
const router = useRouter()
const route = useRoute()
const error = ref('')

// 侧边导航：使用 el-menu（router 模式，index 即路由路径）；配置为带二级菜单的分组。
interface NavItem {
  index: string
  label: string
  admin: boolean
  children?: { index: string; label: string }[]
}

const navItems = computed<NavItem[]>(() => {
  const path = (name: string) => router.resolve({ name }).path
  const items: NavItem[] = [
    { index: path('home'), label: '总览', admin: false },
    {
      index: 'config',
      label: '配置',
      admin: true,
      children: [
        { index: path('config'), label: '配置导入导出' },
        { index: path('config-rules'), label: '规则' },
        { index: path('config-categories'), label: '分类' },
        { index: path('config-profiles'), label: '问题档案' },
      ],
    },
    { index: path('access'), label: '接入', admin: true },
    { index: path('audit'), label: '审计', admin: false },
    { index: path('users'), label: '系统', admin: true },
  ]
  const isAdmin = session.user?.is_admin === true
  return items.filter((item) => !item.admin || isAdmin)
})

const activeIndex = computed(() => route.path)
const openeds = computed(() => (route.path.startsWith('/config') ? ['config'] : []))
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
      <RouterLink class="topbar__brand" :to="{ name: 'home' }">
        <img class="topbar__logo" src="/favicon.svg" alt="" width="28" height="28" aria-hidden="true" />
        <span>DeLens / 决镜</span>
      </RouterLink>
      <div class="topbar__actions">
        <a
          class="topbar__github"
          href="https://github.com/EquentR/delens"
          target="_blank"
          rel="noopener noreferrer"
          aria-label="GitHub 仓库"
          title="GitHub 仓库"
          data-testid="github-repo-link"
        >
          <svg viewBox="0 0 24 24" width="20" height="20" fill="currentColor" aria-hidden="true">
            <path
              d="M12 1.27a11 11 0 0 0-3.48 21.46c.55.09.73-.24.73-.53v-1.85c-3.03.66-3.67-1.45-3.67-1.45-.5-1.26-1.21-1.6-1.21-1.6-.99-.68.07-.66.07-.66 1.09.08 1.67 1.12 1.67 1.12.97 1.66 2.54 1.18 3.16.9.1-.7.38-1.18.69-1.45-2.42-.27-4.96-1.21-4.96-5.38 0-1.19.42-2.16 1.12-2.92-.11-.28-.49-1.39.11-2.89 0 0 .92-.29 3 1.12a10.4 10.4 0 0 1 5.5 0c2.08-1.41 3-1.12 3-1.12.6 1.5.22 2.61.11 2.89.7.76 1.12 1.73 1.12 2.92 0 4.18-2.55 5.1-4.98 5.37.39.34.74 1.01.74 2.03v3.01c0 .29.19.63.74.52A11 11 0 0 0 12 1.27"
            />
          </svg>
        </a>
        <Menu v-if="session.user" as="div" class="menu">
          <MenuButton class="btn btn--small" data-testid="user-menu-button"> {{ displayName }} ▾ </MenuButton>
          <MenuItems class="menu__items menu__items--right">
            <MenuItem v-slot="{ active }" @click="logout">
              <button type="button" class="menu__item" :class="{ 'menu__item--active': active }">退出登录</button>
            </MenuItem>
          </MenuItems>
        </Menu>
      </div>
    </div>
  </header>
  <div class="shell">
    <nav v-if="session.user?.status === 'active'" class="sidenav" aria-label="主导航">
      <el-menu :default-active="activeIndex" :default-openeds="openeds" router class="sidenav__menu">
        <template v-for="item in navItems" :key="item.index">
          <el-sub-menu v-if="item.children" :index="item.index">
            <template #title>{{ item.label }}</template>
            <el-menu-item v-for="c in item.children" :key="c.index" :index="c.index">{{ c.label }}</el-menu-item>
          </el-sub-menu>
          <el-menu-item v-else :index="item.index">{{ item.label }}</el-menu-item>
        </template>
      </el-menu>
    </nav>
    <main class="page">
      <p v-if="error" class="alert" role="alert">{{ error }}</p>
      <slot />
    </main>
  </div>
</template>
