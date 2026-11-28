// 初始化流程 store：提交 OIDC 配置与发起验证登录。
// client secret 与初始化令牌只作为参数经过本 store，不保存在任何状态里，也不写入 Web Storage。
import { defineStore } from 'pinia'
import { authApi, type InitOidcPayload } from '../api/auth'
import { useSessionStore } from './session'

export const useInitStore = defineStore('init', {
  actions: {
    /** 提交配置；成功后把阶段同步到会话 store（configured_unverified）。 */
    async submit(payload: InitOidcPayload, token: string) {
      const { state } = await authApi.submitInit(payload, token)
      useSessionStore().initState = state
    },
    /** 请求验证登录的授权地址（浏览器随后整页跳转到身份提供方）。 */
    async startVerification(token: string): Promise<string> {
      return (await authApi.startVerification(token)).authorization_url
    },
  },
})