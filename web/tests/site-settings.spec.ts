import { expect, test, type Page } from '@playwright/test'

test.use({ reducedMotion: 'reduce' })

const defaultSettings = {
  name: 'DS-Panel', subtitle: '', description: '', logoLight: '', logoDark: '', favicon: '',
  footer: '', icp: '', contactEmail: '', contactQQ: '', contactTelegram: '', contactPhone: '',
  seoTitle: '', seoDescription: '', seoKeywords: '', language: 'zh-CN', timezone: 'Asia/Shanghai',
  currency: 'CNY', currencySymbol: '¥', revision: 1,
}

const pngBuffer = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==',
  'base64',
)

async function mockSiteApi(page: Page, initial: Partial<typeof defaultSettings> = {}, permissions = ['site.manage', 'users.read', 'refund.review', 'shop.use']) {
  const state = { ...defaultSettings, ...initial }
  const assets = { lightVersion: 1, darkVersion: 1, faviconVersion: 1 }
  const calls = { put: [] as Record<string, unknown>[], upload: [] as string[], del: [] as string[], adminGet: 0 }
  let csrfSeen = ''

  await page.route('**/site-assets/**', route => route.fulfill({
    contentType: 'image/svg+xml',
    body: '<svg xmlns="http://www.w3.org/2000/svg" width="48" height="24"><rect width="48" height="24" fill="#336ab5"/></svg>',
  }))

  await page.route('**/api/v1/**', async route => {
    const req = route.request()
    const method = req.method()
    const path = new URL(req.url()).pathname.slice('/api/v1/'.length)

    if (path === 'auth/session') {
      return route.fulfill({ json: {
        site: state.name, mode: 'demo', timezone: state.timezone, currency: state.currency,
        demoTopUp: true, demoPaymentAllowed: true, paymentConfigured: false, upstreamConfigured: false,
        mockAllowed: true, registration: true, challenge: false, csrf: 'csrf-token',
        account: { id: '1', email: 'admin@example.invalid', name: '管理员', mfa: false, recent: true,
          roles: [permissions.includes('site.manage') ? 'admin' : 'user'], permissions },
      } })
    }
    if (path === 'admin/appearance' || path === 'appearance') return route.fulfill({ json: { theme: null, slots: [] } })
    if (path === 'announcements') return route.fulfill({ json: { announcements: [] } })
    if (path === 'me/wallet') return route.fulfill({ json: { wallet: {
      currency: state.currency, balanceMinor: '10000', heldMinor: '0', availableMinor: '10000', frozen: false, entries: [],
    } } })
    if (path === 'payments/channels') return route.fulfill({ json: { channels: [] } })
    if (path === 'products' || path === 'catalog') {
      const products = [{
        id: 'p-1', sku: 'VM-1', name: '云主机一型', version: 1, status: 'published', optionsSchema: {}, purchaseLimit: 0,
        prices: [{ cycle: 'month', amountMinor: '2500', renewMinor: '2500', currency: state.currency, revision: 1, validFrom: '2026-01-01T00:00:00Z' }],
      }]
      return route.fulfill({ json: path === 'products' ? { catalog: { products } } : { products } })
    }
    if (path === 'orders') return route.fulfill({ json: { orders: [{
      id: 'o-1', orderNo: 'ORD-001', kind: 'purchase', name: '云主机一型', version: 1,
      amountMinor: '2500', currency: state.currency, payState: 'paid', deliveryState: 'succeeded',
      createdAt: '2026-01-01T00:00:00Z', expiresAt: '2026-01-02T00:00:00Z',
    }] } })
    if (path === 'admin/payments') return route.fulfill({ json: {
      payments: [
        { id: 'pay-1', orderId: 'o-1', orderNo: 'ORD-001', orderKind: 'purchase', orderPayState: 'paid',
          channelId: 'ch-1', channelName: '演示渠道', pluginId: 'demo', attemptNo: 1, attemptRef: 'A-1',
          amountMinor: '5000', currency: state.currency, state: 'succeeded', createdAt: '2026-01-01T00:00:00Z', refundable: false },
        { id: 'pay-2', orderId: 'o-2', orderNo: 'ORD-002', orderKind: 'purchase', orderPayState: 'unpaid',
          channelId: 'ch-1', channelName: '演示渠道', pluginId: 'demo', attemptNo: 1, attemptRef: 'A-2',
          amountMinor: '5000', currency: 'USD', expectedAmountMinor: '5000', expectedCurrency: state.currency,
          state: 'mismatch', anomalyReason: 'currency_mismatch', createdAt: '2026-01-01T00:00:00Z', refundable: false },
      ],
      events: [], channels: [], refunds: [], canManageChannels: false,
    } })
    if (path === 'site' && method === 'GET') return route.fulfill({ json: state })
    if (path === 'admin/site-settings/mail-preview' && method === 'GET') {
      if (!permissions.includes('site.manage')) return route.fulfill({ status: 403, json: { error: 'forbidden' } })
      const template = new URL(req.url()).searchParams.get('template')
      return route.fulfill({ json: {
        subject: state.name + ' 欢迎邮件',
        text: '欢迎使用 ' + state.name + '（模板 ' + template + '）',
        html: '<!doctype html><html><body><h1>欢迎使用 ' + state.name + '</h1></body></html>',
      } })
    }
    if (path === 'admin/site-settings' && method === 'GET') {
      calls.adminGet++
      if (!permissions.includes('site.manage')) return route.fulfill({ status: 403, json: { error: 'forbidden' } })
      return route.fulfill({ json: state })
    }
    if (path === 'admin/site-settings' && method === 'PUT') {
      if (!permissions.includes('site.manage')) return route.fulfill({ status: 403, json: { error: 'forbidden' } })
      csrfSeen = req.headers()['x-csrf-token'] || ''
      const body = req.postDataJSON() as Record<string, unknown>
      calls.put.push(body)
      if (body.revision !== state.revision) return route.fulfill({ status: 409, json: { error: 'conflict' } })
      for (const [k, v] of Object.entries(body)) {
        if (k !== 'revision' && k !== 'logoLight' && k !== 'logoDark' && k !== 'favicon') {
          (state as Record<string, unknown>)[k] = v
        }
      }
      state.revision++
      return route.fulfill({ json: state })
    }
    const assetMatch = path.match(/^admin\/site-settings\/assets\/(logo-light|logo-dark|favicon)$/)
    if (assetMatch && method === 'POST') {
      calls.upload.push(assetMatch[1])
      csrfSeen = req.headers()['x-csrf-token'] || ''
      if (!permissions.includes('site.manage')) return route.fulfill({ status: 403, json: { error: 'forbidden' } })
      if (!(req.headers()['content-type'] || '').startsWith('multipart/form-data')) {
        return route.fulfill({ status: 400, json: { error: 'invalid_input' } })
      }
      if (!req.postData()) return route.fulfill({ status: 400, json: { error: 'invalid_input' } })
      if (assetMatch[1] === 'logo-light') state.logoLight = `/site-assets/logo-light?v=${++assets.lightVersion}`
      if (assetMatch[1] === 'logo-dark') state.logoDark = `/site-assets/logo-dark?v=${++assets.darkVersion}`
      if (assetMatch[1] === 'favicon') state.favicon = `/site-assets/favicon?v=${++assets.faviconVersion}`
      state.revision++
      return route.fulfill({ json: state })
    }
    if (assetMatch && method === 'DELETE') {
      calls.del.push(assetMatch[1])
      if (!permissions.includes('site.manage')) return route.fulfill({ status: 403, json: { error: 'forbidden' } })
      if (assetMatch[1] === 'logo-light') state.logoLight = ''
      if (assetMatch[1] === 'logo-dark') state.logoDark = ''
      if (assetMatch[1] === 'favicon') state.favicon = ''
      state.revision++
      return route.fulfill({ json: state })
    }
    return route.fulfill({ json: {} })
  })

  return { state, calls, csrf: () => csrfSeen }
}

