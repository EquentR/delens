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