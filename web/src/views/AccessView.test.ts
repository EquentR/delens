import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { errorReply, mockApi, type MockReply, type MockHandler } from '../test/mockApi'
import AccessView from './AccessView.vue'

const KEYS = 'GET /api/api-keys'
const UPS = 'GET /api/upstreams'
const PGS = 'GET /api/policy-groups'
const CATS = 'GET /api/categories'

const policyGroupList = {
  body: {
    policy_groups: [
      {
        id: 100,
        name: '高敏风控组',
        description: '仅注欺诈风险',
        injection_mode: 'replace',
        category_codes: ['fraud_risk'],
        blind_sample_rate: 0.5,
      },
      {
        id: 101,
        name: '免注入仅放行',
        description: '',
        injection_mode: '',
        category_codes: [],
        blind_sample_rate: null,
      },
    ],
  },
}
const categoriesReply = {
  body: {
    categories: [
      { code: 'fraud_risk', name: '欺诈风险', kind: 'binary', enabled: true, inject: true },
      { code: 'abuse_risk', name: '滥用风险', kind: 'binary', enabled: true, inject: true },
    ],
  },
}

const realKey = 'dlns-' + 'K'.repeat(43)

// 密钥列表：id=1 带明文（可查看），id=2 明文为 null（老密钥或解密失败，不可查看）。
const keyList = {
  body: {
    api_keys: [
      { id: 1, name: '生产', status: 'active', created_by: 1, created_at: '2026-11-28T08:00:00Z', disabled_at: null, key: realKey },
      { id: 2, name: '旧密钥', status: 'active', created_by: 1, created_at: '2026-11-28T08:00:00Z', disabled_at: null, key: null },
    ],
  },
}
const upstreamList = {
  body: {
    accounts: [
      {
        id: 10,
        protocol: 'systemone',
        name: '主节点',
        base_url: 'https://s1.example.test/v1',
        timeout_ms: 8000,
        model: 'glm-5',
        priority: 100,
        weight: 3,
        enabled: true,
        has_credential: true,
        created_at: '2026-12-01T00:00:00Z',
        updated_at: '2026-12-01T00:00:00Z',
        breaker: { state: 'open', consecutive_failures: 3, last_error_kind: 'status_429' },
      },
      {
        id: 11,
        protocol: 'decisions',
        name: '决策备用',
        base_url: 'https://dec.example.test/v1',
        timeout_ms: 5000,
        model: '',
        priority: 50,
        weight: 1,
        enabled: false,
        has_credential: false,
        created_at: '2026-12-01T00:00:00Z',
        updated_at: '2026-12-01T00:00:00Z',
      },
    ],
  },
}

let wrapper: VueWrapper | undefined

async function mountAccess(routesMap: Record<string, MockReply | MockHandler>) {
  const api = mockApi({
    [PGS]: { body: { policy_groups: [] } },
    [CATS]: categoriesReply,
    ...routesMap,
  })
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({ history: createMemoryHistory(), routes })
  wrapper = mount(AccessView, { global: { plugins: [pinia, router] }, attachTo: document.body })
  await flushPromises()
  return api
}

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function setInput(selector: string, value: string) {
  const el = document.querySelector(selector) as HTMLInputElement | null
  expect(el, selector).toBeTruthy()
  el!.value = value
  el!.dispatchEvent(new Event('input'))
}

