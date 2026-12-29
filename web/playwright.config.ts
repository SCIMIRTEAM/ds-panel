import { existsSync } from 'node:fs'
import { chromium, defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: './tests',
  workers: 3,
  use: {
    baseURL: 'http://127.0.0.1:4173',
    channel: process.env.CHROMIUM_PATH || existsSync(chromium.executablePath()) ? undefined : 'chrome',
    launchOptions: { executablePath: process.env.CHROMIUM_PATH },
    trace: 'retain-on-failure',
  },
  webServer: {
    command: 'npm run dev -- --host 127.0.0.1 --port 4173 --strictPort',
    url: 'http://127.0.0.1:4173',
  },
})