async function expectNoForbiddenPaint(page: Page) {
  const hits = await page.evaluate(() => {
    const found: string[] = []
    for (const node of document.querySelectorAll('*')) {
      for (const pseudo of [null, '::before', '::after']) {
        const css = getComputedStyle(node, pseudo)
        for (const paint of [css.color, css.backgroundColor, css.borderTopColor, css.fill, css.stroke]) {
          if (/^rgba?\(255, 81, 75[,)]/.test(paint)) found.push(paint)
        }
      }
    }
    return found
  })
  expect(hits).toEqual([])
}

async function expectResponsive(page: Page) {
  for (const width of [360, 390, 768, 1440]) {
    await page.setViewportSize({ width, height: 880 })
    for (const fontSize of ['100%', '200%']) {
      const fits = await page.evaluate(size => {
        document.documentElement.style.fontSize = size
        return document.documentElement.scrollWidth <= innerWidth
      }, fontSize)
      expect(fits, `${width}px at ${fontSize}`).toBe(true)
    }
  }
  await page.evaluate(() => { document.documentElement.style.fontSize = '' })
  await expectNoForbiddenPaint(page)
}

test('site settings edits brand, SEO, locale, assets and mail preview with RBAC', async ({ page }) => {
  const { state, calls, csrf } = await mockSiteApi(page, { name: '安装时站点名' })
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/admin/settings')

  await expect(page.getByRole('heading', { level: 1, name: '站点设置' })).toBeVisible()
  await expect(page.locator('.page-header p')).toHaveCount(0)
  const nav = page.getByRole('navigation', { name: '账号导航' })
  await expect(nav.getByRole('link', { name: '站点设置' })).toHaveAttribute('aria-current', 'page')
  await expect(page.locator('.sidebar .wordmark-text')).toHaveText('安装时站点名')

  await expect(page.getByLabel('备案号', { exact: true })).toHaveAttribute('placeholder', '示例：备案号')
  await expect(page.getByLabel('客服邮箱', { exact: true })).not.toHaveAttribute('placeholder', /example\.com/)
  await expect(page.getByLabel('Telegram', { exact: true })).not.toHaveAttribute('placeholder', /@username/)
  const tzLabels = await page.getByLabel('展示时区', { exact: true }).locator('option').allTextContents()
  expect(tzLabels).toEqual(expect.arrayContaining(['北京时间', '东京', '首尔']))

  await page.getByRole('button', { name: '品牌图片说明' }).focus()
  await expect(page.getByRole('tooltip')).toContainText('2 MiB')
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: '浅色标志说明' }).focus()
  await expect(page.getByRole('tooltip')).toContainText('浅色界面')
  await page.keyboard.press('Escape')

  // Dark logo falls back to light logo and then the built-in default mark.
  const brandImg = page.locator('.sidebar .brand-mark')
  await expect(brandImg).toHaveAttribute('src', /logo.*\.svg/)

  // Upload validation rejects wrong format and files above 2 MiB before calling the API.
  const lightInput = page.getByLabel('浅色标志文件', { exact: true })
  await lightInput.setInputFiles({ name: 'logo.gif', mimeType: 'image/gif', buffer: Buffer.from('GIF89a') })
  await expect(page.getByRole('alert')).toContainText('仅支持 PNG、JPG、WebP 或 SVG 图片。')
  await lightInput.setInputFiles({ name: 'big.png', mimeType: 'image/png', buffer: Buffer.alloc(2 * 1024 * 1024 + 1) })
  await expect(page.getByRole('alert')).toContainText('图片大小不能超过 2 MiB。')
  expect(calls.upload).toEqual([])

  await lightInput.setInputFiles({ name: 'light.png', mimeType: 'image/png', buffer: pngBuffer })
  await expect.poll(() => calls.upload).toEqual(['logo-light'])
  await expect(brandImg).toHaveAttribute('src', /\/site-assets\/logo-light\?v=/)
  expect(csrf()).toBe('csrf-token')

  await page.getByLabel('深色标志文件', { exact: true }).setInputFiles({ name: 'dark.svg', mimeType: 'image/svg+xml',
    buffer: Buffer.from('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10"/></svg>') })
  await expect.poll(() => calls.upload).toEqual(['logo-light', 'logo-dark'])

  await page.getByLabel('网站图标文件', { exact: true }).setInputFiles({ name: 'icon.webp', mimeType: 'image/webp', buffer: pngBuffer })
  await expect.poll(() => calls.upload).toContain('favicon')
  await expect(page.locator('link[rel~="icon"]')).toHaveAttribute('href', /\/site-assets\/favicon\?v=/)

  // Fill text settings and save via PUT.
  await page.getByLabel('站点名称', { exact: true }).fill('星环云站')
  await page.getByLabel('副标题', { exact: true }).fill('极速云计算服务')
  await page.getByLabel('站点简介', { exact: true }).fill('稳定可靠的云服务器面板')
  await page.getByLabel('页脚文字', { exact: true }).fill('© 2026 星环云站')
  await page.getByLabel('备案号', { exact: true }).fill('京ICP备00000000号')
  await page.getByLabel('客服邮箱', { exact: true }).fill('help@example.invalid')
  await page.getByLabel('QQ群', { exact: true }).fill('12345678')
  await page.getByLabel('Telegram', { exact: true }).fill('@example_service')
  await page.getByLabel('联系电话', { exact: true }).fill('400-000-0000')
  await page.getByLabel('搜索标题', { exact: true }).fill('星环云站 - 云服务器')
  await page.getByLabel('搜索描述', { exact: true }).fill('星环云站提供弹性云服务器')
  await page.getByLabel('搜索关键词', { exact: true }).fill('云服务器,主机')
  await page.getByLabel('默认语言', { exact: true }).selectOption('zh-TW')
  await page.getByLabel('展示时区', { exact: true }).selectOption('UTC')
  await page.getByLabel('币种符号', { exact: true }).fill('CN¥')

  await page.getByRole('button', { name: '保存设置' }).click()
  await expect(page.getByRole('status')).toHaveText('站点设置已保存。')
  expect(calls.put).toHaveLength(1)
  expect(calls.put[0]).not.toHaveProperty('logoLight')
  expect(calls.put[0]).not.toHaveProperty('logoDark')
  expect(calls.put[0]).not.toHaveProperty('favicon')
  expect(calls.put[0]).toMatchObject({ currency: 'CNY', currencySymbol: 'CN¥', language: 'zh-TW', timezone: 'UTC', revision: 4 })

  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-TW')
  await expect(page.locator('.sidebar .wordmark-text')).toHaveText('星环云站')
  await expect(page).toHaveTitle('星环云站 - 云服务器')
  await expect(page.locator('meta[name="description"]')).toHaveAttribute('content', '星环云站提供弹性云服务器')
  await expect(page.locator('meta[name="keywords"]')).toHaveAttribute('content', '云服务器,主机')

  // Public user home, wallet, shop, orders and admin payments pick up custom symbol for site currency only.
  await page.goto('/wallet')
  await expect(page.locator('.paper .kpi')).toHaveText('CN¥ 100.00')
  await page.goto('/shop')
  await expect(page.locator('.price-value')).toHaveText('CN¥ 25.00')
  await page.goto('/orders')
  await expect(page.locator('.data-table')).toContainText('CN¥ 25.00')
  await page.goto('/admin/payments')
  await expect(page.locator('.data-table')).toContainText('CN¥ 50.00')
  await expect(page.locator('.data-table')).toContainText('USD 50.00')
  await expect(page.locator('.data-table')).not.toContainText('CN¥ USD')

  await page.goto('/home')
  await expect(page.locator('.workspace .site-footer')).toContainText('极速云计算服务')
  await expect(page.locator('.workspace .site-footer')).toContainText('© 2026 星环云站')
  await expect(page.locator('.workspace .site-footer')).toContainText('京ICP备00000000号')
  await expect(page.locator('.workspace .site-footer')).toContainText('help@example.invalid')
  await expect(page.locator('.workspace .site-footer')).toContainText('12345678')
  await expect(page.locator('.workspace .site-footer')).toContainText('Telegram：@example_service')
  await expect(page.locator('.workspace .site-footer')).toContainText('400-000-0000')

  await page.goto('/login')
  await expect(page.locator('.site-footer')).toContainText('© 2026 星环云站')
  await expect(page.locator('.showcase-desc')).toHaveText('极速云计算服务')

  // Optimistic lock conflict surfaces a concise Chinese message.
  await page.goto('/admin/settings')
  await expect(page.getByLabel('站点名称', { exact: true })).toBeVisible()
  state.revision++
  await page.getByLabel('副标题', { exact: true }).fill('并发修改')
  await page.getByRole('button', { name: '保存设置' }).click()
  await expect(page.getByRole('alert')).toContainText('设置已被他人修改')

  // Restore all three assets back to defaults; dark falls back to light or built-in logo.
  for (const label of ['浅色标志', '深色标志', '网站图标']) {
    const panel = page.locator('.asset-panel').filter({ has: page.getByText(label, { exact: true }) })
    await panel.getByRole('button', { name: '恢复默认' }).click()
    await panel.getByRole('button', { name: '确认恢复' }).click()
  }
  await expect.poll(() => calls.del.slice().sort()).toEqual(['favicon', 'logo-dark', 'logo-light'])
  await expect(page.locator('.sidebar .brand-mark')).toHaveAttribute('src', /logo.*\.svg/)
  await expect(page.locator('link[rel~="icon"]')).toHaveAttribute('href', '/mark.svg')

  // Restore default name so dotted DS-Panel wordmark comes back.
  await page.getByLabel('站点名称', { exact: true }).fill('DS-Panel')
  await page.getByLabel('搜索标题', { exact: true }).fill('')
  await page.getByRole('button', { name: '保存设置' }).click()
  await expect(page.locator('.sidebar svg[role="img"][aria-label="DS-Panel"]')).toBeVisible()

  // Dark mode switches to custom dark logo when present; without it falls back to light logo.
  state.logoLight = '/site-assets/logo-light?v=99'
  await page.reload()
  await expect(page.getByLabel('站点名称', { exact: true })).toBeVisible()
  await page.getByRole('radio', { name: '深色' }).check()
  await expect(page.locator('.sidebar .brand-mark')).toHaveAttribute('src', '/site-assets/logo-light?v=99')
  await expectNoForbiddenPaint(page)

  // Mail preview uses sandboxed iframe without scripts.
  await page.getByRole('button', { name: '邮件预览' }).click()
  const dialog = page.getByRole('dialog', { name: '邮件预览' })
  await expect(dialog).toBeVisible()
  await expect(dialog.locator('.mail-subject')).toContainText('DS-Panel 欢迎邮件')
  const frame = dialog.locator('iframe.mail-html')
  await expect(frame).toHaveAttribute('sandbox', '')
  expect(await frame.getAttribute('srcdoc')).toContain('欢迎使用 DS-Panel')

  await expectResponsive(page)
})

