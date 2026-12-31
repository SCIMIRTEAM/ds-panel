import { bindDomain, finishInstallToLogin, fixtureBuild, fixtureServe } from './install-domain'
import { expect, test, type Page } from '@playwright/test'
import { execFileSync, spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

test.use({ ignoreHTTPSErrors: true, reducedMotion: 'reduce' })

const baseTheme = JSON.parse(readFileSync('../extensions/samples/theme.json', 'utf8'))

const homeOverrideTheme = {
  ...baseTheme,
  areas: ['home'],
  layout: { 'radius-card': 28, 'radius-control': 20, 'space-md': 14, 'space-lg': 18 },
  pages: {
    home: {
      variant: 'stacked',
      headline: '极光云服务门户',
      subtitle: '弹性算力、低延迟线路与全天候运维保障',
      formTitle: '账号登录',
      notice: '欢迎访问极光云门户',
      showGlobe: true,
      showStatus: true,
      showAnnouncements: true,
      sections: ['notice', 'access', 'highlights', 'announcements'],
      highlights: [
        { title: '多区域节点', description: '覆盖核心数据中心', icon: 'globe' },
        { title: '分钟级交付', description: '自动编排开通实例', icon: 'cloud' },
      ],
    },
  },
}

const portalOverrideTheme = {
  ...baseTheme,
  areas: ['portal'],
  layout: { 'radius-card': 18, 'radius-control': 12, 'space-md': 10, 'space-lg': 14 },
  pages: {
    portal: {
      dashboardVariant: 'banner',
      navStyle: 'compact-sidebar',
      welcomeTitle: '曜石用户工作台',
      welcomeSubtitle: '集中管理云主机与订单账单',
      notice: '提示：支持快捷续费',
      showGlobe: false,
      showStatus: true,
      showAnnouncements: true,
      showSecurity: true,
      sections: ['hero', 'slots', 'announcements', 'status', 'security'],
      quickLinks: [
        { label: '选购云主机', href: '/shop', icon: 'shop' },
        { label: '钱包与充值', href: '/wallet', icon: 'wallet' },
      ],
    },
  },
}

const adminOverrideTheme = {
  ...baseTheme,
  areas: ['admin'],
  layout: { 'radius-card': 18, 'radius-control': 12, 'space-md': 10, 'space-lg': 14 },
  pages: {
    admin: {
      shellVariant: 'tinted',
      overviewVariant: 'two-col',
      headerBadge: '青瓷运维',
      bannerTitle: '青瓷运营指挥台',
      bannerSubtitle: '集中巡检订单交付与账本对账',
      notice: '巡检提醒：定期核对异常挂账',
      showHero: true,
      showBadges: true,
      sections: ['operations', 'tickets', 'orders', 'ledger', 'jobs', 'announcements'],
    },
  },
}

async function assertCleanVisuals(page: Page, width: number) {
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
    const badIcons = [...document.querySelectorAll('main svg:not(.globe)')]
      .filter(s => !s.closest('.site-brand'))
      .map(s => Number(s.getAttribute('width')))
      .filter(w => w > 0 && ![16, 20, 24].includes(w))
    return { scrollW: document.documentElement.scrollWidth, red: [...red], badIcons }
  })
  expect(checks).toEqual({ scrollW: width, red: [], badIcons: [] })
}

