// 整页跳转（离开 SPA，前往身份提供方）。独立成模块，便于测试时替换，避免 jsdom 真正导航。
export function redirectTo(url: string): void {
  window.location.assign(url)
}