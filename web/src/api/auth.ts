// 初始化、登录、会话与用户管理相关的后端接口（形状以 internal/auth 为准）。
import { api } from './client'

/** OIDC 配置状态（oidc_config 状态机，ADR-0003 附录 D.6）。 */
export type OIDCState = 'unconfigured' | 'active'

/** GET /api/init/status 的响应：state 是 OIDC 状态；has_users 为 false 时进入注册页。 */
export interface InitStatus {
  state: OIDCState
  has_users: boolean
}

/** 用户状态：pending 待授权，active 已授权，revoked 已撤销。 */
export type UserStatus = 'pending' | 'active' | 'revoked'

/** 后端 auth.User 的 JSON 形状（不含 issuer、密钥或令牌）。 */
export interface User {
  id: number
  subject: string
  /** 本地登录名；纯 OIDC 用户可能为 null。 */
  username: string | null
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

/** GET /api/oidc 的脱敏元数据。 */
export interface OIDCInfo {
  state: OIDCState
  issuer: string
  client_id: string
  redirect_uri: string
  tenant_constraint: string
  has_secret: boolean
}

export const authApi = {
  initStatus: () => api.get<InitStatus>('/api/init/status'),
  register: (username: string, password: string) =>
    api.post<{ user: User }>('/api/init/register', { body: { username, password } }),
  login: (username: string, password: string) =>
    api.post<{ user: User }>('/api/auth/login', { body: { username, password } }),
  me: () => api.get<MeResponse>('/api/me'),
  logout: () => api.post<void>('/auth/logout'),
  listUsers: () => api.get<{ users: User[] }>('/api/users'),
  grantUser: (id: number) => api.post<{ user: User }>(`/api/users/${id}/grant`),
  revokeUser: (id: number) => api.post<{ user: User }>(`/api/users/${id}/revoke`),
  resetPassword: (id: number, password: string) =>
    api.post<{ ok: boolean }>(`/api/users/${id}/reset-password`, { body: { password } }),
  oidcConfig: () => api.get<{ oidc: OIDCInfo }>('/api/oidc'),
  putOidc: (body: {
    issuer: string
    client_id: string
    client_secret: string
    redirect_uri: string
    tenant_constraint: string
  }) => api.put('/api/oidc', { body }),
  deleteOidc: () => api.delete('/api/oidc', { body: {} }),
}
