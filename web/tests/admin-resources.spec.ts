import { expect, test, type Page } from '@playwright/test'
import { readFileSync } from 'node:fs'

const theme = JSON.parse(readFileSync('../extensions/samples/theme.json', 'utf8'))
const permissions = ['catalog.manage', 'delivery.read', 'order.summary', 'service.manage', 'service.terminate', 'extensions.manage']
const account = { id: '1', name: '资源池', pluginId: 'mock', status: 'enabled', syncMinutes: 15, serviceCount: 1 }
const plugin = {
  pluginId: 'demo.theme', name: '示例主题', kind: 'theme', publisher: '测试站', license: 'MIT', state: 'enabled',
  activeVersion: '1.0.0', themeAreas: ['admin'], lastDurationMs: 0, consecutiveFailures: 0,
  versions: [{
    version: '1.0.0', signatureVerified: true, grants: [],
    manifest: { capabilities: [], hooks: [], events: [], api: '1.0', core: '1.0' },
  }],
}

async function mockAdmin(page: Page) {
  const routes: Record<string, unknown> = {
    'auth/session': {
      site: '测试站', mode: 'demo', currency: 'CNY', timezone: 'Asia/Shanghai',
      account: { id: '1', name: '管理员', roles: ['admin'], permissions, recent: true },
    },
    'admin/appearance': { theme, slots: [] },
    'admin/products': { catalog: { accounts: [account], products: [
      { id: '1', name: '标准云主机', sku: 'CPU-1', status: 'published', optionsSchema: { 区域: ['一区', '二区'] }, prices: [] },
      { id: '2', name: '通用流量包', sku: 'CDN-1', status: 'draft', optionsSchema: {}, prices: [] },
    ] } },
    'admin/upstreams': { upstreams: [account], mockAllowed: true, canManageEndpoints: true },
    'admin/services': { services: [{
      id: '1', name: '标准云主机', status: 'active', serviceNo: 'S01', remoteId: '01', accountName: account.name, pluginId: 'mock',
    }] },
    'admin/operations': { operations: [] },
    'admin/plugins': { plugins: [plugin], endpoints: [], trustKeys: [], demoMode: true },
    'admin/plugins/events': { deliveries: [] },
    'admin/plugins/preview': { theme },
    'admin/plugins/market': { config: { mode: 'offline', catalogKey: '', endpointId: '' }, entries: [
      { ...plugin, id: plugin.pluginId, version: '1.0.0', capabilities: [], compatible: true, publishedAt: '2026-01-01', size: 128 },
    ] },
  }
  await page.route('**/api/v1/**', route => {
    const path = new URL(route.request().url()).pathname.slice('/api/v1/'.length)
    return route.fulfill({ json: routes[path] ?? {} })
  })
}

test.use({ reducedMotion: 'reduce' })
test.beforeEach(async ({ page }) => mockAdmin(page))

