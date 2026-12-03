import { writeFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vitest/config'

// The production build is embedded into the Go binary (internal/webui).
const outDir = fileURLToPath(new URL('../internal/webui/dist', import.meta.url))

export default defineConfig({
  plugins: [
    vue(),
    {
      // emptyOutDir clears the directory; restore the tracked keep file.
      name: 'ops-keep-file',
      closeBundle() {
        writeFileSync(`${outDir}/.keep`, '')
      },
    },
  ],
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  build: {
    outDir,
    emptyOutDir: true,
    assetsDir: 'assets',
    chunkSizeWarningLimit: 1500,
  },
  server: {
    host: '127.0.0.1',
    port: 5173,
    strictPort: true,
    proxy: {
      '/api': { target: 'http://127.0.0.1:7790' },
    },
  },
  test: {
    environment: 'node',
    include: ['src/**/*.test.ts', 'scripts/**/*.test.mjs'],
    // Tests read the design tokens as text (src/styles/tokens.test.ts).
    css: { include: [/styles\/tokens\.css/] },
  },
})
