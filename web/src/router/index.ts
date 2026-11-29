import { createRouter, createWebHistory, type RouteRecordRaw, type RouterHistory } from 'vue-router'
import { installGuard } from './guard'
import ErrorView from '../views/ErrorView.vue'
import HomeView from '../views/HomeView.vue'
import InitView from '../views/InitView.vue'
import LoginView from '../views/LoginView.vue'
import PendingView from '../views/PendingView.vue'
import AccessView from '../views/AccessView.vue'
import AuditView from '../views/AuditView.vue'
import ConfigView from '../views/ConfigView.vue'
import UsersView from '../views/UsersView.vue'

// 路由使用 history 模式；Go 服务对非 API 路径做了 SPA 回退到 index.html。
// meta.access 由 guard.ts 解释；meta.section 对应侧边导航分组（MC-01 骨架，MC-02~MC-04 充实）。
export const routes: RouteRecordRaw[] = [
  { path: '/', name: 'home', component: HomeView, meta: { access: 'user', section: 'overview' } },
  { path: '/init', name: 'init', component: InitView, meta: { access: 'init' } },
  { path: '/login', name: 'login', component: LoginView, meta: { access: 'guest' } },
  { path: '/pending', name: 'pending', component: PendingView, meta: { access: 'pending' } },
  { path: '/users', name: 'users', component: UsersView, meta: { access: 'admin', section: 'system' } },
  {
    path: '/config',
    name: 'config',
    component: ConfigView,
    props: { section: 'transfer' },
    meta: { access: 'admin', section: 'config', title: '配置导入导出' },
  },
  {
    path: '/config/rules',
    name: 'config-rules',
    component: ConfigView,
    props: { section: 'rules' },
    meta: { access: 'admin', section: 'config', title: '规则' },
  },
  {
    path: '/config/categories',
    name: 'config-categories',
    component: ConfigView,
    props: { section: 'categories' },
    meta: { access: 'admin', section: 'config', title: '分类' },
  },
  {
    path: '/config/profiles',
    name: 'config-profiles',
    component: ConfigView,
    props: { section: 'profiles' },
    meta: { access: 'admin', section: 'config', title: '问题档案' },
  },
  {
    path: '/access',
    name: 'access',
    component: AccessView,
    meta: { access: 'admin', section: 'access', title: '接入' },
  },
  {
    path: '/audit',
    name: 'audit',
    component: AuditView,
    meta: { access: 'admin', section: 'audit', title: '审计' },
  },
  { path: '/error', name: 'error', component: ErrorView, meta: { access: 'any' } },
]

/** 创建带守卫的路由器；测试可传入内存 history。 */
export function createAppRouter(history: RouterHistory = createWebHistory()) {
  const router = createRouter({ history, routes })
  installGuard(router)
  return router
}

export const router = createAppRouter()
