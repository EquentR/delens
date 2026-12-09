import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { ElMessage, ElMessageBox, ElSelect } from 'element-plus'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '../router'
import { mockApi, type MockReply, type MockHandler } from '../test/mockApi'
import ConfigView from './ConfigView.vue'

const RULES = 'GET /api/rules'
const CATS = 'GET /api/categories'
const PROFS = 'GET /api/profiles'
const STATUS = 'GET /api/config/status'
const MODE = 'GET /api/config/injection-mode'
const SAMPLING = 'GET /api/config/sampling'
const OBSERVED = 'GET /api/observed-questions'

const baseRoutes = {
  [RULES]: { body: { rules: [{ id: 'kw-1', kind: 'keyword', pattern: '攻击', enabled: true, category_code: '', priority: 5 }] } },
  [CATS]: { body: { categories: [] } },
  [PROFS]: { body: { profiles: [] } },
  [MODE]: { body: { injection_mode: 'append' } },
  [SAMPLING]: { body: { blind_sample_rate: 0 } },
  [OBSERVED]: { body: { observed_questions: [] } },
  [STATUS]: { body: { snapshot: { version: 2, built_at: '2026-11-28T10:00:00Z', ready: true, warnings: [] }, committed_version: 2, counts: { rules: 1, categories: 0, profiles: 0 } } },
}

let wrapper: VueWrapper | undefined

async function mountConfig(extra: Record<string, MockReply | MockHandler> = {}, section: 'transfer' | 'rules' | 'categories' | 'profiles' = 'rules') {
  const api = mockApi({ ...baseRoutes, ...extra })
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({ history: createMemoryHistory(), routes })
  wrapper = mount(ConfigView, { props: { section }, global: { plugins: [pinia, router] }, attachTo: document.body })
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
    expect(wrapper!.get('.rule-row-kw-1').text()).toContain('攻击')
    expect(wrapper!.get('.rule-row-kw-1').text()).toContain('关键词')
  })

  it('编辑并保存规则带 CSRF 头', async () => {
    const api = await mountConfig({
      'PUT /api/rules/kw-1': { body: { saved: true, rule: {} } },
    })
    await wrapper!.get('[data-testid="edit-rule-kw-1"]').trigger('click')
    await flushPromises()
;(document.querySelector('[data-testid="rule-save"]') as HTMLButtonElement).click()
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
;(document.querySelector('[data-testid="rule-save"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(document.querySelector('[data-testid="rule-problems"]')!.textContent).toContain('正则无法编译')
  })

  it('删除规则', async () => {
    const api = await mountConfig({ 'DELETE /api/rules/kw-1': { body: { deleted: true } } })
    await wrapper!.get('[data-testid="delete-rule-kw-1"]').trigger('click')
    await flushPromises()
    expect(api.count('DELETE /api/rules/kw-1')).toBe(1)
  })

  it('盲测采样率支持读取、预设快捷切换与自定义百分比保存', async () => {
    const api = await mountConfig({
      [SAMPLING]: { body: { blind_sample_rate: 0.05 } },
      'PUT /api/config/sampling': { body: { blind_sample_rate: 0.1, saved: true } },
    })
    const input = wrapper!.get('[data-testid="sampling-percent-input"] input').element as HTMLInputElement
    expect(input.value).toBe('5.00')

    await wrapper!.get('[data-testid="sampling-preset-10"]').trigger('click')
    await flushPromises()
    const put = api.calls.find((c) => c.method === 'PUT' && c.path === '/api/config/sampling')
    expect(put).toBeTruthy()
    expect(put!.headers.get('X-DeLens-CSRF')).toBe('1')
    expect(put!.body).toEqual({ blind_sample_rate: 0.1 })
    expect(input.value).toBe('10.00')
  })
})

