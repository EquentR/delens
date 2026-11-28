// 初始化、登录、会话与用户管理相关的后端接口（形状以 internal/auth 为准）。
import { api } from './client'

/** OIDC 初始化阶段（oidc_config 状态机）。 */
export type InitState = 'uninitialized' | 'configured_unverified' | 'active'

/** 用户状态：pending 待授权，active 已授权，revoked 已撤销。 */
export type UserStatus = 'pending' | 'active' | 'revoked'

/** 后端 auth.User 的 JSON 形状（不含 issuer、密钥或令牌）。 */
export interface User {
  id: number
  subject: string
  email: string
  display_name: string
  is_admin: boolean
  status: UserStatus
  created_at: string
  last_login_at: string | null
}

export interface MeResponse {
  user: User
  session: { expires_at: string; recently_authenticated: boolean }
}

/** POST /api/init/oidc 的请求体。client_secret 只写不读。 */
export interface InitOidcPayload {
  issuer: string
  client_id: string
  client_secret: string
  redirect_uri: string
  tenant_constraint: string
}

/** 初始化令牌请求头（后端 auth.InitTokenHeader）。 */
const INIT_TOKEN_HEADER = 'X-Init-Token'

export const authApi = {
  initStatus: () => api.get<{ state: InitState }>('/api/init/status'),
  submitInit: (payload: InitOidcPayload, token: string) =>
    api.post<{ state: InitState }>('/api/init/oidc', {
      body: payload,
      headers: { [INIT_TOKEN_HEADER]: token },
    }),
  startVerification: (token: string) =>
    api.post<{ authorization_url: string }>('/api/init/verify', {
      headers: { [INIT_TOKEN_HEADER]: token },
    }),
  me: () => api.get<MeResponse>('/api/me'),
  logout: () => api.post<void>('/auth/logout'),
  listUsers: () => api.get<{ users: User[] }>('/api/users'),
  grantUser: (id: number) => api.post<{ user: User }>(`/api/users/${id}/grant`),
  revokeUser: (id: number) => api.post<{ user: User }>(`/api/users/${id}/revoke`),
}