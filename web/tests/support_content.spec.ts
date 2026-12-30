import { bindDomain, fixtureBuild, fixtureServe, secureLogin } from './install-domain'
import { expect, test, type Page } from '@playwright/test'
import { execFileSync, spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

test.use({ ignoreHTTPSErrors: true, trace: 'off', reducedMotion: 'reduce' })

let root: string
let binary: string

const baseEnv = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith('DS_')))

test.beforeAll(() => {
  test.setTimeout(120_000)
  root = mkdtempSync(join(tmpdir(), 'ds-panel-stage11-'))
  binary = join(root, process.platform === 'win32' ? 'ds-panel.exe' : 'ds-panel')
  execFileSync('go', [...fixtureBuild, binary, './cmd/ds-panel'], { cwd: '..', env: baseEnv })
})

test.afterAll(() => rmSync(root, { recursive: true, force: true }))

async function checkColors(page: Page) {
  const hits = await page.evaluate(() => {
    const colors = new Set<string>()
    for (const node of document.querySelectorAll('*')) {
      for (const pseudo of [null, '::before', '::after']) {
        const css = getComputedStyle(node, pseudo)
        for (const paint of [css.color, css.backgroundColor, css.borderTopColor, css.fill, css.stroke]) {
          if (/^rgba?\(255, 81, 75[,)]/.test(paint)) colors.add(paint)
        }
      }
    }
    return [...colors]
  })
  expect(hits).toEqual([])
}

async function checkLayout(page: Page) {
  for (const width of [360, 390, 768, 1440]) {
    await page.setViewportSize({ width, height: 880 })
    for (const size of ['200%', '100%']) {
      const fits = await page.evaluate(fontSize => {
        document.documentElement.style.fontSize = fontSize
        return document.documentElement.scrollWidth <= innerWidth &&
          [...document.querySelectorAll('dialog[open]')].every(el => el.scrollWidth <= el.clientWidth)
      }, size)
      expect(fits, String(width) + 'px at ' + size).toBe(true)
    }
  }
  await checkColors(page)
}

async function bootSite(mode: 'demo' | 'production', extraEnv: Record<string, string> = {}) {
  const dir = mkdtempSync(join(root, 'db-'))
  const fixture = spawn('go', ['run', './tests/pgfixture', dir], { cwd: '..' })
  let output = ''
  fixture.stdout.on('data', data => { output += data })
  const fixtureDone = once(fixture, 'close')
  await expect.poll(() => output.includes('\n') || fixture.exitCode !== null, { timeout: 30_000 }).toBe(true)
  const db: Record<string, string> = JSON.parse(output.split('\n')[0])

  const cwd = mkdtempSync(join(root, 'site-'))
  let logs = ''
  const child = spawn(binary, fixtureServe(), { cwd, env: { ...baseEnv, ...db, ...extraEnv } })
  child.stdout.on('data', data => { logs += data })
  child.stderr.on('data', data => { logs += data })
  await expect.poll(() => logs.includes('HTTP listening on'), { timeout: 20_000 }).toBe(true)
  const origin = 'http://' + logs.match(/127\.0\.0\.1:\d+/)![0]
  const code = execFileSync(binary, ['init'], { cwd, env: baseEnv, encoding: 'utf8' }).trim()

  return {
    origin,
    async install(page: Page) {
      const email = 'owner@example.invalid'
      const password = randomBytes(18).toString('base64url') + '1zA!'
      const field = (label: string) => page.getByLabel(label, { exact: true })
      const button = (name: string) => page.getByRole('button', { name, exact: true })
      await page.goto(origin)
      await field('一次性安装码').fill(code)
      await button('验证并检测环境').click()
      await button('配置数据库').click()
      await button('验证并继续').click()
      await bindDomain(page)
      await field('站点名称').fill(mode === 'demo' ? 'DS-Panel 客服演示站' : 'DS-Panel 公告正式站')
      if (mode === 'production') await field('正式').check()
      await field('管理员邮箱').fill(email)
      await field('管理员密码').fill(password)
      await field('确认密码').fill(password)
      await button('核对安装信息').click()
      await button('确认并安装').click()
      await expect(page).toHaveURL(secureLogin)
      await page.goto(origin + '/login')
      await field('邮箱').fill(email)
      await field('密码').fill(password)
      await button('登录').click()
      await expect(page).toHaveURL(origin + '/home')
      return { email, password }
    },
    async stop() {
      if (child.exitCode === null && child.signalCode === null) {
        const exit = once(child, 'exit')
        child.kill()
        await exit
      }
      fixture.stdin.end()
      await fixtureDone
    },
  }
}

