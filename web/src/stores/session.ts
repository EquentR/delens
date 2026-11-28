// 会话与初始化状态 store：路由守卫的唯一数据来源。
// 只在内存中保存状态；会话令牌由浏览器的 HttpOnly Cookie 管理，前端读不到也不存储。
import { defineStore } from 'pinia'
import { ApiError } from '../api/client'
import { authApi, type InitStatus, type User } from '../api/auth'

interface SessionState {
  /** GET /api/init/status 的完整响应；null 表示尚未查询。 */
  init: InitStatus | null
  user: User | null
  /** 守卫查询后端失败时的中文提示；非空时守卫进入错误页。 */
  loadError: string | null
}

function messageOf(err: unknown): string {
  return err instanceof ApiError ? err.message : '发生未知错误，请稍后重试'
}

export const useSessionStore = defineStore('session', {
  state: (): SessionState => ({ init: null, user: null, loadError: null }),
  getters: {
    /** 是否已有任何用户（首个管理员是否已注册）。 */
    hasUsers: (s) => s.init?.has_users ?? false,
    /** OIDC 登录入口是否可用（配置处于 active）。 */
    oidcActive: (s) => s.init?.state === 'active',
  },
  actions: {
    /** 读取初始化状态。已有用户后 has_users 不会再变回 false，可以直接复用缓存。 */
    async ensureInitState() {
      if (this.init?.has_users) return
      await this.refreshInitState()
    },
    async refreshInitState() {
      try {
        this.init = await authApi.initStatus()
        this.loadError = null
      } catch (err) {
        this.loadError = messageOf(err)
      }
    },
    /** 查询当前登录用户：401 表示未登录（user 置空），其他失败记为 loadError。 */
    async loadMe() {
      try {
        this.user = (await authApi.me()).user
        this.loadError = null
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          this.user = null
          this.loadError = null
          return
        }
        this.loadError = messageOf(err)
      }
    },
    /** 本地登录成功后同步用户状态。 */
    async login(username: string, password: string) {
      this.user = (await authApi.login(username, password)).user
    },
    /** 登出：服务端销毁会话后清空本地状态。 */
    async logout() {
      await authApi.logout()
      this.user = null
    },
    /** 清空缓存，下一次导航重新向后端确认。 */
    reset() {
      this.init = null
      this.user = null
      this.loadError = null
    },
  },
})