test('declarative theme overrides render distinctly on home, portal, and admin across desktop and mobile', async ({ page }) => {
  // 1. Home area (visitor login page)
  await page.route('**/api/v1/auth/session', route => route.fulfill({ json: {
    site: '示例云站', mode: 'demo', registration: true, timezone: 'Asia/Shanghai', currency: 'CNY', account: {},
  } }))
  await page.route('**/api/v1/home/appearance', route => route.fulfill({ json: {
    area: 'home', theme: homeOverrideTheme,
    slots: [{ pluginId: 'org.dspanel.aurora-home', slot: 'home.access.footer', view: 'card', label: '服务承诺', value: '全天候响应' }],
  } }))
  await page.route('**/api/v1/announcements', route => route.fulfill({ json: { announcements: [] } }))

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/login')
  await expect(page.getByText('极光云服务门户')).toBeVisible()
  await expect(page.getByText('欢迎访问极光云门户')).toBeVisible()
  await expect(page.getByText('多区域节点')).toBeVisible()
  await expect(page.getByText('服务承诺')).toBeVisible()
  await expect(page.locator('.access-panel')).toHaveClass(/variant-stacked/)
  await assertCleanVisuals(page, 1440)
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(page.getByText('极光云服务门户')).toBeVisible()
  await assertCleanVisuals(page, 390)

  // 2. Portal area (/home)
  await page.unrouteAll()
  await page.route('**/api/v1/auth/session', route => route.fulfill({ json: {
    site: '示例云站', mode: 'demo', registration: true, timezone: 'Asia/Shanghai', currency: 'CNY',
    account: { id: '1', name: '演示用户', email: 'u@example.invalid', roles: ['user'], permissions: [] },
  } }))
  await page.route('**/api/v1/appearance', route => route.fulfill({ json: {
    area: 'portal', theme: portalOverrideTheme,
    slots: [{ pluginId: 'org.dspanel.nebula-portal', slot: 'portal.dashboard.cards', view: 'card', label: '工作台提示', value: '快捷入口可用' }],
  } }))
  await page.route('**/api/v1/announcements', route => route.fulfill({ json: { announcements: [] } }))

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/home')
  await expect(page.getByRole('heading', { name: '曜石用户工作台' })).toBeVisible()
  await expect(page.getByText('提示：支持快捷续费')).toBeVisible()
  await expect(page.getByRole('link', { name: '选购云主机' })).toBeVisible()
  await expect(page.locator('.console')).toHaveClass(/portal-nav-compact-sidebar/)
  await expect(page.locator('.dashboard')).toHaveClass(/variant-banner/)
  await expect(page.locator('.dashboard .globe')).toHaveCount(0)
  await assertCleanVisuals(page, 1440)
  await page.setViewportSize({ width: 390, height: 844 })
  await assertCleanVisuals(page, 390)

  // 3. Admin area (/admin/overview)
  await page.unrouteAll()
  await page.route('**/api/v1/auth/session', route => route.fulfill({ json: {
    site: '示例云站', mode: 'demo', timezone: 'Asia/Shanghai', currency: 'CNY',
    account: {
      id: '1', name: '管理员', email: 'admin@example.invalid', roles: ['owner'], recent: true,
      permissions: ['overview.read', 'order.summary', 'ledger.reconcile', 'refund.review', 'delivery.read', 'ticket.manage', 'content.manage', 'extensions.manage'],
    },
  } }))
  await page.route('**/api/v1/admin/appearance', route => route.fulfill({ json: { area: 'admin', theme: adminOverrideTheme, slots: [] } }))
  await page.route('**/api/v1/admin/overview', route => route.fulfill({ json: {
    overview: {
      mode: 'demo', currency: 'CNY', unpaidOrders: 1, pendingDeliveries: 0, suspenseBalanceMinor: '0',
      anomalyPayments: 0, manualRefunds: 0, backlogJobs: 0, reviewOutbox: 0, pendingOperations: 1,
      manualOperations: 0, activeServices: 4, unknownServices: 0, openTickets: 1, unassignedTickets: 0,
      totalOpenTickets: 1, activeAnnouncements: 1, publicAnnouncements: 1, scheduledAnnouncements: 0,
    },
  } }))

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/admin/overview')
  await expect(page.getByRole('heading', { name: '青瓷运营指挥台' })).toBeVisible()
  await expect(page.getByText('青瓷运维')).toBeVisible()
  await expect(page.getByText('巡检提醒：定期核对异常挂账')).toBeVisible()
  await expect(page.locator('.console')).toHaveClass(/admin-shell-tinted/)
  await expect(page.locator('.card-grid')).toHaveClass(/overview-two-col/)
  await assertCleanVisuals(page, 1440)
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(page.getByText('青瓷运维')).toBeVisible()
  await assertCleanVisuals(page, 390)
})

