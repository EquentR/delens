import { createRouter, createWebHistory } from 'vue-router'
import HomeView from '../views/HomeView.vue'

// 路由使用 history 模式；Go 服务对非 API 路径做了 SPA 回退到 index.html。
export const routes = [{ path: '/', name: 'home', component: HomeView }]

export const router = createRouter({
  history: createWebHistory(),
  routes,
})
