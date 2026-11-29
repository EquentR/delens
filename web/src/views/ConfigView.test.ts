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

const baseRoutes = {
  [RULES]: { body: { rules: [{ id: 'kw-1', kind: 'keyword', pattern: '攻击', enabled: true, category_code: '', priority: 5 }] } },
  [CATS]: { body: { categories: [] } },
  [PROFS]: { body: { profiles: [] } },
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
describe('配置页：分类编辑（B2 类型保真）', () => {
  // B2：保存 categorical 分类时，options 必须是 [{value, description}] 对象数组，
  // 而非字符串数组——与后端 risk.QuestionDef 的 JSON 形状一致。
  it('categorical 分类保存时 options 为对象数组', async () => {
    const api = await mountConfig({
      'POST /api/categories': { body: { saved: true, category: {} } },
    }, 'categories')
    // 打开新建分类对话框，切换类型为 categorical。
    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()
    const dialog = document.body
    const kindRadio = dialog.querySelector('[data-testid="category-kind"] input[value="categorical"]') as HTMLInputElement
    expect(kindRadio, '类型选择器').toBeTruthy()
    kindRadio.click()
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
    }, 'categories')
    await wrapper!.get('[data-testid="create-category"]').trigger('click')
    await flushPromises()
    const dialog = document.body
    const kindRadio = dialog.querySelector('[data-testid="category-kind"] input[value="ordinal"]') as HTMLInputElement
    expect(kindRadio, '类型选择器').toBeTruthy()
    kindRadio.click()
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
    }, 'categories')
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
    }, 'categories')

    // 打开编辑对话框（点击该行的编辑按钮）。
    const editBtn = wrapper!.get('[data-testid="edit-category-cat1"]')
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

  it('输入不存在的分类并确认后：创建停用的二元分类，并写入规则', async () => {
    vi.spyOn(ElMessageBox, 'confirm').mockResolvedValue('confirm' as never)
    vi.spyOn(ElMessage, 'success').mockReturnValue(undefined as never)
    const api = await openCreate({ 'POST /api/categories': { body: { saved: true, category: {} } } })
    typeInto('[data-testid="rule-pattern"]', '游戏')
    await flushPromises()
    await chooseCategory('game_risk')
    expect(ElMessageBox.confirm).toHaveBeenCalledTimes(1)
    const created = api.calls.find((c) => c.method === 'POST' && c.path === '/api/categories')!
    expect(created.body).toMatchObject({ code: 'game_risk', enabled: false, kind: 'binary', degrade: 'open' })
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