test('admin theme manager renders 3 Chinese area selectors, rejects unsupported area, and switches cleanly', async ({ page }) => {
  const bindings: Record<string, string> = { home: '', portal: '', admin: '' }
  const themePlugins = [
    {
      pluginId: 'org.dspanel.aurora-home', name: '极光首页', kind: 'theme', publisher: 'DS-Panel-Sample', license: 'Apache-2.0',
      state: 'installed', themeAreas: [], supportedAreas: ['home'], lastDurationMs: 0, consecutiveFailures: 0,
      versions: [{ version: '1.0.0', signatureVerified: true, grants: [], supportedAreas: ['home'], manifest: { capabilities: ['ui.slot'], hooks: [], events: [], api: '^1.0.0', core: '^1.0.0' } }],
    },
    {
      pluginId: 'org.dspanel.celadon-admin', name: '青瓷后台', kind: 'theme', publisher: 'DS-Panel-Sample', license: 'Apache-2.0',
      state: 'enabled', activeVersion: '1.0.0', themeAreas: ['admin'], supportedAreas: ['admin'], lastDurationMs: 0, consecutiveFailures: 0,
      versions: [{ version: '1.0.0', signatureVerified: true, grants: [], supportedAreas: ['admin'], manifest: { capabilities: ['ui.slot'], hooks: [], events: [], api: '^1.0.0', core: '^1.0.0' } }],
    },
  ]
  bindings.admin = 'org.dspanel.celadon-admin'

  await page.route('**/api/v1/**', async route => {
    const path = new URL(route.request().url()).pathname.slice('/api/v1/'.length)
    if (path === 'auth/session') {
      return route.fulfill({ json: {
        site: '测试站', mode: 'demo', currency: 'CNY', timezone: 'Asia/Shanghai',
        account: { id: '1', name: '管理员', roles: ['owner'], recent: true, permissions: ['extensions.manage', 'overview.read'] },
      } })
    }
    if (path === 'admin/appearance') {
      return route.fulfill({ json: { area: 'admin', theme: bindings.admin ? adminOverrideTheme : null, slots: [] } })
    }
    if (path === 'admin/plugins') {
      return route.fulfill({ json: { plugins: themePlugins, endpoints: [], trustKeys: [], themeBindings: { ...bindings }, demoMode: true } })
    }
    if (path === 'admin/plugins/events') return route.fulfill({ json: { deliveries: [] } })
    if (path === 'admin/themes/bind') {
      const body = route.request().postDataJSON() as { area: string; pluginId: string }
      const target = themePlugins.find(p => p.pluginId === body.pluginId)
      if (body.pluginId && target && !target.supportedAreas.includes(body.area)) {
        return route.fulfill({ status: 422, json: { error: 'theme_area_unsupported' } })
      }
      bindings[body.area] = body.pluginId
      for (const p of themePlugins) {
        p.themeAreas = Object.entries(bindings).filter(([, v]) => v === p.pluginId).map(([k]) => k)
        if (p.themeAreas.length) { p.state = 'enabled'; p.activeVersion = '1.0.0' }
      }
      return route.fulfill({ json: { bindings: { ...bindings } } })
    }
    return route.fulfill({ json: {} })
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/admin/plugins#tab=themes')
  await expect(page.getByRole('heading', { name: '主题管理' })).toBeVisible()
  await expect(page.locator('[data-theme-area="home"]')).toBeVisible()
  await expect(page.locator('[data-theme-area="portal"]')).toBeVisible()
  await expect(page.locator('[data-theme-area="admin"]')).toBeVisible()

  // HintIcon works for Chinese explanations
  await page.getByRole('button', { name: '首页主题说明' }).hover()
  await expect(page.getByRole('tooltip')).toContainText('登录、注册')
  await page.keyboard.press('Escape')

  // Reject applying home-only theme to portal area with Chinese message
  const portalCard = page.locator('[data-theme-area="portal"]')
  await portalCard.locator('select').selectOption('org.dspanel.aurora-home')
  await portalCard.getByRole('button', { name: '应用', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('该主题不支持所选区域')

  // Apply home theme to home area
  const homeCard = page.locator('[data-theme-area="home"]')
  await homeCard.locator('select').selectOption('org.dspanel.aurora-home')
  await homeCard.getByRole('button', { name: '应用', exact: true }).click()
  await expect(page.getByRole('status')).toContainText('已将「首页」切换为主题「极光首页」')

  // Restore admin area to builtin default
  const adminCard = page.locator('[data-theme-area="admin"]')
  await adminCard.getByRole('button', { name: '恢复默认', exact: true }).click()
  await expect(page.getByRole('status')).toContainText('已将「管理后台」恢复为内置默认主题')

  await assertCleanVisuals(page, 1440)
  await page.setViewportSize({ width: 390, height: 844 })
  await assertCleanVisuals(page, 390)
})

test('full-stack · install and independently switch 3 area themes with real PostgreSQL backend', async ({ browser, page }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(120_000)
  const baseEnv = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith('DS_')))
  const root = mkdtempSync(join(tmpdir(), 'ds-panel-theme-areas-'))
  const ext = process.platform === 'win32' ? '.exe' : ''
  const binary = join(root, 'ds-panel' + ext)
  const pgfixture = join(root, 'pgfixture' + ext)
  execFileSync('go', [...fixtureBuild, binary, './cmd/ds-panel'], { cwd: '..', env: baseEnv })
  execFileSync('go', ['build', '-o', pgfixture, './tests/pgfixture'], { cwd: '..', env: baseEnv })
  const bundles = JSON.parse(execFileSync('go', ['run', './extensions/samples/cmd/mkbundle'], { cwd: '..', env: baseEnv, encoding: 'utf8' }))

  const dbDir = mkdtempSync(join(root, 'db-'))
  const fixture = spawn(pgfixture, [dbDir], { cwd: '..' })
  let pgOut = ''
  fixture.stdout.on('data', d => { pgOut += d })
  const fixtureDone = once(fixture, 'close')
  await expect.poll(() => pgOut.includes('\n') || fixture.exitCode !== null, { timeout: 30_000 }).toBe(true)
  const db = JSON.parse(pgOut.split('\n')[0])

  const cwd = mkdtempSync(join(root, 'site-'))
  let logs = ''
  const child = spawn(binary, fixtureServe(), { cwd, env: { ...baseEnv, ...db } })
  child.stdout.on('data', d => { logs += d })
  child.stderr.on('data', d => { logs += d })
  await expect.poll(() => logs.includes('HTTP listening on') || child.exitCode !== null, { timeout: 20_000 }).toBe(true)
  const origin = 'http://' + logs.match(/127\.0\.0\.1:\d+/)![0]
  const code = execFileSync(binary, ['init'], { cwd, env: baseEnv, encoding: 'utf8' }).trim()

  try {
    const email = 'owner@example.invalid'
    const password = randomBytes(18).toString('base64url') + '1zA!'
    const field = (label: string) => page.getByLabel(label, { exact: true })
    const btn = (name: string) => page.getByRole('button', { name, exact: true })
    await page.goto(origin)
    await field('一次性安装码').fill(code)
    await btn('验证并检测环境').click()
    await btn('配置数据库').click()
    await btn('验证并继续').click()
    await bindDomain(page)
    await field('站点名称').fill('主题演示站')
    await field('管理员邮箱').fill(email)
    await field('管理员密码').fill(password)
    await field('确认密码').fill(password)
    await btn('核对安装信息').click()
    await btn('确认并安装').click()
    await finishInstallToLogin(page)
    await page.goto(origin + '/login')
    await field('邮箱').fill(email)
    await field('密码').fill(password)
    await btn('登录').click()
    await expect(page).toHaveURL(origin + '/home')

    // Register test key and import all 3 area themes
    await page.goto(origin + '/admin/plugins')
    await page.getByRole('radio', { name: '信任根与端点' }).check()
    await btn('登记信任根').click()
    const dlg = page.getByRole('dialog')
    await dlg.getByLabel('密钥编号', { exact: true }).fill('tide')
    await dlg.getByLabel('发布者', { exact: true }).fill(bundles.publisher)
    await dlg.getByLabel('Ed25519 公钥（32 字节 Base64）', { exact: true }).fill(bundles.themeKey)
    await dlg.getByRole('checkbox').check()
    await dlg.getByLabel('当前账号密码', { exact: true }).fill(password)
    await btn('验证身份').click()
    await expect(dlg.getByText('已验证身份')).toBeVisible()
    await btn('保存').click()
    await expect(dlg).toHaveCount(0)

    for (const pkg of [bundles.homeTheme, bundles.portalTheme, bundles.adminTheme]) {
      await btn('离线导入').click()
      await dlg.getByLabel('或粘贴插件包 Base64', { exact: true }).fill(pkg.packageBase64)
      await dlg.locator('textarea').fill(JSON.stringify(pkg.envelope))
      await btn('核验并导入').click()
      await expect(dlg).toHaveCount(0)
    }

    await page.getByRole('radio', { name: '主题管理' }).check()

    // Reject applying home-only theme to admin area
    const adminCard = page.locator('[data-theme-area="admin"]')
    await adminCard.locator('select').selectOption('org.dspanel.aurora-home')
    await adminCard.getByRole('button', { name: '应用', exact: true }).click()
    await expect(page.getByRole('alert')).toContainText('该主题不支持所选区域')

    // Bind each area independently
    for (const [area, id] of [
      ['home', 'org.dspanel.aurora-home'],
      ['portal', 'org.dspanel.nebula-portal'],
      ['admin', 'org.dspanel.celadon-admin'],
    ]) {
      const card = page.locator(`[data-theme-area="${area}"]`)
      await card.locator('select').selectOption(id)
      await card.getByRole('button', { name: '应用', exact: true }).click()
      await expect(page.getByRole('status')).toContainText('切换为主题')
    }

    // Verify admin overview shows celadon admin theme
    await page.goto(origin + '/admin/overview')
    await expect(page.getByRole('heading', { name: '青瓷运营指挥台' })).toBeVisible()
    await expect(page.getByText('青瓷运维')).toBeVisible()

    // Verify portal /home shows nebula portal theme
    await page.goto(origin + '/home')
    await expect(page.getByRole('heading', { name: '曜石用户工作台' })).toBeVisible()
    await expect(page.getByRole('link', { name: '选购云主机' })).toBeVisible()

    // Verify anonymous visitor on /login sees aurora home theme
    const visitorCtx = await browser.newContext({ ignoreHTTPSErrors: true })
    const visitorPage = await visitorCtx.newPage()
    await visitorPage.goto(origin + '/login')
    await expect(visitorPage.getByText('极光云服务门户')).toBeVisible()
    await expect(visitorPage.getByText('多区域节点')).toBeVisible()
    await visitorCtx.close()

    // Restore home theme to default and verify visitor falls back while portal/admin keep custom themes
    await page.goto(origin + '/admin/plugins#tab=themes')
    await page.locator('[data-theme-area="home"]').getByRole('button', { name: '恢复默认', exact: true }).click()
    await expect(page.getByRole('status')).toContainText('已将「首页」恢复为内置默认主题')

    const visitorCtx2 = await browser.newContext({ ignoreHTTPSErrors: true })
    const visitorPage2 = await visitorCtx2.newPage()
    await visitorPage2.goto(origin + '/login')
    await expect(visitorPage2.getByText('极光云服务门户')).toHaveCount(0)
    await visitorCtx2.close()

    await page.goto(origin + '/home')
    await expect(page.getByRole('heading', { name: '曜石用户工作台' })).toBeVisible()
  } finally {
    if (child.exitCode === null && child.signalCode === null) {
      const exit = once(child, 'exit')
      child.kill()
      await exit
    }
    fixture.stdin.end()
    await fixtureDone
    rmSync(root, { recursive: true, force: true })
  }
})