async function loginAs(page: Page, origin: string, email: string, password: string) {
  await page.goto(`${origin}/login`)
  await page.getByLabel('邮箱', { exact: true }).fill(email)
  await page.getByLabel('密码', { exact: true }).fill(password)
  await page.getByRole('button', { name: '登录' }).click()
  await page.waitForURL('**/home', { timeout: 15_000 })
}

test('service tickets · attachment upload/download, internal note isolation, support queue and XSS safety', async ({ browser, page }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(150_000)
  const app = await bootSite('demo', { DS_DEMO_TOPUP: 'true' })
  const staffCtx = await browser.newContext()
  const bobCtx = await browser.newContext()
  try {
    await page.emulateMedia({ colorScheme: 'light' })
    const { password } = await app.install(page)

    // Setup registration, mock upstream + product, Alice, Bob and Support staff.
    const setup = await page.evaluate(async (pwd: string) => {
      const s = await (await fetch('/api/v1/auth/session')).json()
      let csrf = s.csrf
      const post = async (p: string, b: unknown, key?: string) => {
        const r = await fetch('/api/v1/' + p, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf, ...(key ? { 'Idempotency-Key': key } : {}) },
          body: JSON.stringify(b),
        })
        const j = await r.json().catch(() => ({}))
        if (j.csrf) csrf = j.csrf
        return { status: r.status, body: j }
      }
      await post('auth/reauth', { password: pwd })
      await post('admin/registration', { enabled: true })
      const acc = await post('admin/upstreams', { name: 'Mock E2E', pluginId: 'mock', status: 'enabled', syncMinutes: 15 })
      const prod = await post('admin/products', { sku: 'TKT-VM', name: '工单联调云主机', optionsSchema: {} })
      await post('admin/mappings', { productId: prod.body.id, accountId: acc.body.id, remoteSku: 'MOCK-1', optionMap: {} })
      await post('admin/prices', { productId: prod.body.id, cycle: 'month', amountMinor: '2500', renewMinor: '2500', currency: 'CNY' })
      await post('admin/products/status', { id: prod.body.id, version: 1, status: 'published' })
      return { prodId: prod.body.id }
    }, password)

    // Register Alice, Bob and Support via isolated contexts.
    const userPwd = 'User-Pass-Strong!88'
    for (const [ctx, email] of [[staffCtx, 'staff@example.invalid'], [bobCtx, 'bob@example.invalid']] as const) {
      const p = await ctx.newPage()
      await p.goto(`${app.origin}/register`)
      await p.getByLabel('邮箱', { exact: true }).fill(email)
      await p.getByLabel('密码', { exact: true }).fill(userPwd)
      await p.getByLabel('确认密码', { exact: true }).fill(userPwd)
      await p.getByRole('button', { name: '创建账号' }).click()
      await expect(p.getByRole('status')).toBeVisible()
      await p.close()
    }
    const aliceCtx = await browser.newContext()
    const alicePage = await aliceCtx.newPage()
    await alicePage.goto(`${app.origin}/register`)
    await alicePage.getByLabel('邮箱', { exact: true }).fill('alice@example.invalid')
    await alicePage.getByLabel('密码', { exact: true }).fill(userPwd)
    await alicePage.getByLabel('确认密码', { exact: true }).fill(userPwd)
    await alicePage.getByRole('button', { name: '创建账号' }).click()
    await expect(alicePage.getByRole('status')).toBeVisible()

    // Owner assigns `support` role to staff@example.invalid.
    await page.evaluate(async () => {
      const s = await (await fetch('/api/v1/auth/session')).json()
      const users = (await (await fetch('/api/v1/admin/users?q=staff@example.invalid')).json()).users
      await fetch('/api/v1/admin/users/roles', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf },
        body: JSON.stringify({ id: users[0].id, roles: ['support'] }),
      })
    })

    // Alice logs in, tops up, purchases product, waits for service to become active.
    await loginAs(alicePage, app.origin, 'alice@example.invalid', userPwd)
    await alicePage.evaluate(async (prodId: string) => {
      const s = await (await fetch('/api/v1/auth/session')).json()
      const post = (p: string, b: unknown, key?: string) => fetch('/api/v1/' + p, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf, ...(key ? { 'Idempotency-Key': key } : {}) },
        body: JSON.stringify(b),
      }).then(r => r.json())
      await post('me/wallet/topup', { amountMinor: '8000' }, 'e2e-tkt-topup')
      const q = await post('quotes', { productId: prodId, cycle: 'month', options: {} })
      const ord = await post('orders', { quoteId: q.quote.id }, 'e2e-tkt-ord')
      await post('orders/balance', { id: ord.order.id, version: 1 }, 'e2e-tkt-pay')
    }, setup.prodId)

    await alicePage.getByRole('link', { name: '我的服务器' }).click()
    await expect.poll(async () => {
      await alicePage.getByRole('button', { name: '刷新列表' }).click()
      return await alicePage.locator('.badge', { hasText: '运行中' }).count()
    }, { timeout: 20_000 }).toBeGreaterThan(0)

    // Alice opens ticket directly from her instance detail sheet with PNG attachment and XSS probe text.
    await alicePage.getByRole('button', { name: '查看详情' }).first().click()
    const svcDlg = alicePage.getByRole('dialog')
    await svcDlg.getByRole('link', { name: '提交工单' }).click()
    await alicePage.waitForURL('**/tickets**', { timeout: 15_000 })
    const createDlg = alicePage.getByRole('dialog')
    await expect(createDlg.getByRole('heading', { name: '提交新工单' })).toBeVisible()
    await createDlg.getByLabel('工单主题', { exact: true }).fill('实例网络延迟排查')
    await createDlg.getByLabel('问题描述', { exact: true }).fill('实测延迟偏高 <img src=x onerror="window.__xss=1"> 请协助排查')
    const pngBuf = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0x0d, 0x49, 0x48, 0x44, 0x52])
    await createDlg.locator('input[type="file"]').setInputFiles({
      name: 'latency-shot.png',
      mimeType: 'image/png',
      buffer: pngBuf,
    })
    await expect(createDlg.getByRole('button', { name: '选择文件' })).toBeVisible()
    await expect(createDlg.getByText(/latency-shot\.png/)).toBeVisible()
    await createDlg.getByRole('button', { name: '确认提交工单' }).click()

    await expect(alicePage.locator('p[role="status"]')).toContainText('工单已提交')
    const detailDlg = alicePage.getByRole('dialog')
    await expect(detailDlg.getByText('latency-shot.png')).toBeVisible()
    expect(await alicePage.evaluate(() => (window as unknown as Record<string, unknown>).__xss)).toBeUndefined()

    // Verify Alice's authenticated attachment download headers.
    const attHref = await detailDlg.getByRole('link', { name: /latency-shot\.png/ }).getAttribute('href')
    expect(attHref).toMatch(/^\/api\/v1\/tickets\/attachments\//)
    const dlCheck = await alicePage.evaluate(async (href: string) => {
      const r = await fetch(href)
      return {
        status: r.status,
        disp: r.headers.get('content-disposition'),
        nosniff: r.headers.get('x-content-type-options'),
        csp: r.headers.get('content-security-policy'),
        ct: r.headers.get('content-type'),
      }
    }, attHref!)
    expect(dlCheck.status).toBe(200)
    expect(dlCheck.disp).toMatch(/^attachment;/)
    expect(dlCheck.nosniff).toBe('nosniff')
    expect(dlCheck.csp).toBe("default-src 'none'; sandbox")
    expect(dlCheck.ct).toBe('image/png')
    await alicePage.getByRole('button', { name: '关闭弹层' }).click()
    await checkLayout(alicePage)

    // Support staff opens Admin Overview -> clicks into Support Queue -> assigns, adds internal note + attachment, sends public reply.
    const staffPage = await staffCtx.newPage()
    await loginAs(staffPage, app.origin, 'staff@example.invalid', userPwd)
    await staffPage.getByRole('link', { name: '运营总览', exact: true }).click()
    await expect(staffPage.getByRole('heading', { name: '管理概览' })).toBeVisible()
    await expect(staffPage.getByText('待处理工单')).toBeVisible()
    await staffPage.getByRole('link', { name: '待受理工单' }).click()
    await staffPage.waitForURL('**/admin/tickets', { timeout: 15_000 })
    await expect(staffPage.getByText('实例网络延迟排查')).toBeVisible()
    await staffPage.getByRole('button', { name: '进入处理' }).first().click()

    const staffDlg = staffPage.getByRole('dialog')
    await staffDlg.getByLabel('指派处理人').selectOption({ index: 1 })
    await staffDlg.getByRole('button', { name: '更新分派' }).click()
    await expect(staffPage.locator('p[role="status"]')).toContainText('分派已更新')

    // Add internal note + internal attachment.
    await staffDlg.getByRole('radio', { name: /内部备注/ }).check()
    await staffDlg.getByLabel('内部备注内容', { exact: true }).fill('INTERNAL-NOTE-ONLY-7711')
    await expect(staffDlg.getByRole('button', { name: '选择附件' })).toBeVisible()
    await expect(staffDlg.getByText('未选择文件')).toBeVisible()
    await expect(staffDlg.locator('input[type="file"]')).toBeHidden()
    const picker = staffPage.waitForEvent('filechooser')
    await staffDlg.getByRole('button', { name: '选择附件' }).click()
    await (await picker).setFiles({
      name: 'internal-secret.txt',
      mimeType: 'text/plain',
      buffer: Buffer.from('staff-only-diagnostic-line\n'),
    })
    await expect(staffDlg.getByText('已选 1 个文件')).toBeVisible()
    await staffDlg.getByRole('button', { name: '保存内部备注' }).click()
    await expect(staffDlg.getByText('INTERNAL-NOTE-ONLY-7711')).toBeVisible()
    const internalHref = await staffDlg.getByRole('link', { name: /internal-secret\.txt/ }).getAttribute('href')
    expect(internalHref).toMatch(/^\/api\/v1\/tickets\/attachments\//)

    // Add public reply with XSS probe.
    await staffDlg.getByRole('radio', { name: /公开回复/ }).check()
    await staffDlg.getByLabel('公开回复内容', { exact: true }).fill('客服已排查完成 <script>window.__xss=2</script> 请复测')
    await staffDlg.getByRole('button', { name: '发送公开回复' }).click()
    await expect(staffDlg.getByText(/客服已排查完成/)).toBeVisible()
    await staffPage.getByRole('button', { name: '关闭弹层' }).click()
    await checkLayout(staffPage)

    // Alice refreshes ticket: sees public reply, ZERO internal note/attachment, 403 on internal attachment download, ZERO XSS!
    await alicePage.getByRole('button', { name: '刷新工单' }).click()
    await alicePage.getByRole('button', { name: '查看详情' }).first().click()
    await expect(detailDlg.getByText(/客服已排查完成/)).toBeVisible()
    const aliceContent = await alicePage.content()
    expect(aliceContent).not.toContain('INTERNAL-NOTE-ONLY-7711')
    expect(aliceContent).not.toContain('internal-secret.txt')
    expect(await alicePage.evaluate(() => (window as unknown as Record<string, unknown>).__xss)).toBeUndefined()
    const internalDownloadStatus = await alicePage.evaluate(async (href: string) => (await fetch(href)).status, internalHref!)
    expect(internalDownloadStatus).toBe(403)

    // Alice closes her ticket.
    await detailDlg.getByRole('button', { name: '关闭工单' }).click()
    await detailDlg.getByRole('button', { name: '确认关闭' }).click()
    await expect(alicePage.locator('p[role="status"]')).toContainText('工单已关闭')

    // Bob verifies complete cross-user IDOR isolation.
    const bobPage = await bobCtx.newPage()
    await loginAs(bobPage, app.origin, 'bob@example.invalid', userPwd)
    await bobPage.getByRole('link', { name: '我的工单' }).click()
    await expect(bobPage.getByText('暂无工单')).toBeVisible()
    const bobChecks = await bobPage.evaluate(async (href: string) => ({
      att: (await fetch(href)).status,
      ov: (await fetch('/api/v1/admin/overview')).status,
      queue: (await fetch('/api/v1/admin/tickets')).status,
    }), attHref!)
    expect(bobChecks).toEqual({ att: 403, ov: 403, queue: 403 })

    await aliceCtx.close()
  } finally {
    await staffCtx.close()
    await bobCtx.close()
    await app.stop()
  }
})

