// Vitest 全局准备：jsdom 缺少 Headless UI（Dialog 等）依赖的浏览器 API，这里补上最小桩。
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}

if (typeof globalThis.ResizeObserver === 'undefined') {
  globalThis.ResizeObserver = ResizeObserverStub
}