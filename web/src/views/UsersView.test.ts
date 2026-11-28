import { DOMWrapper, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { useSessionStore } from '../stores/session'
import { errorReply, mockApi, userJson, type MockReply } from '../test/mockApi'
import UsersView from './UsersView.vue'

const LIST = 'GET /api/users'
const OIDC = 'GET /api/oidc'
// UsersView 现在包含 OIDC 设置区块，挂载时会请求 /api/oidc。
const oidcReply = {
  body: { oidc: { state: 'unconfigured', issuer: '', client_id: '', redirect_uri: '', tenant_constraint: '', has_secret: false } },
}

const admin = userJson({ id: 1, username: null, display_name: '示例管理员', email: 'admin@example.test' })
const pendingUser = userJson({
  id: 2,
  username: null,
  display_name: '待授权小明',
  email: 'ming@example.test',
  is_admin: false,
  status: 'pending',
  last_login_at: null,
})
const activeUser = userJson({
  id: 3,
  username: null,
  display_name: '已授权小红',
  email: 'hong@example.test',
  is_admin: false,
  status: 'active',
})
const revokedUser = userJson({
  id: 4,
  username: null,
  display_name: '已撤销小刚',
  email: 'gang@example.test',
  is_admin: false,
  status: 'revoked',
})
const listReply = { body: { users: [admin, pendingUser, activeUser, revokedUser] } }

let wrapper: VueWrapper | undefined

async function mountUsers(routesMap: Record<string, MockReply | (() => MockReply)>) {
  const api = mockApi({ [OIDC]: oidcReply, ...routesMap })
  const pinia = createPinia()
  setActivePinia(pinia)
  useSessionStore().user = admin as never
  const router = createRouter({ history: createMemoryHistory(), routes })
  wrapper = mount(UsersView, { global: { plugins: [pinia, router] }, attachTo: document.body })
  await flushPromises()
  return api
}

// Headless UI 的对话框渲染在 body 下的 portal 中，需要从 document 查询。
const body = () => new DOMWrapper(document.body)
const row = (id: number) => wrapper!.get(`[data-testid="user-row-${id}"]`)

async function openAction(id: number, label: '授权' | '撤销' | '重置密码') {
  // 菜单按钮是开关：已展开时不再点击，否则会把菜单收起。
  if (row(id).findAll('[role="menuitem"]').length === 0) {
    await row(id).get('[data-testid="row-menu-button"]').trigger('click')
    await flushPromises()
  }
  const item = row(id)
    .findAll('[role="menuitem"]')
    .find((el) => el.text() === label)
  expect(item, `菜单项 ${label}`).toBeDefined()
  return item!
}

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('用户列表：展示', () => {
  it('加载并展示用户姓名、邮箱、角色与中文状态', async () => {
    await mountUsers({ [LIST]: listReply })

    expect(row(1).text()).toContain('示例管理员')
    expect(row(1).text()).toContain('admin@example.test')
    expect(row(1).text()).toContain('管理员')
    expect(row(2).text()).toContain('待授权')
    expect(row(3).text()).toContain('已授权')
    expect(row(4).text()).toContain('已撤销')
  })

  it('列表加载失败时显示服务端中文错误', async () => {
    await mountUsers({ [LIST]: errorReply(403, 'admin_required', '需要管理员权限') })

    expect(wrapper!.get('[role="alert"]').text()).toContain('需要管理员权限')
  })

  it('各状态只开放合理的动作：待授权/已撤销可授权，已授权可撤销，自己不可撤销', async () => {
    await mountUsers({ [LIST]: listReply })

    const disabled = async (id: number, label: '授权' | '撤销') =>
      (await openAction(id, label)).attributes('aria-disabled') === 'true'

    expect(await disabled(2, '授权')).toBe(false)
    expect(await disabled(2, '撤销')).toBe(true)
    expect(await disabled(3, '授权')).toBe(true)
    expect(await disabled(3, '撤销')).toBe(false)
    expect(await disabled(4, '授权')).toBe(false)
    expect(await disabled(1, '撤销')).toBe(true)
  })
})

describe('用户列表：授权与撤销', () => {
  it('授权：先弹出确认对话框，确认后带 CSRF 头发请求，并更新该行状态', async () => {
    const api = await mountUsers({
      [LIST]: listReply,
      'POST /api/users/2/grant': { body: { user: { ...pendingUser, status: 'active' } } },
    })

    await (await openAction(2, '授权')).trigger('click')
    await flushPromises()
    expect(body().text()).toContain('待授权小明')
    expect(api.count('POST /api/users/2/grant')).toBe(0)

    await body().get('[data-testid="confirm-button"]').trigger('click')
    await flushPromises()

    const call = api.calls.find((c) => c.method === 'POST')!
    expect(call.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(call.headers.get('Content-Type')).toBe('application/json')
    expect(row(2).text()).toContain('已授权')
    expect(body().find('[data-testid="confirm-button"]').exists()).toBe(false)
    expect(wrapper!.get('[role="status"]').text()).toContain('待授权小明')
  })

  it('撤销：确认后请求 revoke 并更新该行状态', async () => {
    const api = await mountUsers({
      [LIST]: listReply,
      'POST /api/users/3/revoke': { body: { user: { ...activeUser, status: 'revoked' } } },
    })

    await (await openAction(3, '撤销')).trigger('click')
    await flushPromises()
    await body().get('[data-testid="confirm-button"]').trigger('click')
    await flushPromises()

    expect(api.count('POST /api/users/3/revoke')).toBe(1)
    expect(row(3).text()).toContain('已撤销')
  })

  it('取消对话框不发请求，状态不变', async () => {
    const api = await mountUsers({ [LIST]: listReply })

    await (await openAction(2, '授权')).trigger('click')
    await flushPromises()
    await body().get('[data-testid="cancel-button"]').trigger('click')
    await flushPromises()

    expect(api.calls.filter((c) => c.method === 'POST')).toHaveLength(0)
    expect(row(2).text()).toContain('待授权')
    expect(body().find('[data-testid="confirm-button"]').exists()).toBe(false)
  })

  it('服务端拒绝（如最后一名管理员）：对话框内显示中文错误，状态不变', async () => {
    await mountUsers({
      [LIST]: listReply,
      'POST /api/users/3/revoke': errorReply(409, 'last_admin', '不能撤销最后一名管理员'),
    })

    await (await openAction(3, '撤销')).trigger('click')
    await flushPromises()
    await body().get('[data-testid="confirm-button"]').trigger('click')
    await flushPromises()

    expect(body().get('[role="alert"]').text()).toContain('不能撤销最后一名管理员')
    expect(row(3).text()).toContain('已授权')
  })

  it('已禁用的菜单项不会打开对话框', async () => {
    await mountUsers({ [LIST]: listReply })

    await (await openAction(3, '授权')).trigger('click')
    await flushPromises()

    expect(body().find('[data-testid="confirm-button"]').exists()).toBe(false)
  })
})

describe('用户列表：重置密码', () => {
  it('确认后带 CSRF 头提交新密码，成功后提示会话已失效', async () => {
    const api = await mountUsers({
      [LIST]: listReply,
      'POST /api/users/3/reset-password': { body: { ok: true } },
    })

    await (await openAction(3, '重置密码')).trigger('click')
    await flushPromises()
    expect(body().text()).toContain('重置密码')
    expect(api.count('POST /api/users/3/reset-password')).toBe(0)

    await body().get('[data-testid="reset-password-input"]').setValue('new-password-123')
    await body().get('[data-testid="reset-confirm-input"]').setValue('new-password-123')
    await body().get('[data-testid="reset-submit"]').trigger('click')
    await flushPromises()

    const call = api.calls.find((c) => c.path === '/api/users/3/reset-password')!
    expect(call.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(call.body).toEqual({ password: 'new-password-123' })
    expect(body().find('[data-testid="reset-submit"]').exists()).toBe(false)
    expect(wrapper!.get('[role="status"]').text()).toContain('会话已全部失效')
  })

  it('密码太短或不一致时前端拦截，不发请求', async () => {
    const api = await mountUsers({ [LIST]: listReply })

    await (await openAction(3, '重置密码')).trigger('click')
    await flushPromises()
    await body().get('[data-testid="reset-password-input"]').setValue('short')
    await body().get('[data-testid="reset-confirm-input"]').setValue('short')
    await body().get('[data-testid="reset-submit"]').trigger('click')
    await flushPromises()

    expect(body().text()).toContain('至少 12')
    expect(api.count('POST /api/users/3/reset-password')).toBe(0)
  })

  it('服务端拒绝时对话框内显示中文错误', async () => {
    await mountUsers({
      [LIST]: listReply,
      'POST /api/users/3/reset-password': errorReply(404, 'user_not_found', '用户不存在'),
    })

    await (await openAction(3, '重置密码')).trigger('click')
    await flushPromises()
    await body().get('[data-testid="reset-password-input"]').setValue('new-password-123')
    await body().get('[data-testid="reset-confirm-input"]').setValue('new-password-123')
    await body().get('[data-testid="reset-submit"]').trigger('click')
    await flushPromises()

    expect(body().get('[role="alert"]').text()).toContain('用户不存在')
  })
})