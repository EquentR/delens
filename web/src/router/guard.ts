// 路由守卫：依据 /api/init/status 与 /api/me 决定页面可达性（TASK-21 验收）。
import type { RouteLocationRaw, Router } from 'vue-router'
import { useSessionStore } from '../stores/session'

/**
 * 页面访问级别（route.meta.access）：
 * - init：仅未完成初始化时可访问；
 * - guest：仅未登录者（登录页）；
 * - pending：仅待授权用户；
 * - user：已授权用户；
 * - admin：已授权的管理员；
 * - any：不受限（错误页）。
 */
export type Access = 'init' | 'guest' | 'pending' | 'user' | 'admin' | 'any'

declare module 'vue-router' {
  interface RouteMeta {
    access?: Access
  }
}

export function installGuard(router: Router) {
  router.beforeEach(async (to): Promise<boolean | RouteLocationRaw> => {
    const access = to.meta.access ?? 'any'
    if (access === 'any') return true

    const session = useSessionStore()
    await session.ensureInitState()
    if (session.loadError) return { name: 'error' }

    // 未完成初始化：只开放 /init，且不查询登录态。
    if (session.initState !== 'active') {
      return access === 'init' ? true : { name: 'init' }
    }
    if (access === 'init') return { name: 'home' }

    await session.loadMe()
    if (session.loadError) return { name: 'error' }

    const user = session.user
    // 已撤销用户的会话在服务端已失效，这里兜底视同未登录。
    if (!user || user.status === 'revoked') {
      return access === 'guest' ? true : { name: 'login' }
    }
    if (user.status === 'pending') {
      return access === 'pending' ? true : { name: 'pending' }
    }
    // 已授权：登录页、待授权页不再停留；非管理员不能进管理页。
    if (access === 'guest' || access === 'pending') return { name: 'home' }
    if (access === 'admin' && !user.is_admin) return { name: 'home' }
    return true
  })
}