describe('配置页：规则自动 ID 与批量添加', () => {
  function setValue(sel: string, v: string) {
    const el = document.querySelector(sel) as HTMLInputElement | HTMLTextAreaElement
    el.value = v
    el.dispatchEvent(new Event('input'))
  }

  it('新建规则的 ID 由前端按内容自动生成，且相同内容幂等', async () => {
    const api = await mountConfig({})
    await wrapper!.get('[data-testid="create-rule"]').trigger('click')
    await flushPromises()
    setValue('[data-testid="rule-pattern"]', ' 游戏 ')
    await flushPromises()
    ;(document.querySelector('[data-testid="rule-save"]') as HTMLButtonElement).click()
    await flushPromises()
    const call = api.calls.find((c) => c.method === 'PUT')
    expect(call, '应发出 PUT').toBeTruthy()
    const body = call!.body as { id: string; pattern: string }
    expect(body.id).toMatch(/^kw-[0-9a-z]+$/)
    expect(body.pattern).toBe('游戏')
  })

  it('批量添加：切分、去重、跳过已存在，并通过导入接口一次提交', async () => {
    const api = await mountConfig({ 'POST /api/config/import': { body: { dry_run: false, version: 3, summary: {} } } })
    await wrapper!.get('[data-testid="batch-rule"]').trigger('click')
    await flushPromises()
    // “攻击”已存在（kw-1），“游戏”重复一次（忽略大小写无关），共 3 个新词。
    setValue('[data-testid="batch-text"]', '游戏\n工资, 攻击、彩票\n游戏')
    await flushPromises()
    expect(document.querySelector('[data-testid="batch-summary"]')!.textContent).toContain('将添加 3 条')
    expect(document.querySelector('[data-testid="batch-summary"]')!.textContent).toContain('已存在 1 条')
    ;(document.querySelector('[data-testid="batch-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/config/import')).toBe(1)
    const call = api.calls.find((c) => c.method === 'POST')!
    const sent = call.body as { rules: { pattern: string; kind: string }[] }
    expect(sent.rules.map((r) => r.pattern)).toEqual(['游戏', '工资', '彩票'])
    expect(sent.rules.every((r) => r.kind === 'keyword')).toBe(true)
  })

  const existingRule = { id: 'kw-1', kind: 'keyword', pattern: '攻击', enabled: true, category_code: '', priority: 5 }
  // 别处刚加入的同名规则：id 与前端生成的不同（如 CLI 导入），靠内容比对识别。
  const addedElsewhere = { id: 'cli-game', kind: 'keyword', pattern: '游戏', enabled: false, category_code: 'other', priority: 9 }

  function rulesAfterFirstLoad() {
    let n = 0
    return () => ({ body: { rules: ++n <= 1 ? [existingRule] : [existingRule, addedElsewhere] } })
  }

  it('批量添加提交前重新拉取规则，不覆盖别处刚加入的同名关键词', async () => {
    const api = await mountConfig({
      [RULES]: rulesAfterFirstLoad(),
      'POST /api/config/import': { body: { dry_run: false, version: 3, summary: {} } },
    })
    await wrapper!.get('[data-testid="batch-rule"]').trigger('click')
    await flushPromises()
    setValue('[data-testid="batch-text"]', '游戏\n工资')
    await flushPromises()
    // 打开时的列表里还没有“游戏”，所以界面上显示将添加 2 条。
    expect(document.querySelector('[data-testid="batch-summary"]')!.textContent).toContain('将添加 2 条')
    ;(document.querySelector('[data-testid="batch-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    const call = api.calls.find((c) => c.method === 'POST')!
    const sent = call.body as { rules: { pattern: string }[] }
    // 重新拉取后发现“游戏”已存在，只提交“工资”。
    expect(sent.rules.map((r) => r.pattern)).toEqual(['工资'])
  })

  it('重新拉取后发现全部已存在时不发导入请求并提示', async () => {
    const api = await mountConfig({
      [RULES]: rulesAfterFirstLoad(),
      'POST /api/config/import': { body: { dry_run: false, version: 3, summary: {} } },
    })
    await wrapper!.get('[data-testid="batch-rule"]').trigger('click')
    await flushPromises()
    setValue('[data-testid="batch-text"]', '游戏')
    await flushPromises()
    ;(document.querySelector('[data-testid="batch-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/config/import')).toBe(0)
    expect(document.body.textContent).toContain('刚刚已被他处添加')
  })

  it('批量导入失败时展示全部问题且不关闭对话框', async () => {
    await mountConfig({
      'POST /api/config/import': {
        status: 400,
        body: { error: { code: 'invalid_config_file', message: '配置文件未通过格式校验' }, problems: ['rules[1]：模式不能为空'] },
      },
    })
    await wrapper!.get('[data-testid="batch-rule"]').trigger('click')
    await flushPromises()
    setValue('[data-testid="batch-text"]', '工资')
    await flushPromises()
    ;(document.querySelector('[data-testid="batch-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(document.querySelector('[data-testid="batch-problems"]')!.textContent).toContain('模式不能为空')
    expect(document.querySelector('[data-testid="batch-text"]')).toBeTruthy()
  })

  it('空输入时批量添加按钮不可用', async () => {
    await mountConfig()
    await wrapper!.get('[data-testid="batch-rule"]').trigger('click')
    await flushPromises()
    const btn = document.querySelector('[data-testid="batch-submit"]') as HTMLButtonElement
    expect(btn.disabled).toBe(true)
  })})
describe('配置页：分类动态表单、自动 code 与全局注入模式', () => {
  function setVal(sel: string, v: string) {
    const el = document.querySelector(sel) as HTMLInputElement | HTMLTextAreaElement
    expect(el, `应找到元素 ${sel}`).toBeTruthy()
    el.value = v
    el.dispatchEvent(new Event('input'))
  }

  it('新建分类默认自动生成合法 code，支持可选展开手动修改', async () => {
    const api = await mountConfig({
      'POST /api/categories': { body: { saved: true, category: {} } },
    }, 'categories')
    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()

    setVal('[data-testid="category-name"]', '欺诈风险')
    setVal('[data-testid="category-criteria"]', '判断内容是否涉及欺诈。')
    await flushPromises()
    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    expect(api.count('POST /api/categories')).toBe(1)
    const body = api.calls.find((c) => c.method === 'POST')!.body as { code: string; inject: boolean; question: Record<string, unknown>; backfill: unknown }
    expect(body.code).toMatch(/^cat_[a-z0-9]{8}$/)
    expect(body.inject).toBe(true)
    expect(body.backfill).toBeNull()
    expect(body.question).not.toHaveProperty('yes_label')
  })

  it('categorical 动态表单保存 [{value, description}] 并保留 bool 值类型', async () => {
    const api = await mountConfig({
      'POST /api/categories': { body: { saved: true, category: {} } },
    }, 'categories')
    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()

    ;(document.querySelector('[data-testid="category-kind"] input[value="categorical"]') as HTMLInputElement).click()
    await flushPromises()

    setVal('[data-testid="category-name"]', '主题分类')
    setVal('[data-testid="category-criteria"]', '判断内容属于哪种风险主题。')
    // 动态添加选项行（默认已有 2 行，再追加 1 行）
    setVal('[data-testid="option-value-0"]', 'safe')
    setVal('[data-testid="option-desc-0"]', '安全内容')
    setVal('[data-testid="option-value-1"]', 'true')
    setVal('[data-testid="option-desc-1"]', '布尔选项')
    ;(document.querySelector('[data-testid="option-add"]') as HTMLButtonElement).click()
    await flushPromises()
    setVal('[data-testid="option-value-2"]', 'scam')
    setVal('[data-testid="option-desc-2"]', '诈骗引流')
    await flushPromises()

    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    const body = api.calls.find((c) => c.method === 'POST')!.body as { question: { options: { value: unknown; description?: string }[] } }
    expect(body.question.options).toEqual([
      { value: 'safe', description: '安全内容' },
      { value: true, description: '布尔选项' },
      { value: 'scam', description: '诈骗引流' },
    ])
  })

  it('ordinal 动态表单保存 [{label, description}] 对象数组', async () => {
    const api = await mountConfig({
      'POST /api/categories': { body: { saved: true, category: {} } },
    }, 'categories')
    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()

    ;(document.querySelector('[data-testid="category-kind"] input[value="ordinal"]') as HTMLInputElement).click()
    await flushPromises()

    setVal('[data-testid="category-name"]', '严重程度')
    setVal('[data-testid="category-criteria"]', '按严重程度分级。')
    setVal('[data-testid="level-label-0"]', '无')
    setVal('[data-testid="level-desc-0"]', '安全')
    setVal('[data-testid="level-label-1"]', '严重')
    setVal('[data-testid="level-desc-1"]', '需拦截')
    await flushPromises()

    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    const body = api.calls.find((c) => c.method === 'POST')!.body as { question: { levels: { label: string; description?: string }[] } }
    expect(body.question.levels).toEqual([
      { label: '无', description: '安全' },
      { label: '严重', description: '需拦截' },
    ])
  })

  it('编辑已有 categorical 分类保留原有 description 与 bool 值类型', async () => {
    const existing = {
      code: 'cat1', name: '现有分类', criteria: '判断主题', enabled: true, inject: true, priority: 1, degrade: 'open',
      kind: 'categorical',
      question: {
        options: [
          { value: '低', description: '低风险描述' },
          { value: true, description: '布尔选项描述' },
        ],
      },
      backfill: null,
    }
    const api = await mountConfig({
      [CATS]: { body: { categories: [existing] } },
      'PUT /api/categories/cat1': { body: { saved: true, category: {} } },
    }, 'categories')

    await wrapper!.get('[data-testid="edit-category-cat1"]').trigger('click')
    await flushPromises()

    ;(document.querySelector('[data-testid="option-add"]') as HTMLButtonElement).click()
    await flushPromises()
    setVal('[data-testid="option-value-2"]', '新选项')
    await flushPromises()
    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    const body = api.calls.find((c) => c.method === 'PUT')!.body as { question: { options: { value: unknown; description?: string }[] } }
    expect(body.question.options[0]).toMatchObject({ value: '低', description: '低风险描述' })
    expect(body.question.options[1]).toMatchObject({ value: true, description: '布尔选项描述' })
    expect(body.question.options[2]).toMatchObject({ value: '新选项' })
  })

  it('全局注入模式可在管理端切换为 replace 并提交 PUT /api/config/injection-mode', async () => {
    const api = await mountConfig({
      'PUT /api/config/injection-mode': { body: { injection_mode: 'replace', saved: true } },
    }, 'categories')
    const replaceRadio = wrapper!.element.querySelector('[data-testid="injection-mode-group"] input[value="replace"]') as HTMLInputElement
    expect(replaceRadio, '全局模式切换器').toBeTruthy()
    replaceRadio.click()
    await flushPromises()
    const put = api.calls.find((c) => c.method === 'PUT' && c.path === '/api/config/injection-mode')
    expect(put).toBeTruthy()
    expect(put!.body).toEqual({ injection_mode: 'replace' })
  })

  it('全局注入模式可切换为 full_replace 并展示完全替换说明', async () => {
    const api = await mountConfig({
      'PUT /api/config/injection-mode': { body: { injection_mode: 'full_replace', saved: true } },
    }, 'categories')
    const radio = wrapper!.element.querySelector('[data-testid="injection-mode-group"] input[value="full_replace"]') as HTMLInputElement
    expect(radio, '完全替换选项').toBeTruthy()
    radio.click()
    await flushPromises()
    const put = api.calls.find((c) => c.method === 'PUT' && c.path === '/api/config/injection-mode')
    expect(put!.body).toEqual({ injection_mode: 'full_replace' })
    expect(wrapper!.get('[data-testid="injection-strategy-card"]').text()).toContain('允许合成')
  })

  it('回填映射区可绑定观测到的调用方目标题并提交完整 backfill', async () => {
    const api = await mountConfig({
      [OBSERVED]: {
        body: {
          observed_questions: [
            { protocol: 'decisions', question_id: 'caller_q1', kind: 'binary', source_type: 'predicate', option_count: 0, level_count: 0, first_seen_at: '2026-11-30T10:00:00Z', last_seen_at: '2026-11-30T11:00:00Z' },
          ],
        },
      },
      'POST /api/categories': { body: { saved: true, category: {} } },
    }, 'categories')

    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()
    setVal('[data-testid="category-name"]', '涉诈拦截')
    setVal('[data-testid="category-criteria"]', '判断是否涉诈。')
    // 开启回填映射
    ;(document.querySelector('[data-testid="category-backfill-toggle"] input') as HTMLInputElement).click()
    await flushPromises()
    // 选中观测到的目标题
    const targetSel = wrapper!.findAllComponents(ElSelect).find((c) => c.attributes('data-testid') === 'backfill-target-id')
    expect(targetSel, '回填目标题选择器').toBeTruthy()
    targetSel!.vm.$emit('update:modelValue', 'caller_q1')
    await flushPromises()

    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    const body = api.calls.find((c) => c.method === 'POST')!.body as { backfill: { target: { id: string }; trigger: { min_probability: number }; high_risk: { probability: number }; safe: { probability: number } } }
    expect(body.backfill).toEqual({
      target: { id: 'caller_q1' },
      trigger: { min_probability: 0.8 },
      high_risk: { probability: 1 },
      safe: { probability: 0 },
    })
  })

  it('编辑 inject=false 的分类不写入默认选项，且编辑已有字符串 "true" 选项不篡改为布尔', async () => {
    const labelOnly = {
      code: 'tag_cat', name: '纯归类', criteria: '', enabled: true, inject: false, priority: 0, degrade: 'open',
      kind: 'categorical', question: {}, backfill: null,
    }
    const strTrueCat = {
      code: 'str_true', name: '字符串布尔区分', criteria: '判定', enabled: true, inject: true, priority: 1, degrade: 'open',
      kind: 'categorical', question: { options: [{ value: 'true', description: '字符串真' }] }, backfill: null,
    }
    const api = await mountConfig({
      [CATS]: { body: { categories: [labelOnly, strTrueCat] } },
      'PUT /api/categories/tag_cat': { body: { saved: true, category: {} } },
      'PUT /api/categories/str_true': { body: { saved: true, category: {} } },
    }, 'categories')

    await wrapper!.get('[data-testid="edit-category-tag_cat"]').trigger('click')
    await flushPromises()
    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()
    const put1 = api.calls.find((c) => c.path === '/api/categories/tag_cat')!.body as { question: Record<string, unknown>; inject: boolean }
    expect(put1.inject).toBe(false)
    expect(put1.question).toEqual({})

    await wrapper!.get('[data-testid="edit-category-str_true"]').trigger('click')
    await flushPromises()
    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()
    const put2 = api.calls.find((c) => c.path === '/api/categories/str_true')!.body as { question: { options: { value: unknown }[] } }
    expect(put2.question.options[0].value).toBe('true')
    expect(typeof put2.question.options[0].value).toBe('string')
  })

  it('支持跨类型回填：选中异类观测目标自动切换目标类型并提交 target.kind（categorical -> binary）', async () => {
    const api = await mountConfig({
      [OBSERVED]: {
        body: {
          observed_questions: [
            { protocol: 'systemone', question_id: 'is_risky', kind: 'binary', source_type: 'noul', option_count: 0, level_count: 0, first_seen_at: '2026-12-07T08:00:00Z', last_seen_at: '2026-12-07T09:00:00Z' },
          ],
        },
      },
      'POST /api/categories': { body: { saved: true, category: {} } },
    }, 'categories')

    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()
    setVal('[data-testid="category-name"]', '内容风险细分类')
    setVal('[data-testid="category-criteria"]', '判断具体风险类型')
    // 切换分类类型为 categorical（默认带 safe / risk 选项）
    ;(document.querySelector('[data-testid="category-kind"] input[value="categorical"]') as HTMLInputElement).click()
    await flushPromises()

    // 开启回填映射并选中 binary 观测目标 is_risky
    ;(document.querySelector('[data-testid="category-backfill-toggle"] input') as HTMLInputElement).click()
    await flushPromises()
    const targetSel = wrapper!.findAllComponents(ElSelect).find((c) => c.attributes('data-testid') === 'backfill-target-id')
    expect(targetSel).toBeTruthy()
    targetSel!.vm.$emit('update:modelValue', 'is_risky')
    targetSel!.vm.$emit('change', 'is_risky')
    await flushPromises()

    // 目标类型选择器应自动识别为 binary 并展示目标二元回填区
    expect(document.querySelector('[data-testid="backfill-target-kind"]')).toBeTruthy()
    expect(document.querySelector('[data-testid="backfill-target-binary"]')).toBeTruthy()

    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    const body = api.calls.find((c) => c.method === 'POST')!.body as {
      kind: string
      backfill: {
        target: { id: string; kind?: string }
        trigger: { values: unknown[] }
        high_risk: { probability: number }
        safe: { probability: number }
      }
    }
    expect(body.kind).toBe('categorical')
    expect(body.backfill).toEqual({
      target: { id: 'is_risky', kind: 'binary' },
      trigger: { values: ['risk'] },
      high_risk: { probability: 1 },
      safe: { probability: 0 },
    })
  })

  it('支持编辑与保存跨类型回填（binary -> ordinal 与 binary -> categorical 布尔/字符串）', async () => {
    const existingBinToOrd = {
      code: 'fraud_to_score',
      name: '欺诈转等级',
      criteria: '是否涉诈',
      enabled: true,
      inject: true,
      priority: 10,
      degrade: 'close',
      kind: 'binary',
      question: {},
      backfill: {
        target: { id: 'risk_score', kind: 'ordinal' },
        trigger: { min_probability: 0.7 },
        high_risk: { level: 3 },
        safe: { level: 0 },
      },
    }
    const api = await mountConfig({
      [CATS]: { body: { categories: [existingBinToOrd] } },
      [OBSERVED]: {
        body: {
          observed_questions: [
            { protocol: 'decisions', question_id: 'risk_score', kind: 'ordinal', source_type: 'score', option_count: 0, level_count: 4, first_seen_at: '2026-12-07T08:00:00Z', last_seen_at: '2026-12-07T09:00:00Z' },
          ],
        },
      },
      'PUT /api/categories/fraud_to_score': { body: { saved: true, category: {} } },
    }, 'categories')

    // 列表角色列应标明跨类型映射
    expect(wrapper!.text()).toContain('binary→ordinal')

    // 打开编辑弹窗后，level=3 不得被源 binary 的空 levelRows 夹紧为 0
    await wrapper!.get('[data-testid="edit-category-fraud_to_score"]').trigger('click')
    await flushPromises()
    expect(document.querySelector('[data-testid="backfill-target-ordinal"]')).toBeTruthy()
    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    const put = api.calls.find((c) => c.method === 'PUT' && c.path === '/api/categories/fraud_to_score')!.body as {
      backfill: { target: { id: string; kind?: string }; high_risk: { level: number }; safe: { level: number } }
    }
    expect(put.backfill.target).toEqual({ id: 'risk_score', kind: 'ordinal' })
    expect(put.backfill.high_risk).toEqual({ level: 3 })
    expect(put.backfill.safe).toEqual({ level: 0 })

    // 切换目标类型为 categorical 并分别测试布尔 true 与字符串 "allow"
    await wrapper!.get('[data-testid="edit-category-fraud_to_score"]').trigger('click')
    await flushPromises()
    const kindSel = wrapper!.findAllComponents(ElSelect).find((c) => c.attributes('data-testid') === 'backfill-target-kind')
    expect(kindSel).toBeTruthy()
    kindSel!.vm.$emit('update:modelValue', 'categorical')
    await flushPromises()
    expect(document.querySelector('[data-testid="backfill-target-categorical"]')).toBeTruthy()
    const highTypeSel = wrapper!.findAllComponents(ElSelect).find((c) => c.attributes('data-testid') === 'backfill-cat-high-type')
    highTypeSel!.vm.$emit('update:modelValue', 'boolean')
    await flushPromises()
    setVal('[data-testid="backfill-cat-safe"]', 'allow')
    await flushPromises()
    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    const puts = api.calls.filter((c) => c.method === 'PUT' && c.path === '/api/categories/fraud_to_score')
    expect(puts.length).toBe(2)
    const put2 = puts[1]!.body as {
      backfill: { target: { id: string; kind?: string }; high_risk: { selected: unknown }; safe: { selected: unknown } }
    }
    expect(put2.backfill.target).toEqual({ id: 'risk_score', kind: 'categorical' })
    expect(put2.backfill.high_risk).toEqual({ selected: true })
    expect(put2.backfill.safe).toEqual({ selected: 'allow' })
  })

  it('新建布尔选项 categorical 开启回填自动保留 boolean 类型；切换源分类类型不清空已填目标回填值且保留原目标类型', async () => {
    const api = await mountConfig({
      [OBSERVED]: {
        body: {
          observed_questions: [
            { protocol: 'decisions', question_id: 'dup_q', kind: 'binary', source_type: 'predicate', option_count: 0, level_count: 0, first_seen_at: '2026-12-07T08:00:00Z', last_seen_at: '2026-12-07T09:00:00Z' },
            { protocol: 'decisions', question_id: 'dup_q', kind: 'ordinal', source_type: 'score', option_count: 0, level_count: 4, first_seen_at: '2026-12-07T08:00:00Z', last_seen_at: '2026-12-07T09:05:00Z' },
          ],
        },
      },
      'POST /api/categories': { body: { saved: true, category: {} } },
    }, 'categories')

    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()
    setVal('[data-testid="category-name"]', '布尔选项测试')
    setVal('[data-testid="category-criteria"]', '判断布尔')
    ;(document.querySelector('[data-testid="category-kind"] input[value="categorical"]') as HTMLInputElement).click()
    await flushPromises()
    setVal('[data-testid="option-value-0"]', 'false')
    setVal('[data-testid="option-value-1"]', 'true')
    await flushPromises()
    // 开启回填：应自动推断 high_risk=true(bool)、safe=false(bool)
    ;(document.querySelector('[data-testid="category-backfill-toggle"] input') as HTMLInputElement).click()
    await flushPromises()
    const targetSel = wrapper!.findAllComponents(ElSelect).find((c) => c.attributes('data-testid') === 'backfill-target-id')
    targetSel!.vm.$emit('update:modelValue', 'bool_choice')
    await flushPromises()
    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    const post1 = api.calls.find((c) => c.method === 'POST')!.body as {
      backfill: { high_risk: { selected: unknown }; safe: { selected: unknown } }
    }
    expect(post1.backfill.high_risk.selected).toBe(true)
    expect(post1.backfill.safe.selected).toBe(false)

    // 测试同名不同 kind 观测目标（dup_q 的 ordinal 项）+ 切换源类型为 ordinal 后目标值与目标类型仍保留
    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()
    setVal('[data-testid="category-name"]', '同名多类型测试')
    setVal('[data-testid="category-criteria"]', '判断')
    ;(document.querySelector('[data-testid="category-backfill-toggle"] input') as HTMLInputElement).click()
    await flushPromises()
    const targetSel2 = wrapper!.findAllComponents(ElSelect).find((c) => c.attributes('data-testid') === 'backfill-target-id')
    // 选中复合键 dup_q\u0000ordinal（同名不同 kind 的第二项）
    targetSel2!.vm.$emit('update:modelValue', 'dup_q\u0000ordinal')
    await flushPromises()
    expect(document.querySelector('[data-testid="backfill-target-ordinal"]')).toBeTruthy()
    const ordHighInput = document.querySelector('[data-testid="backfill-ord-high"] input') as HTMLInputElement
    ordHighInput.value = '3'
    ordHighInput.dispatchEvent(new Event('input'))
    ordHighInput.dispatchEvent(new Event('change'))
    await flushPromises()

    // 切换源分类类型为 categorical，已选的 dup_q + 目标类型 ordinal + level=3 均不得丢失
    ;(document.querySelector('[data-testid="category-kind"] input[value="categorical"]') as HTMLInputElement).click()
    await flushPromises()
    expect(document.querySelector('[data-testid="backfill-target-ordinal"]')).toBeTruthy()
    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    const posts = api.calls.filter((c) => c.method === 'POST')
    expect(posts.length).toBe(2)
    const post2 = posts[1]!.body as {
      kind: string
      backfill: { target: { id: string; kind?: string }; high_risk: { level: number } }
    }
    expect(post2.kind).toBe('categorical')
    expect(post2.backfill.target).toEqual({ id: 'dup_q', kind: 'ordinal' })
    expect(post2.backfill.high_risk.level).toBe(3)

    // 校验拦截：目标为 categorical 且未填高风险选项值时不发 POST
    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()
    setVal('[data-testid="category-name"]', '空目标选项拦截')
    setVal('[data-testid="category-criteria"]', '判断')
    ;(document.querySelector('[data-testid="category-backfill-toggle"] input') as HTMLInputElement).click()
    await flushPromises()
    const targetSel3 = wrapper!.findAllComponents(ElSelect).find((c) => c.attributes('data-testid') === 'backfill-target-id')
    targetSel3!.vm.$emit('update:modelValue', 'q_empty_opt')
    const kindSel3 = wrapper!.findAllComponents(ElSelect).find((c) => c.attributes('data-testid') === 'backfill-target-kind')
    kindSel3!.vm.$emit('update:modelValue', 'categorical')
    await flushPromises()
    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.calls.filter((c) => c.method === 'POST').length).toBe(2)
  })
})

async function openImportDialog(text: string) {
  await wrapper!.get('[data-testid="open-import"]').trigger('click')
  await flushPromises()
  const ta = document.querySelector('textarea') as HTMLTextAreaElement
  ta.value = text
  ta.dispatchEvent(new Event('input'))
  await flushPromises()
}

describe('配置页：生效状态与导入导出', () => {
  it('展示已提交与生效版本', async () => {
    await mountConfig({}, 'transfer')
    expect(wrapper!.get('[data-testid="committed-version"]').text()).toBe('2')
    expect(wrapper!.get('[data-testid="snapshot-version"]').text()).toBe('2')
  })

  it('dry-run 预览不写库', async () => {
    const api = await mountConfig({
      'POST /api/config/import?dry_run=true': {
        body: { dry_run: true, valid: true, preview: { rules: { added: 1, updated_or_same: 0, deleted: 0 } } },
      },
    }, 'transfer')
    await openImportDialog('{"rules": []}')
;(document.querySelector('[data-testid="import-dryrun"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(document.querySelector('[data-testid="import-preview"]')).toBeTruthy()
    expect(api.calls.filter((c) => c.method === 'POST')).toHaveLength(1)
  })

  it('导入失败展示全部问题', async () => {
    await mountConfig({
      'POST /api/config/import?dry_run=true': {
        status: 400,
        body: { error: { code: 'invalid_config_file', message: '配置文件未通过格式校验' }, problems: ['rules：键重复'] },
      },
    }, 'transfer')
    await openImportDialog('{"rules": [], "rules": []}')
;(document.querySelector('[data-testid="import-dryrun"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(document.querySelector('[data-testid="import-problems"]')!.textContent).toContain('键重复')
  })
})

// ---- 规则表单：类型文案、分类快速创建、校验 ----
describe('配置页：规则表单', () => {
  async function openCreate(extra: Record<string, MockReply | MockHandler> = {}) {
    const api = await mountConfig(extra)
    await wrapper!.get('[data-testid="create-rule"]').trigger('click')
    await flushPromises()
    return api
  }
  function field(sel: string) {
    return document.querySelector(sel) as HTMLInputElement | HTMLTextAreaElement
  }
  function typeInto(sel: string, v: string) {
    const el = field(sel)
    el.value = v
    el.dispatchEvent(new Event('input'))
  }
  function pickKind(kind: string) {
    ;(document.querySelector(`[data-testid="rule-kind"] input[value="${kind}"]`) as HTMLInputElement).click()
  }
  // 模拟在分类下拉里选中/输入一个值（jsdom 里难以驱动真实的下拉面板）。
  async function chooseCategory(code: string) {
    const sel = wrapper!.findAllComponents(ElSelect)[0]
    sel.vm.$emit('update:modelValue', code)
    sel.vm.$emit('change', code)
    await flushPromises()
  }

  it('标签与占位提示随类型变化', async () => {
    await openCreate()
    expect(document.body.textContent).toContain('触发关键词')
    expect(field('[data-testid="rule-pattern"]').placeholder).toContain('游戏')
    pickKind('regex')
    await flushPromises()
    expect(document.body.textContent).toContain('正则表达式')
    pickKind('allow')
    await flushPromises()
    expect(document.body.textContent).toContain('豁免词')
    expect(field('[data-testid="rule-pattern"]').placeholder).toContain('官方客服')
  })

  it('白名单类型隐藏风险分类与优先级，其他类型显示', async () => {
    await openCreate()
    expect(document.querySelector('[data-testid="rule-category"]')).toBeTruthy()
    expect(document.querySelector('[data-testid="rule-priority"]')).toBeTruthy()
    pickKind('allow')
    await flushPromises()
    expect(document.querySelector('[data-testid="rule-category"]')).toBeNull()
    expect(document.querySelector('[data-testid="rule-priority"]')).toBeNull()
  })

  it('新建时不显示 ID 输入框，编辑时只读显示 ID', async () => {
    await openCreate()
    expect(document.querySelector('[data-testid="rule-id"]')).toBeNull()
    ;(document.querySelector('.el-dialog__headerbtn') as HTMLButtonElement).click()
    await flushPromises()
    await wrapper!.get('[data-testid="edit-rule-kw-1"]').trigger('click')
    await flushPromises()
    expect(document.querySelector('[data-testid="rule-id"]')!.textContent).toBe('kw-1')
  })

  it('内容为空时前端提示，不发请求', async () => {
    const api = await openCreate()
    ;(document.querySelector('[data-testid="rule-save"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(document.body.textContent).toContain('触发关键词不能为空')
    expect(api.calls.some((c) => c.method === 'PUT')).toBe(false)
  })

  it('相同内容（含首尾空格）已存在时提示，不发请求', async () => {
    // 先新建一次，取得前端算出的 ID；再让列表里存在这条规则，重复新建应被拦截。
    const api = await openCreate()
    typeInto('[data-testid="rule-pattern"]', '新词')
    await flushPromises()
    ;(document.querySelector('[data-testid="rule-save"]') as HTMLButtonElement).click()
    await flushPromises()
    const id = (api.calls.find((c) => c.method === 'PUT')!.body as { id: string }).id
    wrapper!.unmount()
    document.body.innerHTML = ''
    vi.unstubAllGlobals()
    const api2 = await mountConfig({
      [RULES]: { body: { rules: [{ id, kind: 'keyword', pattern: '新词', enabled: true, category_code: '', priority: 0 }] } },
    })
    await wrapper!.get('[data-testid="create-rule"]').trigger('click')
    await flushPromises()
    typeInto('[data-testid="rule-pattern"]', ' 新词 ')
    await flushPromises()
    ;(document.querySelector('[data-testid="rule-save"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(document.body.textContent).toContain('已存在相同内容的规则')
    expect(api2.calls.some((c) => c.method === 'PUT')).toBe(false)
  })

  it('选中已有分类：不弹确认，不创建', async () => {
    const confirm = vi.spyOn(ElMessageBox, 'confirm')
    const api = await openCreate({
      [CATS]: { body: { categories: [{ code: 'fraud', name: '欺诈', criteria: 'c', enabled: true, priority: 0, degrade: 'open', kind: 'binary', question: {}, backfill: null }] } },
    })
    await chooseCategory('fraud')
    expect(confirm).not.toHaveBeenCalled()
    expect(api.calls.some((c) => c.method === 'POST')).toBe(false)
  })

  it('输入不存在的分类并确认后：创建仅规则归类分类（inject=false），并写入规则', async () => {
    vi.spyOn(ElMessageBox, 'confirm').mockResolvedValue('confirm' as never)
    vi.spyOn(ElMessage, 'success').mockReturnValue(undefined as never)
    const api = await openCreate({ 'POST /api/categories': { body: { saved: true, category: {} } } })
    typeInto('[data-testid="rule-pattern"]', '游戏')
    await flushPromises()
    await chooseCategory('game_risk')
    expect(ElMessageBox.confirm).toHaveBeenCalledTimes(1)
    const created = api.calls.find((c) => c.method === 'POST' && c.path === '/api/categories')!
    expect(created.body).toMatchObject({ code: 'game_risk', enabled: true, inject: false, criteria: '', kind: 'binary', degrade: 'open', backfill: null })
    // 创建后重新加载分类列表。
    expect(api.count('GET /api/categories')).toBeGreaterThanOrEqual(2)
    ;(document.querySelector('[data-testid="rule-save"]') as HTMLButtonElement).click()
    await flushPromises()
    const put = api.calls.find((c) => c.method === 'PUT')!
    expect((put.body as { category_code: string }).category_code).toBe('game_risk')
  })

  it('取消创建分类：不发请求，且清空已选分类', async () => {
    vi.spyOn(ElMessageBox, 'confirm').mockRejectedValue('cancel')
    const api = await openCreate()
    typeInto('[data-testid="rule-pattern"]', '游戏')
    await flushPromises()
    await chooseCategory('game_risk')
    expect(api.calls.some((c) => c.method === 'POST')).toBe(false)
    ;(document.querySelector('[data-testid="rule-save"]') as HTMLButtonElement).click()
    await flushPromises()
    const put = api.calls.find((c) => c.method === 'PUT')!
    expect((put.body as { category_code: string }).category_code).toBe('')
  })

  it('分类 code 格式不合法：直接报错，不弹确认也不创建', async () => {
    const confirm = vi.spyOn(ElMessageBox, 'confirm')
    const error = vi.spyOn(ElMessage, 'error').mockReturnValue(undefined as never)
    const api = await openCreate()
    await chooseCategory('Bad-Code')
    expect(error).toHaveBeenCalled()
    expect(confirm).not.toHaveBeenCalled()
    expect(api.calls.some((c) => c.method === 'POST')).toBe(false)
  })

  it('创建分类失败：提示错误并清空已选分类', async () => {
    vi.spyOn(ElMessageBox, 'confirm').mockResolvedValue('confirm' as never)
    const error = vi.spyOn(ElMessage, 'error').mockReturnValue(undefined as never)
    const api = await openCreate({
      'POST /api/categories': { status: 400, body: { error: { code: 'invalid_category', message: '分类未通过校验' } } },
    })
    typeInto('[data-testid="rule-pattern"]', '游戏')
    await flushPromises()
    await chooseCategory('game_risk')
    expect(error).toHaveBeenCalled()
    ;(document.querySelector('[data-testid="rule-save"]') as HTMLButtonElement).click()
    await flushPromises()
    const put = api.calls.find((c) => c.method === 'PUT')!
    expect((put.body as { category_code: string }).category_code).toBe('')
  })

  it('单个关键词表单输入换行时拒绝保存并引导使用批量添加', async () => {
    const api = await openCreate()
    typeInto('[data-testid="rule-pattern"]', '游戏\n手游')
    await flushPromises()
    ;(document.querySelector('[data-testid="rule-save"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.calls.some((c) => c.method === 'PUT')).toBe(false)
    expect(document.body.textContent).toContain('批量添加关键词')
  })
})

describe('配置页：规则列表', () => {
  it('搜索按 id / 内容 / 分类过滤', async () => {
    await mountConfig({
      [RULES]: { body: { rules: [
        { id: 'kw-1', kind: 'keyword', pattern: '攻击', enabled: true, category_code: '', priority: 5 },
        { id: 'kw-2', kind: 'keyword', pattern: '赌博', enabled: true, category_code: 'gambling', priority: 1 },
      ] } },
    })
    const input = document.querySelector('input[aria-label="搜索规则"]') as HTMLInputElement
    input.value = 'gambling'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    expect(wrapper!.find('.rule-row-kw-2').exists()).toBe(true)
    expect(wrapper!.find('.rule-row-kw-1').exists()).toBe(false)
  })

  it('点击状态标签切换启用并保存', async () => {
    const api = await mountConfig({ 'PUT /api/rules/kw-1': { body: { saved: true, rule: {} } } })
    await wrapper!.get('.rule-row-kw-1 .el-tag').trigger('click')
    await flushPromises()
    const put = api.calls.find((c) => c.method === 'PUT')!
    expect(put.body).toMatchObject({ id: 'kw-1', enabled: false })
  })
})

describe('配置页：批量添加（分类与默认值）', () => {
  function setValue(sel: string, v: string) {
    const el = document.querySelector(sel) as HTMLInputElement | HTMLTextAreaElement
    el.value = v
    el.dispatchEvent(new Event('input'))
  }

  it('批量添加整批共用分类、优先级与启用状态；新分类先确认创建', async () => {
    vi.spyOn(ElMessageBox, 'confirm').mockResolvedValue('confirm' as never)
    vi.spyOn(ElMessage, 'success').mockReturnValue(undefined as never)
    const api = await mountConfig({
      'POST /api/categories': { body: { saved: true, category: {} } },
      'POST /api/config/import': { body: { dry_run: false, version: 3, summary: {} } },
    })
    await wrapper!.get('[data-testid="batch-rule"]').trigger('click')
    await flushPromises()
    setValue('[data-testid="batch-text"]', '游戏\n工资')
    await flushPromises()
    const sel = wrapper!.findAllComponents(ElSelect)[0]
    sel.vm.$emit('update:modelValue', 'game_risk')
    sel.vm.$emit('change', 'game_risk')
    await flushPromises()
    expect(api.calls.some((c) => c.method === 'POST' && c.path === '/api/categories')).toBe(true)
    ;(document.querySelector('[data-testid="batch-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    const imp = api.calls.find((c) => c.path === '/api/config/import')!
    const rules = (imp.body as { rules: { category_code: string; enabled: boolean; priority: number }[] }).rules
    expect(rules).toHaveLength(2)
    expect(rules.every((r) => r.category_code === 'game_risk' && r.enabled === true && r.priority === 0)).toBe(true)
  })

  it('批量添加的导入请求不带 prune，且不是 dry-run', async () => {
    const api = await mountConfig({ 'POST /api/config/import': { body: { dry_run: false, version: 3, summary: {} } } })
    await wrapper!.get('[data-testid="batch-rule"]').trigger('click')
    await flushPromises()
    setValue('[data-testid="batch-text"]', '工资')
    await flushPromises()
    ;(document.querySelector('[data-testid="batch-submit"]') as HTMLButtonElement).click()
    await flushPromises()
    const imp = api.calls.find((c) => c.path.startsWith('/api/config/import'))!
    expect(imp.path).toBe('/api/config/import')
  })

  it('同一批里大小写不同的重复词只算一条', async () => {
    await mountConfig()
    await wrapper!.get('[data-testid="batch-rule"]').trigger('click')
    await flushPromises()
    setValue('[data-testid="batch-text"]', 'Game\ngame\nGAME')
    await flushPromises()
    expect(document.querySelector('[data-testid="batch-summary"]')!.textContent).toContain('将添加 1 条')
  })
})

// ---- 问题档案 ----
describe('配置页：问题档案', () => {
  const profile = { protocol: 'systemone', question_id: '1001', kind: 'binary', safe: { probability: 0.1 } }

  it('只显示问题档案，不显示分类', async () => {
    await mountConfig({ [PROFS]: { body: { profiles: [profile] } } }, 'profiles')
    expect(wrapper!.find('[data-testid="profiles-section"]').exists()).toBe(true)
    expect(wrapper!.find('[data-testid="categories-section"]').exists()).toBe(false)
    expect(wrapper!.get('.profile-row-1001').text()).toContain('1001')
  })

  it('新建档案：题号为空时不提交，填写后 PUT /api/profiles', async () => {
    vi.spyOn(ElMessage, 'error').mockReturnValue(undefined as never)
    const api = await mountConfig({ 'PUT /api/profiles': { body: { saved: true } } }, 'profiles')
    await wrapper!.get('[data-testid="create-profile"]').trigger('click')
    await flushPromises()
    ;(document.querySelector('[data-testid="profile-save"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.calls.some((c) => c.method === 'PUT')).toBe(false)

    const qid = document.querySelector('[data-testid="profile-question-id"]') as HTMLInputElement
    qid.value = '2002'
    qid.dispatchEvent(new Event('input'))
    await flushPromises()
    ;(document.querySelector('[data-testid="profile-save"]') as HTMLButtonElement).click()
    await flushPromises()
    const put = api.calls.find((c) => c.method === 'PUT')!
    expect(put.body).toMatchObject({ protocol: 'systemone', question_id: '2002', kind: 'binary' })
  })

  it('切换标准类型会重置安全值的形状', async () => {
    const api = await mountConfig({ 'PUT /api/profiles': { body: { saved: true } } }, 'profiles')
    await wrapper!.get('[data-testid="create-profile"]').trigger('click')
    await flushPromises()
    const qid = document.querySelector('[data-testid="profile-question-id"]') as HTMLInputElement
    qid.value = '3003'
    qid.dispatchEvent(new Event('input'))
    ;(document.querySelectorAll('.el-dialog .el-radio-group')[1].querySelector('input[value="ordinal"]') as HTMLInputElement).click()
    await flushPromises()
    ;(document.querySelector('[data-testid="profile-save"]') as HTMLButtonElement).click()
    await flushPromises()
    const put = api.calls.find((c) => c.method === 'PUT')!
    expect(put.body).toMatchObject({ question_id: '3003', kind: 'ordinal', safe: { level: 0 } })
  })

  it('列表展示安全值与允许合成', async () => {
    await mountConfig({
      [PROFS]: {
        body: {
          profiles: [
            { protocol: 'systemone', question_id: 'p1', kind: 'binary', safe: { probability: 0.1 }, synthesize: true },
            { protocol: 'decisions', question_id: 'p2', kind: 'categorical', safe: { selected: false }, synthesize: false },
          ],
        },
      },
    }, 'profiles')
    const r1 = wrapper!.get('.profile-row-p1').text()
    expect(r1).toContain('概率 0.1')
    expect(r1).toContain('允许')
    expect(wrapper!.get('.profile-row-p2').text()).toContain('选中 false（布尔）')
  })

  it('新建档案可开启允许合成并保存布尔选中值', async () => {
    const api = await mountConfig({ 'PUT /api/profiles': { body: { saved: true } } }, 'profiles')
    await wrapper!.get('[data-testid="create-profile"]').trigger('click')
    await flushPromises()
    ;(document.querySelectorAll('.el-dialog .el-radio-group')[0].querySelector('input[value="decisions"]') as HTMLInputElement).click()
    const qid = document.querySelector('[data-testid="profile-question-id"]') as HTMLInputElement
    qid.value = 'flag_q'
    qid.dispatchEvent(new Event('input'))
    ;(document.querySelectorAll('.el-dialog .el-radio-group')[1].querySelector('input[value="categorical"]') as HTMLInputElement).click()
    await flushPromises()
    const selects = wrapper!.findAllComponents(ElSelect)
    const typeSel = selects.find((c) => c.attributes('data-testid') === 'profile-selected-type')!
    typeSel.vm.$emit('update:modelValue', 'boolean')
    await flushPromises()
    const boolSel = wrapper!.findAllComponents(ElSelect).find((c) => c.attributes('data-testid') === 'profile-selected-bool')!
    boolSel.vm.$emit('update:modelValue', 'false')
    ;(document.querySelector('[data-testid="profile-synthesize"]') as HTMLElement).click()
    await flushPromises()
    ;(document.querySelector('[data-testid="profile-save"]') as HTMLButtonElement).click()
    await flushPromises()
    const put = api.calls.find((c) => c.method === 'PUT')!
    expect(put.body).toEqual({ protocol: 'decisions', question_id: 'flag_q', kind: 'categorical', safe: { selected: false }, synthesize: true })
  })

  it('覆盖情况视图按分类接管、档案合成与照常上送推断答案来源', async () => {
    const obs = (id: string) => ({ protocol: 'systemone', question_id: id, kind: 'binary', source_type: 'noul', option_count: 0, level_count: 0, first_seen_at: '2026-12-01T10:00:00Z', last_seen_at: '2026-12-01T11:00:00Z' })
    await mountConfig({
      [OBSERVED]: { body: { observed_questions: [obs('q_take'), obs('q_syn'), obs('q_off'), obs('q_none')] } },
      [CATS]: {
        body: {
          categories: [{
            code: 'fraud', name: '欺诈', criteria: 'c', enabled: true, inject: true, priority: 1, degrade: 'open', kind: 'binary', question: {},
            backfill: { trigger: { min_probability: 0.8 }, target: { id: 'q_take' }, high_risk: { probability: 1 }, safe: { probability: 0 } },
          }],
        },
      },
      [PROFS]: {
        body: {
          profiles: [
            { protocol: 'systemone', question_id: 'q_syn', kind: 'binary', safe: { probability: 0 }, synthesize: true },
            { protocol: 'systemone', question_id: 'q_off', kind: 'binary', safe: { probability: 0 }, synthesize: false },
          ],
        },
      },
    }, 'profiles')
    const cov = wrapper!.get('[data-testid="profile-coverage"]')
    expect(cov.get('.coverage-row-q_take').text()).toContain('分类接管')
    expect(cov.get('.coverage-row-q_take').text()).toContain('欺诈')
    expect(cov.get('.coverage-row-q_syn').text()).toContain('档案合成')
    expect(cov.get('.coverage-row-q_off').text()).toContain('档案未开启')
    expect(cov.get('.coverage-row-q_none').text()).toContain('无问题档案')
    expect(cov.get('[data-testid="profile-coverage-summary"]').text()).toContain('照常上送 2')

    await cov.get('.coverage-row-q_none [data-testid="coverage-create-profile"]').trigger('click')
    await flushPromises()
    const qid = document.querySelector('[data-testid="profile-question-id"]') as HTMLInputElement
    expect(qid.value).toBe('q_none')
  })

  it('问题档案支持通过观测目标题下拉框快速填充协议、题号与类型', async () => {
    const api = await mountConfig({
      [OBSERVED]: {
        body: {
          observed_questions: [
            { protocol: 'decisions', question_id: 'obs_q9', kind: 'ordinal', source_type: 'score', option_count: 0, level_count: 4, first_seen_at: '2026-11-30T10:00:00Z', last_seen_at: '2026-11-30T11:00:00Z' },
          ],
        },
      },
      'PUT /api/profiles': { body: { saved: true } },
    }, 'profiles')

    await wrapper!.get('[data-testid="create-profile"]').trigger('click')
    await flushPromises()
    const obsSel = wrapper!.findAllComponents(ElSelect).find((c) => c.attributes('data-testid') === 'profile-observed-select')
    expect(obsSel, '问题档案观测下拉框').toBeTruthy()
    obsSel!.vm.$emit('update:modelValue', 'decisions/ordinal/obs_q9')
    obsSel!.vm.$emit('change', 'decisions/ordinal/obs_q9')
    await flushPromises()
    ;(document.querySelector('[data-testid="profile-save"]') as HTMLButtonElement).click()
    await flushPromises()
    const put = api.calls.find((c) => c.method === 'PUT')!
    expect(put.body).toMatchObject({ protocol: 'decisions', question_id: 'obs_q9', source_type: 'score', kind: 'ordinal', safe: { level: 0 } })
  })
})

// ---- 分类 ----
describe('配置页：分类列表', () => {
  it('只显示分类，不显示问题档案；停用状态可见', async () => {
    await mountConfig({
      [CATS]: { body: { categories: [{ code: 'draft', name: '草稿', criteria: 'c', enabled: false, priority: 0, degrade: 'close', kind: 'binary', question: {}, backfill: null }] } },
    }, 'categories')
    expect(wrapper!.find('[data-testid="profiles-section"]').exists()).toBe(false)
    const row = wrapper!.get('.category-row-draft').text()
    expect(row).toContain('停用')
    expect(row).toContain('Fail-Close')
  })

  it('保存时 code 或名称为空不提交', async () => {
    vi.spyOn(ElMessage, 'error').mockReturnValue(undefined as never)
    const api = await mountConfig({}, 'categories')
    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()
    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(ElMessage.error).toHaveBeenCalled()
    expect(api.calls.some((c) => c.method === 'POST')).toBe(false)
  })
})

// ---- 导入导出 ----
describe('配置页：导入导出对话框', () => {
  async function openImport(text: string) {
    await wrapper!.get('[data-testid="open-import"]').trigger('click')
    await flushPromises()
    const ta = document.querySelector('textarea') as HTMLTextAreaElement
    ta.value = text
    ta.dispatchEvent(new Event('input'))
    await flushPromises()
  }

  it('页面内不直接展示导入文本框，点击按钮后才出现', async () => {
    await mountConfig({}, 'transfer')
    expect(document.querySelector('[data-testid="import-text"]')).toBeNull()
    await wrapper!.get('[data-testid="open-import"]').trigger('click')
    await flushPromises()
    expect(document.querySelector('[data-testid="import-text"]')).toBeTruthy()
  })

  it('文本为空时两个导入按钮都不可用', async () => {
    await mountConfig({}, 'transfer')
    await wrapper!.get('[data-testid="open-import"]').trigger('click')
    await flushPromises()
    expect((document.querySelector('[data-testid="import-dryrun"]') as HTMLButtonElement).disabled).toBe(true)
    expect((document.querySelector('[data-testid="import-apply"]') as HTMLButtonElement).disabled).toBe(true)
  })

  it('实际导入：不带 dry_run，勾选 prune 时带 prune=true，并展示汇总', async () => {
    const api = await mountConfig({
      'POST /api/config/import?prune=true': { body: { dry_run: false, version: 5, summary: { rules: { changed: 2, deleted: 1 } } } },
    }, 'transfer')
    await openImport('{"rules": []}')
    ;(document.querySelector('[data-testid="import-prune"] input') as HTMLInputElement).click()
    await flushPromises()
    ;(document.querySelector('[data-testid="import-apply"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(api.count('POST /api/config/import?prune=true')).toBe(1)
    expect(document.querySelector('[data-testid="import-summary"]')).toBeTruthy()
    expect(document.body.textContent).toContain('导入完成（配置版本 5）')
  })

  it('再次打开导入对话框会清空上次的结果与错误', async () => {
    await mountConfig({
      'POST /api/config/import?dry_run=true': { body: { dry_run: true, valid: true, preview: { rules: { added: 1, updated_or_same: 0, deleted: 0 } } } },
    }, 'transfer')
    await openImport('{"rules": []}')
    ;(document.querySelector('[data-testid="import-dryrun"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(document.querySelector('[data-testid="import-preview"]')).toBeTruthy()
    ;(document.querySelector('.el-dialog__headerbtn') as HTMLButtonElement).click()
    await flushPromises()
    await wrapper!.get('[data-testid="open-import"]').trigger('click')
    await flushPromises()
    expect(document.querySelector('[data-testid="import-preview"]')).toBeNull()
  })

  it('导出：打开对话框后点击下载才触发导出端点', async () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    await mountConfig({}, 'transfer')
    await wrapper!.get('[data-testid="open-export"]').trigger('click')
    await flushPromises()
    expect(open).not.toHaveBeenCalled()
    ;(document.querySelector('[data-testid="export"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(open).toHaveBeenCalledWith('/api/config/export', '_blank')
  })
})