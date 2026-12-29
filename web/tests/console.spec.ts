import { expect, test, type Page } from '@playwright/test'

async function openPage(page: Page, path: string, permissions: string[] = []) {
  await page.route('**/api/v1/auth/session', route => route.fulfill({ json: {
    site: '测试站点', mode: 'demo', registration: true, timezone: 'Asia/Shanghai', currency: 'CNY',
    account: path === '/home' ? { id: '1', name: '测试用户', email: 'user@example.invalid', roles: ['user'], permissions } : {},
  } }))
  await page.route('**/api/v1/appearance', route => route.fulfill({ json: { slots: [] } }))
  await page.route('**/api/v1/announcements', route => route.fulfill({ json: { announcements: [] } }))
  await page.goto(path)
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  await expect(page.getByRole('radiogroup', { name: '外观模式' })).toHaveCount(1)
}

test('console navigation adapts to permissions and viewport, including an open drawer', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 })
  await openPage(page, '/home', ['overview.read', 'ticket.manage', 'refund.review'])
  const menu = page.getByRole('button', { name: '打开菜单' })
  const drawer = page.getByRole('dialog', { name: '账号导航' })
  await expect(page.getByRole('navigation', { name: '主导航' })).toBeVisible()
  await expect(page.getByRole('button', { name: '前往商城' })).toHaveCSS('height', '44px')
  await menu.press('Enter')
  await expect(drawer.getByRole('link', { name: '客服工单' })).toHaveAttribute('href', '/admin/tickets')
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
    await expect(nav.getByRole('link', { name: '实例与处置' })).toHaveAttribute('href', '/admin/services')
    await expect(nav.getByRole('link', { name: '插件宿主' })).toHaveCount(0)
    await expect(nav.locator('a svg[width="16"][stroke-width="1.75"]')).toHaveCount(11)
  }
})

test('sign-in, registration and recovery share a single responsive form without console navigation', async ({ page }) => {
  for (const path of ['/login', '/register', '/recover']) {
    await page.setViewportSize({ width: 1024, height: 860 })
    await openPage(page, path)
    await expect(page.locator('.showcase')).toBeVisible()
    await expect(page.locator('form')).toHaveCount(1)
    await expect(page.getByLabel('邮箱', { exact: true })).toBeVisible()
    await page.setViewportSize({ width: 360, height: 760 })
    await expect(page.locator('.showcase')).toBeHidden()
    await expect(page.getByRole('img', { name: 'DS-Panel' })).toHaveCount(1)
    await expect(page.locator('.sidebar, .portal-nav, .app-bar')).toHaveCount(0)
    await expect(page.getByRole('radio', { name: '深色' })).toBeVisible()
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
