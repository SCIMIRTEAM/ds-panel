import { existsSync } from 'node:fs'
import { chromium, defineConfig } from '@playwright/test'

const port = Number(process.env.PLAYWRIGHT_PORT || 4173)
if (!Number.isInteger(port) || port < 1 || port > 65535) throw new Error('Invalid PLAYWRIGHT_PORT')
const baseURL = `http://127.0.0.1:${port}`

export default defineConfig({
  testDir: './tests',
  workers: process.env.CI ? 2 : 3,
  reporter: process.env.CI ? [['list', { printSteps: false }]] : undefined,
  use: {
    baseURL,
    channel: process.env.CHROMIUM_PATH || existsSync(chromium.executablePath()) ? undefined : 'chrome',
    launchOptions: { args: ['--host-resolver-rules=MAP panel.example.test 127.0.0.1'], executablePath: process.env.CHROMIUM_PATH },
    trace: 'retain-on-failure',
  },
  webServer: {
    command: `npm run dev -- --host 127.0.0.1 --port ${port} --strictPort`,
    url: baseURL,
  },
})
