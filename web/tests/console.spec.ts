import { expect, test, type Page } from '@playwright/test'
import { readFileSync } from 'node:fs'

async function openPage(page: Page, path: string, permissions: string[] = [], theme?: unknown) {
  await page.route('**/api/v1/auth/session', route => route.fulfill({ json: {
    site: '测试站点', mode: 'demo', registration: true, timezone: 'Asia/Shanghai', currency: 'CNY',
    account: path === '/home' ? { id: '1', name: '测试用户', email: 'user@example.invalid', roles: ['user'], permissions } : {},
  } }))
  await page.route('**/api/v1/appearance', route => route.fulfill({ json: { slots: [], theme } }))
  await page.route('**/api/v1/announcements', route => route.fulfill({ json: { announcements: [] } }))
  await page.goto(path)
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  await expect(page.getByRole('radiogroup', { name: '外观模式' })).toHaveCount(1)
}

test('the dashboard keeps its header position and site mark across layouts and themes', async ({ page }) => {
  const theme = JSON.parse(readFileSync('../extensions/samples/theme.json', 'utf8'))
  await openPage(page, '/home', [], theme)
  await expect(page.locator('.dashboard .news')).toHaveCSS('border-radius', theme.layout['radius-card'] + 'px')
  await expect(page.getByRole('status').filter({ hasText: '暂无公告' })).toBeVisible()
  const title = page.getByRole('heading', { level: 1, name: '站点概览' })
  await expect(title).toHaveCSS('font-size', '25px')
  await expect(title).toHaveCSS('font-weight', '600')
  for (const [width, height, x, y, gap] of [[390, 844, 16, 72, 16], [768, 1024, 248, 80, 20], [1440, 900, 284, 88, 20]]) {
    await page.setViewportSize({ width, height })
    const brand = page.locator('.site-brand:visible')
    await expect(brand.locator('.brand-mark')).toBeVisible()
    await expect(brand.locator('svg')).toHaveCount(1)
    await expect(brand.getByRole('img', { name: 'DS-Panel' })).toBeVisible()
    expect(await title.boundingBox()).toMatchObject({ x, y, height: 28 })
    expect(await page.locator('.dashboard').boundingBox()).toMatchObject({ x, y: y + 28 + gap })
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width)
  }
})

test('hints describe the button on hover and focus, and close on Escape or an outside click', async ({ page }) => {
  await openPage(page, '/home', ['users.read'])
  const button = page.getByRole('button', { name: '站点安全说明' })
  const tip = page.getByRole('tooltip')
  await button.hover()
  await expect(tip).toBeVisible()
  await expect(button).toHaveAccessibleDescription(await tip.innerText())
  await page.keyboard.press('Escape')
  await expect(tip).toBeHidden()
  await page.mouse.move(0, 0)
  await button.focus()
  await expect(tip).toBeVisible()
  await button.press('Escape')
  await expect(tip).toBeHidden()
  await expect(button).toBeFocused()
  await button.press('Enter')
  await expect(tip).toBeVisible()
  await page.locator('h1').click()
  await expect(tip).toBeHidden()
})

test.describe('touch hints', () => {
  test.use({ hasTouch: true, viewport: { width: 390, height: 844 }, colorScheme: 'dark' })
  test('tap opens within the viewport and tap outside dismisses', async ({ page }) => {
    await openPage(page, '/home', ['users.read'])
    await page.getByRole('button', { name: '站点安全说明' }).tap()
    const tip = page.getByRole('tooltip')
    await expect(tip).toBeInViewport({ ratio: 1 })
    await page.touchscreen.tap(4, 4)
    await expect(tip).toBeHidden()
  })
})

