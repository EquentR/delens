import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { errorReply, mockApi, type MockReply, type MockHandler } from '../test/mockApi'
import ConfigView from './ConfigView.vue'

const RULES = 'GET /api/rules'
const CATS = 'GET /api/categories'
const PROFS = 'GET /api/profiles'
const STATUS = 'GET /api/config/status'

const baseRoutes = {
  [RULES]: { body: { rules: [{ id: 'kw-1', kind: 'keyword', pattern: '攻击', enabled: true, category_code: '', priority: 5 }] } },
  [CATS]: { body: { categories: [] } },
  [PROFS]: { body: { profiles: [] } },
  [STATUS]: { body: { snapshot: { version: 2, built_at: '2026-11-28T10:00:00Z', ready: true, warnings: [] }, committed_version: 2, counts: { rules: 1, categories: 0, profiles: 0 } } },
}

let wrapper: VueWrapper | undefined

async function mountConfig(extra: Record<string, MockReply | MockHandler> = {}) {
  const api = mockApi({ ...baseRoutes, ...extra })
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({ history: createMemoryHistory(), routes })
  wrapper = mount(ConfigView, { global: { plugins: [pinia, router] }, attachTo: document.body })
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

describe('配置页：规则', () => {
  it('加载并展示规则列表', async () => {
    await mountConfig()
    expect(wrapper!.get('[data-testid="rule-row-kw-1"]').text()).toContain('攻击')
    expect(wrapper!.get('[data-testid="rule-row-kw-1"]').text()).toContain('关键词')
  })

  it('编辑并保存规则带 CSRF 头', async () => {
    const api = await mountConfig({
      'PUT /api/rules/kw-1': { body: { saved: true, rule: {} } },
    })
    await wrapper!.get('[data-testid="edit-rule-kw-1"]').trigger('click')
    await flushPromises()
    await wrapper!.get('[data-testid="rule-save"]').trigger('click')
    await flushPromises()
    expect(api.count('PUT /api/rules/kw-1')).toBe(1)
    const call = api.calls.find((c) => c.method === 'PUT')!
    expect(call.headers.get('X-DeLens-CSRF')).toBe('1')
  })

  it('保存失败展示服务端问题列表', async () => {
    await mountConfig({
      'PUT /api/rules/kw-1': {
        status: 400,
        body: { error: { code: 'invalid_rule', message: '规则未通过校验' }, problems: ['规则 "kw-1"：正则无法编译'] },
      },
    })
    await wrapper!.get('[data-testid="edit-rule-kw-1"]').trigger('click')
    await flushPromises()
    await wrapper!.get('[data-testid="rule-save"]').trigger('click')
    await flushPromises()
    expect(wrapper!.get('[data-testid="rule-problems"]').text()).toContain('正则无法编译')
  })

  it('删除规则', async () => {
    const api = await mountConfig({ 'DELETE /api/rules/kw-1': { body: { deleted: true } } })
    await wrapper!.get('[data-testid="delete-rule-kw-1"]').trigger('click')
    await flushPromises()
    expect(api.count('DELETE /api/rules/kw-1')).toBe(1)
  })
})

describe('配置页：生效状态与导入导出', () => {
  it('展示已提交与生效版本', async () => {
    await mountConfig()
    expect(wrapper!.get('[data-testid="committed-version"]').text()).toBe('2')
    expect(wrapper!.get('[data-testid="snapshot-version"]').text()).toBe('2')
  })

  it('dry-run 预览不写库', async () => {
    const api = await mountConfig({
      'POST /api/config/import?dry_run=true': {
        body: { dry_run: true, valid: true, preview: { rules: { added: 1, updated_or_same: 0, deleted: 0 } } },
      },
    })
    await wrapper!.get('[data-testid="import-text"]').setValue('{"rules": []}')
    await wrapper!.get('[data-testid="import-dryrun"]').trigger('click')
    await flushPromises()
    expect(wrapper!.get('[data-testid="import-preview"]').exists()).toBe(true)
    expect(api.calls.filter((c) => c.method === 'POST')).toHaveLength(1)
  })

  it('导入失败展示全部问题', async () => {
    await mountConfig({
      'POST /api/config/import?dry_run=true': {
        status: 400,
        body: { error: { code: 'invalid_config_file', message: '配置文件未通过格式校验' }, problems: ['rules：键重复'] },
      },
    })
    await wrapper!.get('[data-testid="import-text"]').setValue('{"rules": [], "rules": []}')
    await wrapper!.get('[data-testid="import-dryrun"]').trigger('click')
    await flushPromises()
    expect(wrapper!.get('[data-testid="import-problems"]').text()).toContain('键重复')
  })
})
