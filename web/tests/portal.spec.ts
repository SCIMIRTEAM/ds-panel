import { expect, test, type Page } from '@playwright/test'
import { readFileSync } from 'node:fs'

test.use({ reducedMotion: 'reduce' })

const createdAt = '2026-01-01T10:00:00Z'
const order = {
  name: '通用计算', orderNo: 'DS' + '1'.repeat(32), payState: 'unpaid', deliveryState: 'waiting',
  currency: 'CNY', amountMinor: '120000', createdAt, expiresAt: createdAt, userId: '1'.repeat(36),
}
const viewports = [
  { width: 1440, height: 900, x: 284, y: 88 },
  { width: 768, height: 1024, x: 248, y: 80 },
  { width: 390, height: 844, x: 16, y: 72 },
]

async function mockPortal(page: Page) {
  const theme = JSON.parse(readFileSync('../extensions/samples/theme.json', 'utf8'))
  const responses: Record<string, unknown> = {
    'auth/session': {
      site: '测试站点', mode: 'demo', currency: 'CNY', timezone: 'Asia/Shanghai', demoPaymentAllowed: true,
      account: { id: '1', name: '测试用户', email: 'user@example.invalid', roles: ['user'], permissions: ['orders.read', 'order.summary'] },
    },
    appearance: { slots: [{ pluginId: 'sample', slot: 'portal.service.summary', label: '实例统计', view: 'badge' }] },
    'admin/appearance': { slots: [], theme },
    products: { catalog: { products: [{ id: '1', name: '云服务器', sku: 'S1', optionsSchema: {}, prices: [{ ...order, cycle: 'month', renewMinor: '1000' }] }] } },
    services: { services: [] }, tickets: { tickets: [] },
    'me/wallet': { wallet: { balanceMinor: '0', heldMinor: '0', availableMinor: '0', entries: [] } },
    'payments/channels': { channels: [] },
    'payments/checkout': { payment: { ...order, state: 'pending', orderPayState: 'unpaid', channelName: '测试渠道' } },
    'orders/payments': { payments: [], refunds: [] },
  }
  await page.route('**/api/v1/**', route => {
    const url = new URL(route.request().url())
    const path = url.pathname.slice('/api/v1/'.length)
    if (path === 'orders' || path === 'admin/orders') {
      const count = Number(url.searchParams.get('offset')) ? 0 : 30
      return route.fulfill({ json: { orders: Array.from({ length: count }, (_, id) => ({ ...order, id })) } })
    }
    return route.fulfill({ json: responses[path] ?? {} })
  })
}

for (const colorScheme of ['light', 'dark'] as const) {
  test('portal titles, filters and responsive tables · ' + colorScheme, async ({ page }) => {
    await page.emulateMedia({ colorScheme })
    await mockPortal(page)
    for (const path of ['/services', '/shop', '/orders', '/admin/orders', '/tickets', '/wallet', '/account', '/checkout/demo/1']) {
      await page.goto(path)
      const title = page.locator('main .page-header h1')
      await expect(title).toBeVisible()
      await expect(page.locator('main .eyebrow')).toHaveCount(0)
      const orders = path.endsWith('/orders')
      if (orders) await expect(page.locator('tbody tr')).toHaveCount(30)
      if (path === '/services') await expect(page.getByText('实例统计')).toBeVisible()
      for (const { width, height, x, y } of viewports) {
        await page.setViewportSize({ width, height })
        await expect(page.locator('.sidebar')).toHaveCount(width >= 768 ? 1 : 0)
        expect(await title.boundingBox(), path).toMatchObject({ x, y, height: 28 })
        const header = page.locator('main .page-header')
        const gap = await header.evaluate(el => el.nextElementSibling!.getBoundingClientRect().top - el.getBoundingClientRect().bottom)
        expect(gap, path).toBe(width < 768 ? 16 : 20)
        const bar = page.locator('.filter-bar')
        const fields = await bar.locator('.well, select, button').evaluateAll(nodes => nodes.map(n => n.getBoundingClientRect().toJSON()))
        for (const field of fields) expect(field.height, path).toBe(width < 768 ? 44 : 40)
        if (orders || path === '/services' || path === '/tickets') {
          const submit = fields.at(-1)
          if (width === 390) expect(submit.width).toBe(fields[0].width)
          else expect(submit.y, path).toBe(fields.at(-2).y)
        }
        if (orders) {
          const cell = page.locator('tbody td').first()
          if (width === 1440) {
            await expect(cell).toHaveCSS('padding', '14px 16px')
            if (path === '/admin/orders') {
              const timeBox = await page.locator('tbody td[data-label="创建时间"]').first().boundingBox()
              expect(timeBox!.width).toBeGreaterThanOrEqual(150)
            }
          } else await expect(cell).toHaveCSS('display', 'grid')
        }
        if (path === '/shop') await expect(page.getByRole('button', { name: '选择配置' })).toHaveCSS('height', width < 768 ? '44px' : '40px')
        expect(await page.evaluate(() => document.documentElement.scrollWidth), path).toBe(width)
      }
    }
  })
}

test('both order lists allow paging back from an empty last page', async ({ page }) => {
  await mockPortal(page)
  for (const path of ['/orders', '/admin/orders']) {
    await page.goto(path)
    await page.getByRole('button', { name: '下一页' }).click()
    await expect(page.getByText('暂无匹配订单')).toBeVisible()
    await expect(page.locator('.pager')).toContainText('第 2 页')
    await page.getByRole('button', { name: '上一页' }).click()
    await expect(page.locator('.pager')).toContainText('第 1 页')
  }
})

test('ticket and installation file pickers show Chinese labels and the selected filename', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await mockPortal(page)
  await page.route('**/api/v1/install/status', route => route.fulfill({ json: { phase: 'checking', csrf: 'test' } }))
  await page.route('**/api/v1/install/checks', route => route.fulfill({ json: {
    external: true, origin: 'http://127.0.0.1:4302', checks: [{ id: 'database', title: '数据库', status: 'pass', reason: '连接正常' }],
  } }))
  for (const path of ['/tickets', '/install']) {
    await page.goto(path)
    if (path === '/tickets') await page.getByRole('button', { name: '新建工单' }).click()
    else {
      await expect(page.locator('[data-check] .badge')).toHaveText('通过')
      await page.getByRole('button', { name: '配置数据库' }).click()
      await page.getByRole('radio', { name: '外部数据库' }).check()
    }
    await expect(page.getByText('未选择文件')).toBeVisible()
    await expect(page.locator('input[type=file]')).toBeHidden()
    const selected = page.waitForEvent('filechooser')
    await page.getByRole('button', { name: '选择文件' }).click()
    const name = path === '/tickets' ? '说明.txt' : '证书.pem'
    await (await selected).setFiles({ name, mimeType: 'text/plain', buffer: Buffer.from('test') })
    await expect(page.getByText(name)).toBeVisible()
    await expect(page.getByText('未选择文件')).toHaveCount(0)
  }
})