test('console navigation adapts to permissions and viewport, including an open drawer', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 })
  await openPage(page, '/home', ['overview.read', 'ticket.manage', 'refund.review'])
  const menu = page.getByRole('button', { name: '打开菜单' })
  const drawer = page.getByRole('dialog', { name: '账号导航' })
  await expect(page.getByRole('navigation', { name: '主导航' })).toBeVisible()
  await expect(page.getByRole('button', { name: '前往商城' })).toHaveCSS('height', '44px')
  await menu.press('Enter')
  await expect(drawer.locator('.brand-mark')).toBeVisible()
  await expect(drawer.getByRole('link', { name: '客服工单' })).toHaveCount(0)
  await expect(drawer.getByRole('button', { name: '关闭菜单' })).toBeFocused()
  await page.keyboard.press('Shift+Tab')
  await expect(drawer.getByRole('button', { name: '退出登录' })).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(menu).toBeFocused()
  await menu.click()
  await expect(drawer).toBeVisible()

  for (const [width, sidebar] of [[768, 224], [1280, 252]]) {
    await page.setViewportSize({ width, height: 800 })
    await expect(drawer).toHaveCount(0)
    await expect(page.locator('.portal-nav')).toHaveCount(0)
    await expect(page.locator('.sidebar')).toHaveCSS('width', sidebar + 'px')
    await expect(page.locator('.console-bar')).toHaveCSS('height', '56px')
    await expect(page.getByRole('button', { name: '前往商城' })).toHaveCSS('height', '40px')
    const nav = page.getByRole('navigation', { name: '账号导航' })
    await expect(nav.getByRole('link', { name: '概览', exact: true })).toHaveAttribute('aria-current', 'page')
    await expect(nav.getByRole('link', { name: '实例与处置' })).toHaveCount(0)
    await expect(nav.locator('a svg[width="16"][stroke-width="1.75"]')).toHaveCount(7)
  }

  // Separated admin entry renders only permitted admin navigation items.
  await page.route('**/api/v1/auth/session', route => route.fulfill({ json: {
    site: '测试站点', mode: 'demo', registration: true, timezone: 'Asia/Shanghai', currency: 'CNY',
    account: { id: '1', name: '测试管理员', email: 'admin@example.invalid', roles: ['admin'], permissions: ['overview.read', 'ticket.manage', 'refund.review'] },
  } }))
  await page.route('**/api/v1/admin/appearance', route => route.fulfill({ json: { slots: [] } }))
  await page.route('**/api/v1/admin/overview', route => route.fulfill({ json: { overview: {
    mode: 'demo', currency: 'CNY', unpaidOrders: 0, pendingDeliveries: 0, suspenseBalanceMinor: '0',
    anomalyPayments: 0, manualRefunds: 0, backlogJobs: 0, reviewOutbox: 0, pendingOperations: 0,
    manualOperations: 0, activeServices: 0, unknownServices: 0, openTickets: 0, unassignedTickets: 0,
    totalOpenTickets: 0, activeAnnouncements: 0, publicAnnouncements: 0, scheduledAnnouncements: 0,
  } } }))
  await page.setViewportSize({ width: 390, height: 800 })
  await page.goto('/admin/overview')
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  await page.getByRole('button', { name: '打开菜单' }).press('Enter')
  await expect(drawer.getByRole('link', { name: '客服工单' })).toHaveAttribute('href', '/admin/tickets')
  await expect(drawer.getByRole('link', { name: '我的服务器' })).toHaveCount(0)
  await page.setViewportSize({ width: 1280, height: 800 })
  const adminNav = page.getByRole('navigation', { name: '账号导航' })
  await expect(adminNav.getByRole('link', { name: '实例与处置' })).toHaveAttribute('href', '/admin/services')
  await expect(adminNav.getByRole('link', { name: '插件宿主' })).toHaveCount(0)
  await expect(adminNav.locator('a svg[width="16"][stroke-width="1.75"]')).toHaveCount(4)
})

