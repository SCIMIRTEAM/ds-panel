import { expect, test, type Page } from '@playwright/test'
import { readFileSync } from 'node:fs'

const theme = JSON.parse(readFileSync('../extensions/samples/theme.json', 'utf8'))
const endpoint = { id: 'ep-main', name: '主站端点', baseUrl: 'https://upstream.example.test', status: 'enabled', allowLocal: false }

async function mockColors(page: Page) {
  const hits = await page.evaluate(() => {
    const found = new Set<string>()
    for (const el of document.querySelectorAll('*')) {
      for (const pseudo of [null, '::before', '::after']) {
        const style = getComputedStyle(el, pseudo)
        for (const paint of [style.color, style.backgroundColor, style.borderTopColor]) {
          if (/^rgba?\(255, 81, 75[,)]/.test(paint)) found.add(paint)
        }
      }
    }
    return [...found]
  })
  expect(hits).toEqual([])
}

test.use({ reducedMotion: 'reduce' })

test('upstream form test connection and persisted catalog pull reason', async ({ page }) => {
  let lastError: Record<string, unknown> | null = { code: 'upstream_unrecognized', stage: 'groups', message: '上游返回无法识别' }
  let testMode: 'fail' | 'ok' = 'fail'
  let pullFails = true
  let pullCalls = 0
  const testBodies: Record<string, unknown>[] = []
  const saveBodies: Record<string, unknown>[] = []

  const account = {
    id: 'acc-1', name: '财务主站', pluginId: 'mofang-finance', status: 'enabled', syncMinutes: 15,
    version: 3, serviceCount: 0,
    mofang: { endpointId: 'ep-main', endpointName: '主站端点', username: 'memberA', apiMode: 'auto', timeoutSeconds: 15, secretConfigured: true },
  }
  const catalogItem = { remoteSku: '101', name: '云主机基础款', group: '云服务器', costs: { month: '2000' }, stock: -1, available: true }
  const directory = () => ({
    revision: lastError || pullFails ? '' : 'rev-1', fetchedAt: undefined,
    items: lastError || pullFails ? [] : [catalogItem], imported: {}, groups: [],
    history: [], lastError,
  })

  await page.route('**/api/v1/**', async route => {
    const req = route.request()
    const path = new URL(req.url()).pathname.slice('/api/v1/'.length)
    const body = req.method() === 'POST' ? (req.postDataJSON() as Record<string, unknown>) : null
    switch (path) {
      case 'auth/session':
        return route.fulfill({ json: {
          site: '测试站', mode: 'demo', currency: 'CNY', timezone: 'Asia/Shanghai', csrf: 'test-csrf',
          account: { id: 'u1', name: '管理员', roles: ['admin'], permissions: ['catalog.manage', 'overview.read'], recent: true },
        } })
      case 'admin/appearance':
        return route.fulfill({ json: { theme, slots: [] } })
      case 'admin/upstreams':
        if (req.method() === 'POST') saveBodies.push(body ?? {})
        return route.fulfill({ json: {
          upstreams: [{ ...account, lastCatalogError: lastError ?? undefined }], plugins: [], endpoints: [endpoint],
          mockAllowed: true, localAllowed: true, canManageEndpoints: true,
        } })
      case 'admin/upstreams/test':
        testBodies.push(body ?? {})
        return testMode === 'ok'
          ? route.fulfill({ json: { ok: true, groups: 67, products: 366 } })
          : route.fulfill({ json: { ok: false, message: '登录失败', category: 'auth_failed', stage: 'login' } })
      case 'admin/catalog':
        return route.fulfill({ json: { directory: directory() } })
      case 'admin/catalog/pull': {
        pullCalls++
        if (pullFails) return route.fulfill({ status: 502, json: { error: 'catalog_failed', message: '上游返回无法识别', category: 'upstream_unrecognized', stage: 'groups' } })
        return route.fulfill({ json: {} })
      }
      default:
        return route.fulfill({ json: {} })
    }
  })

  await page.goto('/admin/upstreams')
  await expect(page.getByText('上次拉取失败：上游返回无法识别')).toBeVisible()
  await page.reload()
  await expect(page.getByText('上次拉取失败：上游返回无法识别')).toBeVisible()

  // Test connection with unsaved form secret: failure reason then success overview.
  await page.getByRole('button', { name: '编辑账号' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toBeVisible()
  const secretField = dialog.getByLabel('接口密钥', { exact: true })
  await secretField.fill('unsaved-secret-value')
  const testBtn = dialog.getByRole('button', { name: '测试连接' })
  await testBtn.click()
  await expect(dialog.getByRole('alert')).toHaveText('登录失败')
  testMode = 'ok'
  await testBtn.click()
  await expect(dialog.getByRole('status')).toContainText('连接成功：67 个分组，366 件商品')
  expect(testBodies.length).toBe(2)
  expect(testBodies[0].apiSecret).toBe('unsaved-secret-value')
  expect(testBodies[0].endpointId).toBe('ep-main')
  expect(testBodies[0].username).toBe('memberA')
  expect(saveBodies).toEqual([])
  await mockColors(page)
  await page.getByRole('button', { name: '关闭弹层' }).click()

  // Catalog import sheet: failed pull shows concrete reason and never marks cache empty success.
  await page.getByRole('button', { name: '拉取商品', exact: true }).first().click()
  const importSheet = page.getByRole('dialog')
  await expect(importSheet.getByRole('alert')).toContainText('上游返回无法识别')
  await page.reload()
  // Re-open import after refresh: persisted lastError still visible.
  await expect(page.getByText('上次拉取失败：上游返回无法识别')).toBeVisible()
  await page.getByRole('button', { name: '拉取商品', exact: true }).first().click()
  const reopened = page.getByRole('dialog')
  await expect(reopened.getByRole('alert')).toBeVisible()

  // Clear failure and verify a complete catalog can load afterwards.
  pullFails = false
  lastError = null
  await reopened.getByRole('button', { name: /拉取商品|重新拉取/ }).click()
  await expect(reopened.getByText('云主机基础款')).toBeVisible()
  expect(pullCalls).toBeGreaterThanOrEqual(3)
  await mockColors(page)
})
