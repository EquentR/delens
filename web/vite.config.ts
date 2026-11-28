import { writeFileSync } from 'node:fs'
import { fileURLToPath, URL } from 'node:url'
import vue from '@vitejs/plugin-vue'
import { defineConfig, type Plugin } from 'vitest/config'

// 构建产物输出到 Go 侧内嵌目录（不能叫 dist，避免被忽略规则排除）。
const outDir = fileURLToPath(new URL('../internal/webui/assets', import.meta.url))

// emptyOutDir 会清空输出目录，包括入库的 .gitkeep 占位文件；
// 构建结束后补回，保证未构建/已构建两种状态下 go:embed 都能编译。
function keepPlaceholder(): Plugin {
  return {
    name: 'delens-keep-placeholder',
    apply: 'build',
    closeBundle() {
      writeFileSync(`${outDir}/.gitkeep`, '')
    },
  }
}

// 本机 Go 服务地址；npm run dev 时 /api、/v1、/auth 代理到这里。
const backend = process.env.DELENS_DEV_BACKEND ?? 'http://127.0.0.1:8080'

export default defineConfig({
  plugins: [vue(), keepPlaceholder()],
  build: {
    outDir,
    emptyOutDir: true,
  },
  server: {
    proxy: {
      '/api': backend,
      '/v1': backend,
      '/auth': backend,
    },
  },
  test: {
    environment: 'jsdom',
    include: ['src/**/*.test.ts'],
    setupFiles: ['src/test/setup.ts'],
  },
})
