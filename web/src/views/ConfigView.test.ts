import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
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

describe('配置页：分类编辑（B2 类型保真）', () => {
  // B2：保存 categorical 分类时，options 必须是 [{value, description}] 对象数组，
  // 而非字符串数组——与后端 risk.QuestionDef 的 JSON 形状一致。
  it('categorical 分类保存时 options 为对象数组', async () => {
    const api = await mountConfig({
      'POST /api/categories': { body: { saved: true, category: {} } },
    })
    // 打开新建分类对话框，切换类型为 categorical。
    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()
    const dialog = document.body
    const kindSelect = dialog.querySelector('[data-testid="category-kind"]') as HTMLSelectElement
    expect(kindSelect, '类型选择器').toBeTruthy()
    kindSelect.value = 'categorical'
    kindSelect.dispatchEvent(new Event('change'))
    await flushPromises()

    // 填写 code/name，选项输入逗号分隔文本。
    ;(dialog.querySelector('[data-testid="category-code"]') as HTMLInputElement).value = 'testcat'
    ;(dialog.querySelector('[data-testid="category-code"]') as HTMLInputElement).dispatchEvent(new Event('input'))
    ;(dialog.querySelector('[data-testid="category-name"]') as HTMLInputElement).value = '测试分类'
    ;(dialog.querySelector('[data-testid="category-name"]') as HTMLInputElement).dispatchEvent(new Event('input'))
    await flushPromises()

    const optionsInput = dialog.querySelector('[data-testid="category-options"]') as HTMLInputElement
    expect(optionsInput, '选项输入框').toBeTruthy()
    optionsInput.value = '低, 中, 高'
    optionsInput.dispatchEvent(new Event('input'))
    await flushPromises()

    ;(dialog.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    expect(api.count('POST /api/categories')).toBe(1)
    const call = api.calls.find((c) => c.method === 'POST')!
    const body = call.body as { question?: { options?: unknown[] } }
    expect(Array.isArray(body.question?.options)).toBe(true)
    // 每个选项必须是对象（含 value 字段），不是裸字符串。
    for (const opt of body.question!.options!) {
      expect(typeof opt).toBe('object')
      expect(opt).toHaveProperty('value')
    }
    expect((body.question!.options as { value: unknown }[]).map((o) => o.value)).toEqual(['低', '中', '高'])
  })

  it('ordinal 分类保存时 levels 为对象数组', async () => {
    const api = await mountConfig({
      'POST /api/categories': { body: { saved: true, category: {} } },
    })
    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()
    const dialog = document.body
    const kindSelect = dialog.querySelector('[data-testid="category-kind"]') as HTMLSelectElement
    kindSelect.value = 'ordinal'
    kindSelect.dispatchEvent(new Event('change'))
    await flushPromises()

    ;(dialog.querySelector('[data-testid="category-code"]') as HTMLInputElement).value = 'lvl'
    ;(dialog.querySelector('[data-testid="category-code"]') as HTMLInputElement).dispatchEvent(new Event('input'))
    ;(dialog.querySelector('[data-testid="category-name"]') as HTMLInputElement).value = '等级分类'
    ;(dialog.querySelector('[data-testid="category-name"]') as HTMLInputElement).dispatchEvent(new Event('input'))
    await flushPromises()

    const levelsInput = dialog.querySelector('[data-testid="category-levels"]') as HTMLInputElement
    expect(levelsInput, '等级输入框').toBeTruthy()
    levelsInput.value = '低, 中, 高'
    levelsInput.dispatchEvent(new Event('input'))
    await flushPromises()

    ;(dialog.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    const call = api.calls.find((c) => c.method === 'POST')!
    const body = call.body as { question?: { levels?: unknown[] } }
    expect(Array.isArray(body.question?.levels)).toBe(true)
    for (const lv of body.question!.levels!) {
      expect(typeof lv).toBe('object')
      expect(lv).toHaveProperty('label')
    }
    expect((body.question!.levels as { label: unknown }[]).map((o) => o.label)).toEqual(['低', '中', '高'])
  })

  // B2：binary 分类无附加 question 字段（后端 QuestionDef 对 binary 为空），
  // 前端不得虚构 yes_label/no_label 字段。
  it('binary 分类保存时 question 不含虚构字段', async () => {
    const api = await mountConfig({
      'POST /api/categories': { body: { saved: true, category: {} } },
    })
    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()
    const dialog = document.body
    ;(dialog.querySelector('[data-testid="category-code"]') as HTMLInputElement).value = 'bincat'
    ;(dialog.querySelector('[data-testid="category-code"]') as HTMLInputElement).dispatchEvent(new Event('input'))
    ;(dialog.querySelector('[data-testid="category-name"]') as HTMLInputElement).value = '二元分类'
    ;(dialog.querySelector('[data-testid="category-name"]') as HTMLInputElement).dispatchEvent(new Event('input'))
    await flushPromises()
    ;(dialog.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    const call = api.calls.find((c) => c.method === 'POST')!
    const body = call.body as { question?: Record<string, unknown> }
    expect(body.question ?? {}).not.toHaveProperty('yes_label')
    expect(body.question ?? {}).not.toHaveProperty('no_label')
  })
})

describe('配置页：分类编辑数据保真（复审发现）', () => {
  // 编辑已有 categorical 分类时：修改选项文本不得丢失各选项已有的 description，
  // 且 bool 类型的选项值不得被字符串化（spec 复审发现编辑路径数据损失）。
  it('编辑选项时保留已有 description 与 bool 值类型', async () => {
    const existing = {
      code: 'cat1', name: '现有分类', criteria: 'c', enabled: true, priority: 1, degrade: 'open',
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
    })

    // 打开编辑对话框（点击该行的编辑按钮）。
    const editBtn = wrapper!.get('[data-testid="category-row-cat1"]').findAll('button').find((b) => b.text() === '编辑')!
    await editBtn.trigger('click')
    await flushPromises()

    const optionsInput = document.querySelector('[data-testid="category-options"]') as HTMLInputElement
    expect(optionsInput, '选项输入框').toBeTruthy()
    // 初始文本应呈现两个选项的值；bool true 以 "true" 文本呈现。
    expect(optionsInput.value).toContain('低')

    // 用户只追加一个选项，不改动已有文本。
    optionsInput.value = '低, true, 新选项'
    optionsInput.dispatchEvent(new Event('input'))
    await flushPromises()
    ;(document.querySelector('[data-testid="category-save"]') as HTMLButtonElement).click()
    await flushPromises()

    const call = api.calls.find((c) => c.method === 'PUT')!
    const body = call.body as { question?: { options?: { value: unknown; description?: string }[] } }
    const opts = body.question!.options!
    // "低" 仍保留原 description；"true" 文本还原为 bool true 且保留 description。
    expect(opts[0]).toMatchObject({ value: '低', description: '低风险描述' })
    expect(opts[1]).toMatchObject({ value: true, description: '布尔选项描述' })
    // 新增选项没有 description。
    expect(opts[2]).toMatchObject({ value: '新选项' })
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
    expect(wrapper!.find('[data-testid="import-preview"]').exists()).toBe(true)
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