test('sign-in, registration and recovery share a single responsive form without console navigation', async ({ page }) => {
  for (const path of ['/login', '/register', '/recover']) {
    await page.setViewportSize({ width: 1024, height: 860 })
    await openPage(page, path)
    await expect(page.locator('.showcase')).toBeVisible()
    await expect(page.locator('.showcase .brand-mark')).toHaveCSS('color-scheme', 'dark')
    await expect(page.locator('form')).toHaveCount(1)
    await expect(page.getByLabel('邮箱', { exact: true })).toBeVisible()
    await expect(page.locator('.well').first()).toHaveCSS('height', '40px')
    await page.setViewportSize({ width: 360, height: 760 })
    await expect(page.locator('.showcase')).toBeHidden()
    await expect(page.locator('.tools .brand-mark')).toBeVisible()
    await expect(page.locator('.well').first()).toHaveCSS('height', '44px')
    await expect(page.getByRole('img', { name: 'DS-Panel' })).toHaveCount(1)
    await expect(page.locator('.sidebar, .portal-nav, .app-bar')).toHaveCount(0)
    await expect(page.getByRole('radio', { name: '深色' })).toBeVisible()
  }
})

test('installation shares the site mark and uses touch-sized actions on mobile', async ({ page }) => {
  await page.route('**/api/v1/install/status', route => route.fulfill({ json: { phase: 'ready' } }))
  await page.goto('/install')
  await expect(page.locator('.app-bar .brand-mark')).toBeVisible()
  await expect(page.getByRole('img', { name: 'DS-Panel' })).toHaveCount(1)
  const refresh = page.getByRole('button', { name: '刷新状态' })
  await expect(refresh).toHaveCSS('height', '36px')
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(refresh).toHaveCSS('height', '44px')
})

test('filters keep the submit button with the last field and span the phone width', async ({ page }) => {
  await openPage(page, '/home')
  await page.locator('main').evaluate(main => {
    main.insertAdjacentHTML('afterbegin', `<form class="filter-bar">
      <label>订单号<input></label>
      <label>订单状态<select><option>全部状态</option></select></label>
      <label>交付状态<select><option>全部状态</option></select></label>
      <button type="submit">筛选</button>
    </form>`)
  })
  const bar = page.locator('.filter-bar')
  for (const width of [1440, 768, 390]) {
    await page.setViewportSize({ width, height: 900 })
    const controls = await bar.locator('input, select, button').evaluateAll(nodes =>
      nodes.map(node => node.getBoundingClientRect().toJSON()))
    const [first, , last, submit] = controls
    expect(controls.map(box => box.height)).toEqual(Array(4).fill(width < 768 ? 44 : 40))
    if (width === 1440) expect(first.y).toBe(submit.y)
    if (width >= 768) expect(last.y).toBe(submit.y)
    else expect(submit.width).toBe(first.width)
  }
})

test('data cells become labeled cards without overflow on small screens', async ({ page }) => {
  await openPage(page, '/home')
  await page.locator('main').evaluate(main => {
    main.insertAdjacentHTML('afterbegin', `<div class="data-table-wrap"><table class="data-table">
      <thead><tr><th>名称</th><th>编号</th></tr></thead>
      <tbody><tr><td data-label="名称">云服务器</td><td data-label="编号">${'1'.repeat(90)}</td></tr></tbody>
    </table></div>`)
  })
  const cell = page.locator('.data-table td').last()
  await expect(cell).toHaveCSS('display', 'table-cell')
  await expect(cell).toHaveCSS('padding', '14px 16px')
  for (const width of [360, 640]) {
    await page.setViewportSize({ width, height: 800 })
    await expect(cell).toHaveCSS('display', 'grid')
    expect(await cell.evaluate(el => getComputedStyle(el, '::before').content)).toBe('"编号"')
    for (const size of ['100%', '200%']) {
      expect(await page.evaluate(size => {
        document.documentElement.style.fontSize = size
        return [document.documentElement, ...document.querySelectorAll('.data-table-wrap, td')]
          .every(el => el.scrollWidth <= el.clientWidth)
      }, size)).toBe(true)
    }
  }
})