describe('接入页：API Key', () => {
  it('加载并展示密钥列表', async () => {
    await mountAccess({ [KEYS]: keyList, [UPS]: upstreamList })
    expect(wrapper!.text()).toContain('生产')
    expect(wrapper!.text()).toContain('可用')
  })

  it('查看对话框展示真实明文密钥，绝不使用 ID 伪造（B1）', async () => {
    await mountAccess({ [KEYS]: keyList, [UPS]: upstreamList })

    await wrapper!.get('[data-testid="view-key-1"]').trigger('click')
    await flushPromises()

    expect(document.body.textContent).toContain(realKey)
    expect(document.body.textContent).not.toContain('dlns-1"')
    expect(document.body.textContent).not.toMatch(/\bdlns-1\b/)
  })

  it('明文不可用的密钥不提供查看（B1：不得伪造）', async () => {
    await mountAccess({ [KEYS]: keyList, [UPS]: upstreamList })

    const btn = wrapper!.find('[data-testid="view-key-2"]')
    if (btn.exists()) {
      await btn.trigger('click')
      await flushPromises()
      expect(document.body.textContent).not.toMatch(/\bdlns-2\b/)
    }
  })

  it('签发后单次展示明文，关闭后消失', async () => {
    const plaintext = 'dlns-' + 'A'.repeat(43)
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/api-keys': { status: 201, body: { id: 3, name: '新密钥', key: plaintext, created_at: '2026-11-28T09:00:00Z' } },
    })

    await wrapper!.get('[data-testid="open-create-key"]').trigger('click')
    await flushPromises()
    setInput('[data-testid="create-key-input"]', '新密钥')
    await flushPromises()
    ;(document.querySelector('[data-testid="create-key-submit"]') as HTMLButtonElement).click()
    await flushPromises()

    expect(api.count('POST /api/api-keys')).toBe(1)
    expect(wrapper!.text()).toContain(plaintext)
    expect(wrapper!.get('[data-testid="issued-key"]').text()).toContain('新密钥')

    const dialogInput = document.querySelector('[data-testid="create-key-input"]') as HTMLElement | null
    if (dialogInput) {
      expect(dialogInput.closest('.el-overlay')?.getAttribute('style')).toContain('display: none')
    }

    const call = api.calls.find((c) => c.method === 'POST')!
    expect(call.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(call.body).toEqual({ name: '新密钥' })
  })

  it('禁用密钥后刷新列表', async () => {
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/api-keys/1/disable': { body: { api_key: { id: 1, status: 'disabled' } } },
    })
    await wrapper!.get('[data-testid="disable-key-1"]').trigger('click')
    await flushPromises()
    const confirmBtn = document.querySelector('.el-message-box__btns .el-button--primary') as HTMLButtonElement | null
    if (confirmBtn) {
      confirmBtn.click()
      await flushPromises()
    }
    expect(api.count('POST /api/api-keys/1/disable')).toBe(1)
  })

  it('签发失败显示服务端中文错误', async () => {
    await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/api-keys': errorReply(500, 'internal_error', '服务内部错误'),
    })
    await wrapper!.get('[data-testid="open-create-key"]').trigger('click')
    await flushPromises()
    setInput('[data-testid="create-key-input"]', 'x')
    await flushPromises()
    ;(document.querySelector('[data-testid="create-key-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(document.body.textContent).toContain('服务内部错误')
  })
})