for (const colorScheme of ['light', 'dark'] as const) {
  test(`admin resources align across viewports in ${colorScheme} mode`, async ({ page }) => {
    await page.emulateMedia({ colorScheme })
    for (const name of ['products', 'upstreams', 'services', 'plugins', 'market']) {
      await page.goto('/admin/' + (name === 'market' ? 'plugins' : name))
      if (name === 'market') await page.getByRole('radio', { name: '市场' }).check()
      await expect(page.locator('main .badge').first()).toBeVisible()
      const header = page.locator('main .page.stack > .page-header, main.page.stack > .page-header')
      await expect(header).toHaveCount(1)
      for (const [width, height, x, y, gap] of [[390, 844, 16, 72, 16], [768, 1024, 248, 80, 20], [1440, 900, 284, 88, 20]]) {
        await page.setViewportSize({ width, height })
        if (width >= 768) await expect(page.locator('.sidebar')).toBeVisible()
        else await expect(page.locator('.sidebar')).toBeHidden()
        const controlHeight = width === 390 ? 44 : 40
        expect(await header.locator('h1').boundingBox()).toMatchObject({ x, y, height: 28 })
        const box = (await header.boundingBox())!
        expect(await page.locator('main .page-header + *').first().boundingBox()).toMatchObject({ x, y: y + box.height + gap })
        for (const control of await page.locator('main .page-header .pill, main .page-header .pill-link, main .filter-bar select, main .filter-bar button').all()) {
          await expect(control).toHaveCSS('height', controlHeight + 'px')
        }
        for (const badge of await page.locator('main .badge').all()) await expect(badge).toHaveCSS('height', '26px')
        const checks = await page.evaluate(() => {
          const red = new Set<string>()
          for (const node of document.querySelectorAll('*')) {
            for (const pseudo of [null, '::before', '::after']) {
              const css = getComputedStyle(node, pseudo)
              for (const paint of [css.color, css.backgroundColor, css.borderTopColor, css.fill, css.stroke]) {
                if (/^rgba?\(255, 81, 75[,)]/.test(paint)) red.add(paint)
              }
            }
          }
          const badIcons = [...document.querySelectorAll('main svg')]
            .map(s => Number(s.getAttribute('width')))
            .filter(w => ![16, 20, 24].includes(w))
          return { scrollW: document.documentElement.scrollWidth, red: [...red], badIcons }
        })
        expect(checks).toEqual({ scrollW: width, red: [], badIcons: [] })
        if (name === 'products' && width === 1440) {
          const footers = await page.locator('.product-card > footer').all()
          expect((await footers[0].boundingBox())!.y).toBe((await footers[1].boundingBox())!.y)
        }
        if (name === 'services') {
          const select = (await page.locator('.filter-bar select').boundingBox())!
          const button = (await page.locator('.filter-bar button').boundingBox())!
          if (width === 390) expect(button.width).toBe(select.width)
          else expect(button.y).toBe(select.y)
          if (width === 1440) await expect(page.locator('.data-table td').first()).toHaveCSS('padding', '14px 16px')
        }
      }
    }
  })
}

test('Chinese package and catalog pickers show filenames and preview keeps its own theme', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/admin/plugins')
  const dialog = page.getByRole('dialog')
  const click = (name: string) => page.getByRole('button', { name, exact: true }).click()
  async function choose(button: string, name: string) {
    await expect(page.getByText('未选择文件', { exact: true })).toBeVisible()
    const choosing = page.waitForEvent('filechooser')
    await click(button)
    const picker = await choosing
    expect(await picker.element().isVisible()).toBe(false)
    await picker.setFiles({ name, mimeType: 'application/octet-stream', buffer: Buffer.from('sample') })
    await expect(page.getByText(name, { exact: true })).toBeVisible()
  }
  await click('离线导入')
  await choose('选择插件包 ZIP', '插件.zip')
  await click('关闭弹层')
  await click('管理插件')
  await click('安全预览')
  await expect(dialog.getByRole('heading', { name: '主题预览' })).toBeVisible()
  await dialog.getByRole('radio', { name: '深色' }).check()
  await expect(dialog.getByText('卡片圆角')).toBeVisible()
  await click('预览说明')
  await expect(dialog.getByRole('tooltip')).toBeInViewport({ ratio: 1 })
  await page.keyboard.press('Escape')
  await expect(dialog).toBeVisible()
  await click('退出预览')
  await click('关闭弹层')
  await page.getByRole('radio', { name: '市场' }).check()
  await choose('选择目录 JSON', '目录.json')
  await page.getByLabel('选择目录 JSON').setInputFiles({ name: 'catalog.json', mimeType: 'application/json', buffer: Buffer.from('{}') })
  await expect(page.getByText('catalog.json', { exact: true })).toBeVisible()
  await click('市场详情')
  await choose('选择市场 ZIP', '市场.zip')
  await dialog.getByLabel('选择市场 ZIP').setInputFiles({ name: 'theme.zip', mimeType: 'application/zip', buffer: Buffer.from('zip') })
  await expect(dialog.getByText('theme.zip', { exact: true })).toBeVisible()
})
