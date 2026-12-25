import react from '@vitejs/plugin-react'
import { defineConfig } from 'vitest/config'

const api = 'http://127.0.0.1:18080'

export default defineConfig({
  plugins: [react()],
  // The content security policy allows no data: addresses, so nothing is put inline.
  build: { assetsInlineLimit: 0 },
  // The API and the pages share one origin, also while developing.
  server: { host: '127.0.0.1', port: 18082, proxy: { '/v1': api, '/openapi.yaml': api } },
  test: { environment: 'jsdom', setupFiles: 'src/test/setup.ts', restoreMocks: true, testTimeout: 30_000 },
})
