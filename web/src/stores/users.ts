// 用户管理 store（仅管理员可用）：列表与授权/撤销。
import { defineStore } from 'pinia'
import { authApi, type User } from '../api/auth'
import { errorMessage } from '../utils/errors'

/** 管理员对用户可执行的动作。 */
export type UserAction = 'grant' | 'revoke' | 'reset-password'

interface UsersState {
  users: User[]
  loading: boolean
  loadError: string
}

export const useUsersStore = defineStore('users', {
  state: (): UsersState => ({ users: [], loading: false, loadError: '' }),
  actions: {
    async load() {
      this.loading = true
      this.loadError = ''
      try {
        this.users = (await authApi.listUsers()).users
      } catch (err) {
        this.loadError = errorMessage(err)
      } finally {
        this.loading = false
      }
    },
    /** 授权或撤销；失败时抛出 ApiError，由调用方（对话框）展示。成功后用服务端返回的用户替换本地行。 */
    async apply(action: 'grant' | 'revoke', id: number): Promise<User> {
      const { user } = action === 'grant' ? await authApi.grantUser(id) : await authApi.revokeUser(id)
      const index = this.users.findIndex((u) => u.id === user.id)
      if (index >= 0) this.users.splice(index, 1, user)
      return user
    },
    /** 重置用户密码；失败时抛出 ApiError，由调用方（对话框）展示。 */
    async resetPassword(id: number, password: string) {
      await authApi.resetPassword(id, password)
    },
  },
})