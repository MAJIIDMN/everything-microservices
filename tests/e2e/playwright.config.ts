import { defineConfig } from '@playwright/test'

// The suite knows two addresses and nothing about the stage behind them. `make e2e` starts one.
export default defineConfig({
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: 0, // a test that fails sometimes is a bug
  workers: 4,
  expect: { timeout: 10_000 },
  reporter: [['list']],
  use: {
    baseURL: process.env.BASE_URL ?? 'http://127.0.0.1:18080',
    ignoreHTTPSErrors: true, // see scripts/browsers.sh
    trace: 'retain-on-failure',
  },
})
