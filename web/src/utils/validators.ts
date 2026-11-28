// 表单校验：返回中文错误提示，空字符串表示通过。服务端会做权威校验，这里只拦截明显的输入错误。

/** 是否是带主机名的 http(s) 绝对地址。 */
export function isHttpUrl(value: string): boolean {
  try {
    const url = new URL(value)
    return (url.protocol === 'https:' || url.protocol === 'http:') && url.hostname !== ''
  } catch {
    return false
  }
}

export function validateRequired(value: string, label: string): string {
  return value.trim() === '' ? `${label}不能为空` : ''
}

export function validateUrl(value: string, label: string): string {
  const empty = validateRequired(value, label)
  if (empty) return empty
  return isHttpUrl(value.trim()) ? '' : `${label}必须是有效的 http(s) 绝对地址`
}

/** 本地登录名：3–64 字符，仅限字母、数字、点、下划线和连字符（与服务端一致）。 */
export function validateUsername(value: string): string {
  const v = value.trim()
  if (v === '') return '用户名不能为空'
  if (!/^[a-zA-Z0-9_.-]{3,64}$/.test(v)) {
    return '用户名须为 3–64 个字符，仅限字母、数字、点、下划线和连字符'
  }
  return ''
}

/** 本地密码：至少 12 字符、不超过 bcrypt 的 72 字节上限（与服务端一致）。 */
export function validatePassword(value: string): string {
  if (value === '') return '密码不能为空'
  if ([...value].length < 12) return '密码长度须至少 12 个字符'
  if (new TextEncoder().encode(value).length > 72) return '密码长度不能超过 72 字节'
  return ''
}

/** 租户/域约束：为空表示不限制；否则是逗号分隔的 `名称=值1|值2`（ADR-0003 附录 B.4）。 */
export function validateTenantConstraint(value: string): string {
  if (value.trim() === '') return ''
  for (const part of value.split(',')) {
    const [name, ...rest] = part.split('=')
    const values = rest.join('=').split('|').map((v) => v.trim()).filter(Boolean)
    if (rest.length === 0 || !name || name.trim() === '' || /[\s|]/.test(name.trim()) || values.length === 0) {
      return '租户/域约束格式应为“名称=值1|值2”，多个条件以逗号分隔'
    }
  }
  return ''
}