import { expect, type Page } from '@playwright/test'

export const fixtureBuild = ['build', '-tags=ds_panel_browser_fixture', '-o']
export const fixtureServe = (addr = '127.0.0.1:0') => [
  'serve', '--tls-mode', 'auto', '--http-listen', addr, '--https-listen', '127.0.0.1:0',
]
export const secureLogin = /^https:\/\/panel\.example\.test:\d+\/login$/

export async function bindDomain(page: Page, adminPath = '/admin') {
  const button = page.getByRole('button', { name: '检测并开启 HTTPS' })
  await expect(button).toBeDisabled()
  await page.getByLabel('站点域名', { exact: true }).fill('panel.example.test')
  await button.click()
  const pathField = page.getByLabel('后台路径', { exact: true })
  await expect(pathField).toBeVisible()
  if (adminPath !== '/admin') await pathField.fill(adminPath)
  await page.getByRole('button', { name: '保存后台路径', exact: true }).click()
  await expect(page.getByText(/HTTPS 已验证/)).toBeVisible()
}

export async function finishInstallToLogin(page: Page, adminPath = '/admin') {
  await expect(page.getByRole('heading', { name: '安装完成' })).toBeVisible({ timeout: 20_000 })
  await expect(page.getByText('管理后台地址', { exact: true })).toBeVisible()
  await expect(page.locator('dd.mono').first()).toContainText(adminPath)
  await page.getByRole('link', { name: '前往前台登录' }).click()
  await expect(page).toHaveURL(secureLogin, { timeout: 20_000 })
}
