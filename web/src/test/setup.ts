// Vitest 全局准备：jsdom 缺少 Headless UI（Dialog 等）依赖的浏览器 API，这里补上最小桩。
import { config } from '@vue/test-utils'
import ElementPlus from 'element-plus'

class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}

if (typeof globalThis.ResizeObserver === 'undefined') {
  globalThis.ResizeObserver = ResizeObserverStub
}

// 全局注册 Element Plus：组件测试无需各自挂载插件即可解析 el-table/el-dialog 等组件。
config.global.plugins = [...(config.global.plugins ?? []), ElementPlus]