test('public default settings keep DS-Panel wordmark and settings page is hidden without site.manage', async ({ page }) => {
  const { calls } = await mockSiteApi(page, {}, ['shop.use'])
  await page.goto('/admin/settings')
  await expect(page.getByText('当前账号无权执行此操作。')).toBeVisible()
  await expect(page.getByRole('button', { name: '保存设置' })).toHaveCount(0)
  await expect(page.getByRole('navigation', { name: '账号导航' }).getByRole('link', { name: '站点设置' })).toHaveCount(0)
  expect(calls.adminGet).toBe(0)

  const anon = await page.context().newPage()
  await mockSiteApi(anon, {}, [])
  await anon.route('**/api/v1/auth/session', route => route.fulfill({ json: {
    site: 'DS-Panel', mode: 'demo', timezone: 'Asia/Shanghai', currency: 'CNY', registration: true, challenge: false,
    csrf: 'anon-csrf', account: { id: '', email: '', name: '', mfa: false, roles: [], permissions: [] },
  } }))
  await anon.goto('/login')
  await expect(anon.getByRole('img', { name: 'DS-Panel' })).toBeVisible()
  await expect(anon.locator('.sidebar')).toHaveCount(0)
  await anon.close()
})

test('install wizard site name is optional, defaults to DS-Panel and keeps HTTPS domain flow', async ({ page }) => {
  let siteBody: Record<string, unknown> | undefined
  await page.route('https://panel.example.test/healthz', route => route.fulfill({ json: { ok: true } }))
  await page.route('**/api/v1/install/**', route => {
    const path = new URL(route.request().url()).pathname.slice('/api/v1/install/'.length)
    if (path === 'status') return route.fulfill({ json: { phase: 'checking', csrf: 'install-csrf' } })
    if (path === 'checks') return route.fulfill({ json: { origin: 'http://127.0.0.1:4940', external: false, checks: [
      { id: 'database', title: '数据库', status: 'pass', reason: '可连接' },
    ] } })
    if (path === 'database') return route.fulfill({ json: { databaseId: 'db-1' } })
    if (path === 'domain') return route.fulfill({ json: { origin: 'https://panel.example.test' } })
    if (path === 'admin-path') return route.fulfill({ json: { adminPath: '/admin' } })
    if (path === 'site') {
      siteBody = route.request().postDataJSON() as Record<string, unknown>
      return route.fulfill({ json: { requestId: 'req-1', settings: { ...siteBody, name: siteBody.name || 'DS-Panel' } } })
    }
    return route.fulfill({ json: {} })
  })

  await page.goto('/install')
  await page.getByRole('button', { name: '配置数据库' }).click()
  await page.getByRole('button', { name: '验证并继续' }).click()
  await page.getByLabel('站点域名', { exact: true }).fill('panel.example.test')
  await page.getByRole('button', { name: '检测并开启 HTTPS' }).click()
  await page.getByRole('button', { name: '保存后台路径' }).click()

  const nameField = page.getByLabel('站点名称', { exact: true })
  await expect(nameField).toBeVisible()
  await expect(nameField).toHaveAttribute('placeholder', 'DS-Panel')
  await expect(nameField).not.toHaveAttribute('required', '')
  await page.getByLabel('管理员邮箱', { exact: true }).fill('owner@example.invalid')
  await page.getByLabel('管理员密码', { exact: true }).fill('Password123!x')
  await page.getByLabel('确认密码', { exact: true }).fill('Password123!x')
  await expect(page.getByRole('button', { name: '核对安装信息' })).toBeEnabled()
  await page.getByRole('button', { name: '核对安装信息' }).click()
  await expect.poll(() => siteBody?.name).toBe('')
  expect(siteBody?.domain).toBe('panel.example.test')
  await expect(page.getByText('DS-Panel', { exact: true })).toBeVisible()
  await expect(page.getByText('panel.example.test', { exact: true })).toBeVisible()
  await expect(page.getByText('站点域名', { exact: true })).toBeVisible()
})