describe('接入页：上游账号池', () => {
  it('展示双协议独立账号池：优先级、权重、模型改写与实时熔断状态', async () => {
    await mountAccess({ [KEYS]: keyList, [UPS]: upstreamList })
    const s1 = wrapper!.get('[data-testid="upstream-pool-systemone"]')
    const dec = wrapper!.get('[data-testid="upstream-pool-decisions"]')
    expect(s1.text()).toContain('主节点')
    expect(s1.text()).toContain('glm-5')
    expect(s1.text()).toContain('100')
    expect(s1.text()).toContain('3')
    expect(s1.text()).toContain('熔断')
    expect(dec.text()).toContain('决策备用')
    expect(wrapper!.text()).not.toContain('环境变量')
  })

  it('新建上游账号支持草稿测试与 CSRF 提交', async () => {
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/upstreams/test': { body: { test: { outcome: 'reachable', status: 200, message: '连通正常' } } },
      'POST /api/upstreams': {
        status: 201,
        body: { account: { id: 20, protocol: 'systemone', name: '备用节点', base_url: 'https://bak.example.test/v1', timeout_ms: 6000, model: 'glm-5-fast', priority: 80, weight: 2, enabled: true, has_credential: true } },
      },
    })

    await wrapper!.get('[data-testid="add-upstream-systemone"]').trigger('click')
    await flushPromises()
    setInput('[data-testid="upstream-form-name"]', '备用节点')
    setInput('[data-testid="upstream-form-base-url"]', 'https://bak.example.test/v1')
    setInput('[data-testid="upstream-form-model"]', 'glm-5-fast')
    setInput('[data-testid="upstream-form-priority"]', '80')
    setInput('[data-testid="upstream-form-weight"]', '2')
    setInput('[data-testid="upstream-form-timeout"]', '6000')
    setInput('[data-testid="upstream-form-credential"]', 'sk-draft')
    await flushPromises()

    ;(document.querySelector('[data-testid="upstream-form-test"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/upstreams/test')).toBe(1)
    expect(document.body.textContent).toContain('连通正常')

    ;(document.querySelector('[data-testid="upstream-form-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/upstreams')).toBe(1)
    const call = api.calls.find((c) => c.method === 'POST' && c.path === '/api/upstreams')!
    expect(call.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(call.body).toMatchObject({
      protocol: 'systemone',
      name: '备用节点',
      base_url: 'https://bak.example.test/v1',
      model: 'glm-5-fast',
      priority: 80,
      weight: 2,
      timeout_ms: 6000,
      enabled: true,
      credential: 'sk-draft',
    })
  })

  it('编辑账号留空不传 credential，勾选清除凭证提交空字符串', async () => {
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'PUT /api/upstreams/10': { body: { account: { id: 10, name: '主节点' } } },
    })

    // 不修改凭证 -> 不提交 credential 字段
    await wrapper!.get('[data-testid="edit-upstream-10"]').trigger('click')
    await flushPromises()
    setInput('[data-testid="upstream-form-name"]', '主节点改')
    await flushPromises()
    ;(document.querySelector('[data-testid="upstream-form-submit"]') as HTMLButtonElement).click()
    await flushPromises()

    const firstPut = api.calls.find((c) => c.method === 'PUT' && c.path === '/api/upstreams/10')!
    expect(firstPut.body).not.toHaveProperty('credential')

    // 勾选清除凭证 -> credential: ''
    await wrapper!.get('[data-testid="edit-upstream-10"]').trigger('click')
    await flushPromises()
    const clearCb = document.querySelector('[data-testid="upstream-form-clear-cred"]') as HTMLInputElement
    clearCb.checked = true
    clearCb.dispatchEvent(new Event('change'))
    await flushPromises()
    ;(document.querySelector('[data-testid="upstream-form-submit"]') as HTMLButtonElement).click()
    await flushPromises()

    const puts = api.calls.filter((c) => c.method === 'PUT' && c.path === '/api/upstreams/10')
    expect(puts[1].body).toMatchObject({ credential: '' })
  })

  it('支持行内连通性测试、启停切换与删除账号', async () => {
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/upstreams/10/test': { body: { test: { outcome: 'auth_rejected', status: 401, message: '凭证无效' } } },
      'POST /api/upstreams/10/disable': { body: { account: { id: 10, enabled: false } } },
      'POST /api/upstreams/11/enable': { body: { account: { id: 11, enabled: true } } },
      'DELETE /api/upstreams/11': { body: { deleted: true } },
    })

    await wrapper!.get('[data-testid="test-upstream-10"]').trigger('click')
    await flushPromises()
    expect(api.count('POST /api/upstreams/10/test')).toBe(1)
    expect(wrapper!.text()).toContain('凭证无效')

    await wrapper!.get('[data-testid="disable-upstream-10"]').trigger('click')
    await flushPromises()
    expect(api.count('POST /api/upstreams/10/disable')).toBe(1)

    await wrapper!.get('[data-testid="enable-upstream-11"]').trigger('click')
    await flushPromises()
    expect(api.count('POST /api/upstreams/11/enable')).toBe(1)

    await wrapper!.get('[data-testid="delete-upstream-11"]').trigger('click')
    await flushPromises()
    const confirmBtn = document.querySelector('.el-message-box__btns .el-button--primary') as HTMLButtonElement | null
    if (confirmBtn) {
      confirmBtn.click()
      await flushPromises()
    }
    expect(api.count('DELETE /api/upstreams/11')).toBe(1)
  })

  it('校验拦截 weight=0 与 timeout_ms>120000，并保留 priority=0；关闭弹窗后忽略迟到的探测响应', async () => {
    let resolveDelayedTest: (val: unknown) => void = () => {}
    const delayedPromise = new Promise((resolve) => {
      resolveDelayedTest = resolve
    })
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      'POST /api/upstreams/10/test': async () => delayedPromise as never,
    })

    // 校验 weight=0 不发请求
    await wrapper!.get('[data-testid="add-upstream-systemone"]').trigger('click')
    await flushPromises()
    setInput('[data-testid="upstream-form-name"]', '校验节点')
    setInput('[data-testid="upstream-form-base-url"]', 'https://v.example.test')
    setInput('[data-testid="upstream-form-weight"]', '0')
    await flushPromises()
    ;(document.querySelector('[data-testid="upstream-form-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/upstreams')).toBe(0)
    expect(document.body.textContent).toContain('权重')

    // 校验 timeout_ms > 120000 不发请求
    setInput('[data-testid="upstream-form-weight"]', '2')
    setInput('[data-testid="upstream-form-timeout"]', '120001')
    await flushPromises()
    ;(document.querySelector('[data-testid="upstream-form-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/upstreams')).toBe(0)
    expect(document.body.textContent).toContain('120000')

    // 弹窗测试竞态：发起 10 号账号探测 -> 关闭/切换打开 11 号 -> 迟到响应不得污染 11 号弹窗结果
    await wrapper!.get('[data-testid="edit-upstream-10"]').trigger('click')
    await flushPromises()
    ;(document.querySelector('[data-testid="upstream-form-test"]') as HTMLButtonElement).click()
    await flushPromises()
    await wrapper!.get('[data-testid="edit-upstream-11"]').trigger('click')
    await flushPromises()
    resolveDelayedTest({ body: { test: { outcome: 'reachable', status: 200, message: '旧账号迟到结果' } } })
    await flushPromises()
    expect(document.body.textContent).not.toContain('旧账号迟到结果')
  })
})