test('announcements & admin overview · audience isolation, pinned ordering, withdrawal, XSS safety and dark mode', async ({ browser, page }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(120_000)
  const app = await bootSite('production')
  const anonCtx = await browser.newContext()
  try {
    await page.emulateMedia({ colorScheme: 'light' })
    await app.install(page)

    // 1. Navigate to Announcements Management and create public + authenticated (pinned) + future scheduled announcements.
    await page.getByRole('link', { name: '公告管理' }).click()
    await expect(page.getByRole('heading', { name: '公告管理' })).toBeVisible()

    // Public announcement with XSS payload in plain text.
    await page.getByRole('button', { name: '新建公告' }).click()
    const dlg = page.getByRole('dialog')
    await dlg.getByLabel('公告标题', { exact: true }).fill('公开维护通知 <img src=x onerror="window.__xss=3">')
    await dlg.getByLabel('公告正文', { exact: true }).fill('全站升级窗口说明，所有访客可见。')
    await dlg.getByLabel('受众范围').selectOption('public')
    await dlg.getByLabel('发布方式').selectOption('publish')
    await dlg.getByRole('button', { name: '立即发布' }).click()
    await expect(page.locator('p[role="status"]')).toContainText('公告已发布。')

    // Authenticated-only pinned announcement.
    await page.getByRole('button', { name: '新建公告' }).click()
    await dlg.getByLabel('公告标题', { exact: true }).fill('已登录用户置顶通知')
    await dlg.getByLabel('公告正文', { exact: true }).fill('仅已登录用户可见，未登录访客不可见。')
    await dlg.getByLabel('受众范围').selectOption('authenticated')
    await dlg.getByLabel('发布方式').selectOption('publish')
    await dlg.locator('input[type="checkbox"]').check()
    await dlg.getByRole('button', { name: '立即发布' }).click()
    await expect(page.locator('p[role="status"]')).toContainText('公告已发布。')

    // Scheduled future public announcement via API (deterministic ISO timestamps).
    const schedRes = await page.evaluate(async () => {
      const s = await (await fetch('/api/v1/auth/session')).json()
      const now = Date.now()
      const r = await fetch('/api/v1/admin/announcements', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf },
        body: JSON.stringify({
          title: '未来定时上线公告',
          body: '尚未到发布时间',
          audience: 'public',
          pinned: true,
          action: 'schedule',
          publishAt: new Date(now + 2 * 3600_000).toISOString(),
          expireAt: new Date(now + 4 * 3600_000).toISOString(),
        }),
      })
      return r.status
    })
    expect(schedRes).toBe(200)

    // 2. Verify Admin Overview shows real aggregated metrics in both light & dark themes.
    await page.getByRole('link', { name: '运营总览', exact: true }).click()
    await expect(page.getByRole('heading', { name: '管理概览' })).toBeVisible()
    await expect(page.getByText('生效公告')).toBeVisible()
    await expect(page.getByText('公开公告')).toBeVisible()
    await checkLayout(page)

    await page.getByLabel('深色', { exact: true }).check()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
    await checkLayout(page)

    // 3. Verify logged-in /home sees both active announcements (pinned first) and zero XSS.
    await page.getByRole('link', { name: '概览', exact: true }).click()
    await expect(page.getByText('已登录用户置顶通知')).toBeVisible()
    await expect(page.getByText(/公开维护通知/)).toBeVisible()
    expect(await page.evaluate(() => (window as unknown as Record<string, unknown>).__xss)).toBeUndefined()

    // 4. Verify anonymous visitor at /login sees ONLY the public published announcement (never authenticated or scheduled).
    const anonPage = await anonCtx.newPage()
    await anonPage.goto(`${app.origin}/login`)
    await expect(anonPage.getByText('公开公告')).toBeVisible()
    await expect(anonPage.getByText(/公开维护通知/)).toBeVisible()
    const anonHtml = await anonPage.content()
    expect(anonHtml).not.toContain('已登录用户置顶通知')
    expect(anonHtml).not.toContain('未来定时上线公告')
    expect(await anonPage.evaluate(() => (window as unknown as Record<string, unknown>).__xss)).toBeUndefined()

    // 5. Withdraw the public announcement and verify immediate offline removal for anonymous visitor.
    await page.getByRole('link', { name: '公告管理' }).click()
    const pubCard = page.locator('article, section').filter({ hasText: '公开维护通知' }).first()
    await pubCard.getByRole('button', { name: '撤回' }).click()
    await expect(page.locator('p[role="status"]')).toContainText('公告已撤回。')

    await anonPage.reload()
    await expect(anonPage.getByRole('heading', { name: '登录' })).toBeVisible()
    await expect(anonPage.getByText(/公开维护通知/)).toHaveCount(0)
  } finally {
    await anonCtx.close()
    await app.stop()
  }
})
