import { expect, type Page } from '@playwright/test'

export const fixtureBuild = ['build', '-tags=ds_panel_browser_fixture', '-o']
export const fixtureServe = (addr = '127.0.0.1:0') => [
  'serve', '--tls-mode', 'auto', '--http-listen', addr, '--https-listen', '127.0.0.1:0',
]
export const secureLogin = /^https:\/\/panel\.example\.test:\d+\/login$/

export async function bindDomain(page: Page) {
  const button = page.getByRole('button', { name: '检测并开启 HTTPS' })
  await expect(button).toBeDisabled()
  await page.getByLabel('站点域名', { exact: true }).fill('panel.example.test')
  await button.click()
  await expect(page.getByText(/HTTPS 已验证/)).toBeVisible()
}