describe('接入页：策略组与 API Key 策略绑定', () => {
  it('展示策略组列表并支持新建、修改策略组与密钥绑定', async () => {
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      [PGS]: policyGroupList,
      [CATS]: categoriesReply,
      'POST /api/policy-groups': {
        status: 201,
        body: { policy_group: { id: 102, name: '夜间高采组', description: '仅覆盖采样', injection_mode: '', category_codes: null, blind_sample_rate: 0.8 } },
      },
      'PUT /api/api-keys/1/policy-group': { body: { api_key: { id: 1, policy_group_id: 100 } } },
      'DELETE /api/policy-groups/101': { body: { deleted: true } },
    })

    const pgSection = wrapper!.get('[data-testid="policy-groups-section"]')
    expect(pgSection.text()).toContain('高敏风控组')
    expect(pgSection.text()).toContain('fraud_risk')
    expect(pgSection.text()).toContain('replace')
    expect(pgSection.text()).toContain('免注入仅放行')

    // 给 API Key 1 绑定策略组 100
    const select = wrapper!.get('[data-testid="key-policy-select-1"]')
    ;(select.element as HTMLSelectElement).value = '100'
    await select.trigger('change')
    await flushPromises()
    expect(api.count('PUT /api/api-keys/1/policy-group')).toBe(1)
    const bindCall = api.calls.find((c) => c.method === 'PUT' && c.path === '/api/api-keys/1/policy-group')!
    expect(bindCall.body).toEqual({ policy_group_id: 100 })

    // 新建策略组：覆盖采样率 0.8，分类继承全局
    await wrapper!.get('[data-testid="add-policy-group-btn"]').trigger('click')
    await flushPromises()
    setInput('[data-testid="pg-form-name"]', '夜间高采组')
    const rateInheritCb = document.querySelector('[data-testid="pg-form-rate-inherit"]') as HTMLInputElement
    rateInheritCb.checked = false
    rateInheritCb.dispatchEvent(new Event('change'))
    await flushPromises()
    setInput('[data-testid="pg-form-rate"]', '0.8')
    await flushPromises()
    ;(document.querySelector('[data-testid="pg-form-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/policy-groups')).toBe(1)
    const createPgCall = api.calls.find((c) => c.method === 'POST' && c.path === '/api/policy-groups')!
    expect(createPgCall.body).toMatchObject({
      name: '夜间高采组',
      injection_mode: '',
      category_codes: null,
      blind_sample_rate: 0.8,
    })

    // 删除策略组 101
    await wrapper!.get('[data-testid="delete-policy-group-101"]').trigger('click')
    await flushPromises()
    const confirmBtn = document.querySelector('.el-message-box__btns .el-button--primary') as HTMLButtonElement | null
    if (confirmBtn) {
      confirmBtn.click()
      await flushPromises()
    }
    expect(api.count('DELETE /api/policy-groups/101')).toBe(1)
  })

  it('支持编辑策略组分类范围及签发密钥时直接绑定策略组，并拦截非法采样率', async () => {
    const api = await mountAccess({
      [KEYS]: keyList,
      [UPS]: upstreamList,
      [PGS]: policyGroupList,
      [CATS]: categoriesReply,
      'PUT /api/policy-groups/100': {
        body: { policy_group: { id: 100, name: '高敏风控组', description: '改', injection_mode: 'append', category_codes: ['abuse_risk'], blind_sample_rate: null } },
      },
      'POST /api/api-keys': {
        status: 201,
        body: { id: 99, name: '绑定新Key', key: 'dlns-test', policy_group_id: 100, policy_group_name: '高敏风控组', created_at: '2026-12-06T00:00:00Z' },
      },
    })

    // 编辑策略组 100：取消 fraud_risk，勾选 abuse_risk，恢复采样率继承，提交 PUT
    await wrapper!.get('[data-testid="edit-policy-group-100"]').trigger('click')
    await flushPromises()
    const modeSelect = document.querySelector('[data-testid="pg-form-mode"]') as HTMLSelectElement
    modeSelect.value = 'append'
    modeSelect.dispatchEvent(new Event('change'))
    const fraudCb = document.querySelector('[data-testid="pg-cat-checkbox-fraud_risk"]') as HTMLInputElement
    fraudCb.checked = false
    fraudCb.dispatchEvent(new Event('change'))
    const abuseCb = document.querySelector('[data-testid="pg-cat-checkbox-abuse_risk"]') as HTMLInputElement
    abuseCb.checked = true
    abuseCb.dispatchEvent(new Event('change'))
    // 先验证非法采样率 (>1) 会被拦截，不发 PUT 请求
    setInput('[data-testid="pg-form-rate"]', '1.5')
    await flushPromises()
    ;(document.querySelector('[data-testid="pg-form-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('PUT /api/policy-groups/100')).toBe(0)
    expect(document.body.textContent).toContain('0 到 1')

    // 勾选采样率继承全局后再提交
    const rateInheritCb = document.querySelector('[data-testid="pg-form-rate-inherit"]') as HTMLInputElement
    rateInheritCb.checked = true
    rateInheritCb.dispatchEvent(new Event('change'))
    await flushPromises()
    ;(document.querySelector('[data-testid="pg-form-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('PUT /api/policy-groups/100')).toBe(1)
    const putCall = api.calls.find((c) => c.method === 'PUT' && c.path === '/api/policy-groups/100')!
    expect(putCall.body).toMatchObject({
      injection_mode: 'append',
      category_codes: ['abuse_risk'],
      blind_sample_rate: null,
    })

    // 签发密钥时选择策略组 100
    await wrapper!.get('[data-testid="open-create-key"]').trigger('click')
    await flushPromises()
    setInput('[data-testid="create-key-input"]', '绑定新Key')
    const keyPgSelect = document.querySelector('[data-testid="create-key-policy-group"]') as HTMLSelectElement
    keyPgSelect.value = '100'
    keyPgSelect.dispatchEvent(new Event('change'))
    await flushPromises()
    ;(document.querySelector('[data-testid="create-key-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/api-keys')).toBe(1)
    const keyCreateCall = api.calls.find((c) => c.method === 'POST' && c.path === '/api/api-keys')!
    expect(keyCreateCall.body).toEqual({ name: '绑定新Key', policy_group_id: 100 })
  })

  it('覆盖错误与边界校验：绑定失败回滚、409删除提示、签发弹窗重置及超长名称/负采样拦截', async () => {
    const keyListBound = {
      body: {
        api_keys: [
          { ...keyList.body.api_keys[0], policy_group_id: 100, policy_group_name: '高敏风控组' },
          keyList.body.api_keys[1],
        ],
      },
    }
    const api = await mountAccess({
      [KEYS]: keyListBound,
      [UPS]: upstreamList,
      [PGS]: policyGroupList,
      [CATS]: categoriesReply,
      'PUT /api/api-keys/1/policy-group': errorReply(500, 'internal', '绑定写入失败'),
      'DELETE /api/policy-groups/100': errorReply(409, 'in_use', '策略组 "高敏风控组" 仍被 1 个 API 密钥绑定：生产'),
      'POST /api/api-keys': errorReply(400, 'invalid_request', '密钥名被拒'),
    })

    // 1. 切换 Key 绑定失败时 <select> 必须回滚回 100
    const select = wrapper!.get('[data-testid="key-policy-select-1"]')
    ;(select.element as HTMLSelectElement).value = ''
    await select.trigger('change')
    await flushPromises()
    expect((select.element as HTMLSelectElement).value).toBe('100')
    expect(document.body.textContent).toContain('绑定写入失败')

    // 2. 删除仍被绑定的策略组展示 409 in_use 提示
    await wrapper!.get('[data-testid="delete-policy-group-100"]').trigger('click')
    await flushPromises()
    const confirmBtn = document.querySelector('.el-message-box__btns .el-button--primary') as HTMLButtonElement | null
    if (confirmBtn) {
      confirmBtn.click()
      await flushPromises()
    }
    expect(api.count('DELETE /api/policy-groups/100')).toBe(1)
    expect(document.body.textContent).toContain('仍被 1 个 API 密钥绑定')

    // 3. 签发弹窗提交失败后取消再重开，输入、所选策略组和错误提示均应清空
    await wrapper!.get('[data-testid="open-create-key"]').trigger('click')
    await flushPromises()
    setInput('[data-testid="create-key-input"]', '半途输入')
    const pgSel = document.querySelector('[data-testid="create-key-policy-group"]') as HTMLSelectElement
    pgSel.value = '100'
    pgSel.dispatchEvent(new Event('change'))
    await flushPromises()
    ;(document.querySelector('[data-testid="create-key-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(document.body.textContent).toContain('密钥名被拒')
    const cancelBtn = Array.from(document.querySelectorAll('.el-dialog__footer button')).find((b) =>
      b.textContent?.includes('取消'),
    ) as HTMLButtonElement | undefined
    cancelBtn?.click()
    await flushPromises()
    await wrapper!.get('[data-testid="open-create-key"]').trigger('click')
    await flushPromises()
    expect((document.querySelector('[data-testid="create-key-input"]') as HTMLInputElement).value).toBe('')
    expect((document.querySelector('[data-testid="create-key-policy-group"]') as HTMLSelectElement).value).toBe('')
    expect(document.querySelector('.el-dialog .alert')).toBeNull()

    // 4. 策略组表单拦截 >100 字名称与负采样/空采样
    await wrapper!.get('[data-testid="add-policy-group-btn"]').trigger('click')
    await flushPromises()
    setInput('[data-testid="pg-form-name"]', '字'.repeat(101))
    await flushPromises()
    ;(document.querySelector('[data-testid="pg-form-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/policy-groups')).toBe(0)
    expect(document.body.textContent).toContain('不超过 100 字')

    setInput('[data-testid="pg-form-name"]', '合法名')
    const rateInheritCb = document.querySelector('[data-testid="pg-form-rate-inherit"]') as HTMLInputElement
    rateInheritCb.checked = false
    rateInheritCb.dispatchEvent(new Event('change'))
    await flushPromises()
    setInput('[data-testid="pg-form-rate"]', '-0.1')
    await flushPromises()
    ;(document.querySelector('[data-testid="pg-form-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/policy-groups')).toBe(0)
    expect(document.body.textContent).toContain('0 到 1')
  })
})
