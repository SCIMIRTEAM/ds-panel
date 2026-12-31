import { bindDomain, fixtureBuild, fixtureServe, secureLogin } from './install-domain'
import { expect, test, type Page } from '@playwright/test'
import { execFileSync, spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { mkdirSync, mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

test.use({ ignoreHTTPSErrors: true, trace: 'off', reducedMotion: 'reduce', colorScheme: 'light' })

let root: string
let binary: string

const baseEnv = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith('DS_')))

const customFaviconSvg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">
  <circle cx="32" cy="32" r="30" fill="#0F766E"/>
  <polygon points="32,10 38,24 53,24 41,34 45,49 32,40 19,49 23,34 11,24 26,24" fill="#F59E0B"/>
</svg>`

test.beforeAll(() => {
  test.setTimeout(120_000)
  root = mkdtempSync(join(tmpdir(), 'ds-panel-site-'))
  binary = join(root, process.platform === 'win32' ? 'ds-panel.exe' : 'ds-panel')
  execFileSync('go', [...fixtureBuild, binary, './cmd/ds-panel'], { cwd: '..', env: baseEnv })
})

test.afterAll(() => rmSync(root, { recursive: true, force: true }))

async function checkNoForbiddenPaint(page: Page) {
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

async function waitForVisualReady(page: Page) {
  await page.evaluate(async () => {
    await document.fonts.ready
    const imgs = [...document.querySelectorAll('img')].filter(img => {
      const style = getComputedStyle(img)
      return style.display !== 'none' && style.visibility !== 'hidden'
    })
    await Promise.all(imgs.map(img => img.complete ? Promise.resolve() : new Promise<void>(resolve => {
      img.addEventListener('load', () => resolve(), { once: true })
      img.addEventListener('error', () => resolve(), { once: true })
    })))
    await Promise.all(document.getAnimations().map(anim => anim.finished.catch(() => {})))
    await new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve())))
  })
  const brokenImages = await page.evaluate(() =>
    [...document.querySelectorAll('img')]
      .filter(img => {
        const rect = img.getBoundingClientRect()
        return rect.width > 0 && rect.height > 0 && (!img.complete || img.naturalWidth === 0)
      })
      .map(img => img.getAttribute('src') || ''),
  )
  expect(brokenImages).toEqual([])
}

async function expectNoHorizontalOverflow(page: Page, label: string) {
  const overflow = await page.evaluate(() => ({
    scrollWidth: document.documentElement.scrollWidth,
    innerWidth: window.innerWidth,
  }))
  expect(overflow.scrollWidth, `${label}: scrollWidth ${overflow.scrollWidth} > innerWidth ${overflow.innerWidth}`)
    .toBeLessThanOrEqual(overflow.innerWidth)
}

async function createStarLogoPng(page: Page) {
  const base64 = await page.evaluate(() => {
    const canvas = document.createElement('canvas')
    canvas.width = 128
    canvas.height = 128
    const ctx = canvas.getContext('2d')!
    const grad = ctx.createLinearGradient(0, 0, 128, 128)
    grad.addColorStop(0, '#0F766E')
    grad.addColorStop(1, '#0EA5E9')
    ctx.fillStyle = grad
    ctx.beginPath()
    ctx.arc(64, 64, 60, 0, Math.PI * 2)
    ctx.fill()

    ctx.strokeStyle = '#E0F2FE'
    ctx.lineWidth = 5
    ctx.beginPath()
    ctx.arc(64, 64, 52, 0, Math.PI * 2)
    ctx.stroke()

    ctx.fillStyle = '#F59E0B'
    ctx.beginPath()
    for (let i = 0; i < 10; i++) {
      const r = i % 2 === 0 ? 34 : 15
      const angle = -Math.PI / 2 + (i * Math.PI) / 5
      const x = 64 + Math.cos(angle) * r
      const y = 64 + Math.sin(angle) * r
      if (i === 0) ctx.moveTo(x, y)
      else ctx.lineTo(x, y)
    }
    ctx.closePath()
    ctx.fill()

    return canvas.toDataURL('image/png').split(',')[1]
  })
  return Buffer.from(base64, 'base64')
}

async function bootSite(extraEnv: Record<string, string> = {}) {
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
    async installWithBlankName(page: Page) {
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

      // Leave site name intentionally blank so the server saves default DS-Panel.
      await expect(field('站点名称')).toHaveValue('')
      await field('管理员邮箱').fill(email)
      await field('管理员密码').fill(password)
      await field('确认密码').fill(password)
      await button('核对安装信息').click()
      await expect(page.getByText('DS-Panel', { exact: true })).toBeVisible()
      await button('确认并安装').click()
      await expect(page).toHaveURL(secureLogin)

      await page.goto(origin + '/login')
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

test('real server site settings: default install, persistence, branding, currency symbol, authz and screenshots', async ({ browser, page }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(150_000)

  const shotDir = process.env.SITE_SCREENSHOT_DIR?.trim() || ''
  if (shotDir) mkdirSync(shotDir, { recursive: true })

  const app = await bootSite({ DS_DEMO_TOPUP: 'true' })
  const anonCtx = await browser.newContext({ ignoreHTTPSErrors: true, reducedMotion: 'reduce', colorScheme: 'light' })

  try {
    await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'reduce' })
    await page.setViewportSize({ width: 1440, height: 1000 })

    // 1. Install with blank site name and verify default DS-Panel + default logo before login.
    const { email, password } = await app.installWithBlankName(page)
    await expect(page.locator('.showcase-brand svg[role="img"][aria-label="DS-Panel"]')).toBeVisible()
    await expect(page.locator('.showcase-brand img.brand-mark')).toHaveAttribute('src', /logo.*\.svg/)

    // Login as owner and verify default branding on /home.
    await page.getByLabel('邮箱', { exact: true }).fill(email)
    await page.getByLabel('密码', { exact: true }).fill(password)
    await page.getByRole('button', { name: '登录', exact: true }).click()
    await expect(page).toHaveURL(app.origin + '/home')
    await expect(page.locator('.sidebar svg[role="img"][aria-label="DS-Panel"]')).toBeVisible()
    await expect(page.locator('.sidebar img.brand-mark')).toHaveAttribute('src', /logo.*\.svg/)
    await expect(page.locator('.hero-banner .site strong')).toHaveText('DS-Panel')

    // 2. Navigate to Admin Site Settings and verify UI copy.
    await page.getByRole('link', { name: '站点设置', exact: true }).click()
    await expect(page).toHaveURL(app.origin + '/admin/settings')
    await expect(page.getByRole('heading', { level: 1, name: '站点设置' })).toBeVisible()
    await expect(page.locator('.page-header p')).toHaveCount(0)
    await expect(page.getByLabel('站点名称', { exact: true })).toHaveValue('DS-Panel')
    await expect(page.getByLabel('备案号', { exact: true })).toHaveAttribute('placeholder', '示例：备案号')

    // 3. Upload visually distinct PNG light logo and SVG favicon via UI.
    const starPng = await createStarLogoPng(page)
    await page.getByLabel('浅色标志文件', { exact: true }).setInputFiles({
      name: 'star-logo.png',
      mimeType: 'image/png',
      buffer: starPng,
    })
    await expect(page.getByRole('status')).toHaveText('浅色标志已更新。')
    await expect(page.locator('.sidebar img.brand-mark')).toHaveAttribute('src', /\/site-assets\/logo-light\?v=/)

    await page.getByLabel('网站图标文件', { exact: true }).setInputFiles({
      name: 'star-favicon.svg',
      mimeType: 'image/svg+xml',
      buffer: Buffer.from(customFaviconSvg, 'utf8'),
    })
    await expect(page.getByRole('status')).toHaveText('网站图标已更新。')
    await expect(page.locator('link[rel~="icon"]')).toHaveAttribute('href', /\/site-assets\/favicon\?v=/)

    // 4. Fill all site settings and save.
    const cfg = {
      name: '星河云端',
      subtitle: '弹性云计算与托管服务平台',
      description: '提供高可用云服务器、全球节点网络与全天候运维支持。',
      footer: '© 2026 星河云端 保留所有权利',
      icp: '京ICP备20260001号',
      contactEmail: 'service@xinghe.example',
      contactQQ: '88660012',
      contactTelegram: '@xinghe_cloud',
      contactPhone: '400-800-2026',
      seoTitle: '星河云端 - 弹性云计算平台',
      seoDescription: '星河云端提供稳定可靠的云服务器与托管服务',
      seoKeywords: '云服务器,弹性计算,主机托管',
      currencySymbol: 'CN¥',
    }
    await page.getByLabel('站点名称', { exact: true }).fill(cfg.name)
    await page.getByLabel('副标题', { exact: true }).fill(cfg.subtitle)
    await page.getByLabel('站点简介', { exact: true }).fill(cfg.description)
    await page.getByLabel('页脚文字', { exact: true }).fill(cfg.footer)
    await page.getByLabel('备案号', { exact: true }).fill(cfg.icp)
    await page.getByLabel('客服邮箱', { exact: true }).fill(cfg.contactEmail)
    await page.getByLabel('QQ群', { exact: true }).fill(cfg.contactQQ)
    await page.getByLabel('Telegram', { exact: true }).fill(cfg.contactTelegram)
    await page.getByLabel('联系电话', { exact: true }).fill(cfg.contactPhone)
    await page.getByLabel('搜索标题', { exact: true }).fill(cfg.seoTitle)
    await page.getByLabel('搜索描述', { exact: true }).fill(cfg.seoDescription)
    await page.getByLabel('搜索关键词', { exact: true }).fill(cfg.seoKeywords)
    await page.getByLabel('展示时区', { exact: true }).selectOption('Asia/Shanghai')
    await page.getByLabel('币种符号', { exact: true }).fill(cfg.currencySymbol)

    await page.getByRole('button', { name: '保存设置', exact: true }).click()
    await expect(page.getByRole('status')).toHaveText('站点设置已保存。')

    // 5. Reload and verify persistence across refresh (also clears transient status notice before screenshots).
    await page.reload()
    await expect(page.getByLabel('站点名称', { exact: true })).toHaveValue(cfg.name)
    await expect(page.getByLabel('副标题', { exact: true })).toHaveValue(cfg.subtitle)
    await expect(page.getByLabel('站点简介', { exact: true })).toHaveValue(cfg.description)
    await expect(page.getByLabel('页脚文字', { exact: true })).toHaveValue(cfg.footer)
    await expect(page.getByLabel('备案号', { exact: true })).toHaveValue(cfg.icp)
    await expect(page.getByLabel('客服邮箱', { exact: true })).toHaveValue(cfg.contactEmail)
    await expect(page.getByLabel('QQ群', { exact: true })).toHaveValue(cfg.contactQQ)
    await expect(page.getByLabel('Telegram', { exact: true })).toHaveValue(cfg.contactTelegram)
    await expect(page.getByLabel('联系电话', { exact: true })).toHaveValue(cfg.contactPhone)
    await expect(page.getByLabel('搜索标题', { exact: true })).toHaveValue(cfg.seoTitle)
    await expect(page.getByLabel('搜索描述', { exact: true })).toHaveValue(cfg.seoDescription)
    await expect(page.getByLabel('搜索关键词', { exact: true })).toHaveValue(cfg.seoKeywords)
    await expect(page.getByLabel('币种符号', { exact: true })).toHaveValue(cfg.currencySymbol)

    await expect(page.locator('.sidebar .wordmark-text')).toHaveText(cfg.name)
    await expect(page.locator('.sidebar img.brand-mark')).toHaveAttribute('src', /\/site-assets\/logo-light\?v=/)
    await expect(page.locator('link[rel~="icon"]')).toHaveAttribute('href', /\/site-assets\/favicon\?v=/)
    await expect(page).toHaveTitle(cfg.seoTitle)
    await expect(page.locator('meta[name="description"]')).toHaveAttribute('content', cfg.seoDescription)
    await expect(page.locator('meta[name="keywords"]')).toHaveAttribute('content', cfg.seoKeywords)

    // Capture desktop & mobile screenshots for /admin/settings.
    await page.setViewportSize({ width: 1440, height: 1000 })
    await waitForVisualReady(page)
    await checkNoForbiddenPaint(page)
    await expectNoHorizontalOverflow(page, 'site-settings desktop')
    if (shotDir) {
      await page.screenshot({ path: join(shotDir, 'site-settings-desktop.png'), fullPage: true })
    }

    await page.setViewportSize({ width: 390, height: 844 })
    await waitForVisualReady(page)
    await expectNoHorizontalOverflow(page, 'site-settings mobile')
    if (shotDir) {
      await page.screenshot({ path: join(shotDir, 'site-settings-mobile.png') })
    }

    // 6. Verify /home shows new branding and footer, and capture desktop & mobile screenshots.
    await page.setViewportSize({ width: 1440, height: 1000 })
    await page.goto(app.origin + '/home')
    await expect(page.locator('.sidebar .wordmark-text')).toHaveText(cfg.name)
    await expect(page.locator('.sidebar img.brand-mark')).toHaveAttribute('src', /\/site-assets\/logo-light\?v=/)
    await expect(page.locator('.hero-banner .site strong')).toHaveText(cfg.name)
    const homeFooter = page.locator('.workspace .site-footer')
    await expect(homeFooter).toContainText(cfg.subtitle)
    await expect(homeFooter).toContainText(cfg.description)
    await expect(homeFooter).toContainText(cfg.footer)
    await expect(homeFooter).toContainText(cfg.icp)
    await expect(homeFooter).toContainText(cfg.contactEmail)
    await expect(homeFooter).toContainText(cfg.contactQQ)
    await expect(homeFooter).toContainText(`Telegram：${cfg.contactTelegram}`)
    await expect(homeFooter).toContainText(cfg.contactPhone)

    await waitForVisualReady(page)
    await checkNoForbiddenPaint(page)
    await expectNoHorizontalOverflow(page, 'home desktop')
    if (shotDir) {
      await page.screenshot({ path: join(shotDir, 'home-desktop.png'), fullPage: true })
    }

    await page.setViewportSize({ width: 390, height: 844 })
    await waitForVisualReady(page)
    await expectNoHorizontalOverflow(page, 'home mobile')
    if (shotDir) {
      await page.screenshot({ path: join(shotDir, 'home-mobile.png') })
    }

    // 7. Verify custom currency symbol renders on wallet and shop amounts.
    await page.setViewportSize({ width: 1440, height: 1000 })
    await page.goto(app.origin + '/wallet')
    await expect(page.locator('.paper .kpi')).toHaveText('CN¥ 0.00')
    await page.getByRole('button', { name: '演示充值', exact: true }).click()
    await page.getByLabel('充值金额（CNY）', { exact: true }).fill('128.50')
    await page.getByRole('button', { name: '确认充值', exact: true }).click()
    await expect(page.locator('.paper .kpi')).toHaveText('CN¥ 128.50')
    await expect(page.locator('.ledger-table')).toContainText('CN¥ 128.50')

    // Create a published product and verify /shop renders custom currency symbol too.
    await page.evaluate(async (pwd: string) => {
      const s = await (await fetch('/api/v1/auth/session')).json()
      let csrf = s.csrf
      const post = async (p: string, b: unknown) => {
        const r = await fetch('/api/v1/' + p, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
          body: JSON.stringify(b),
        })
        const j = await r.json().catch(() => ({}))
        if (j.csrf) csrf = j.csrf
        return j
      }
      await post('auth/reauth', { password: pwd })
      const acc = await post('admin/upstreams', { name: '模拟上游', pluginId: 'mock', status: 'enabled', syncMinutes: 15 })
      const prod = await post('admin/products', { sku: 'STAR-VM', name: '星河轻量云', optionsSchema: {} })
      await post('admin/mappings', { productId: prod.id, accountId: acc.id, remoteSku: 'MOCK-1', optionMap: {} })
      await post('admin/prices', { productId: prod.id, cycle: 'month', amountMinor: '3600', renewMinor: '3600', currency: 'CNY' })
      await post('admin/products/status', { id: prod.id, version: 1, status: 'published' })
    }, password)

    await page.goto(app.origin + '/shop')
    await expect(page.locator('.price-value')).toHaveText('CN¥ 36.00')

    // 8. Verify /login shows new branding, favicon, SEO and footer for anonymous visitors.
    const anonPage = await anonCtx.newPage()
    await anonPage.setViewportSize({ width: 1440, height: 1000 })
    await anonPage.goto(app.origin + '/login')
    await expect(anonPage).toHaveTitle(cfg.seoTitle)
    await expect(anonPage.locator('.showcase-brand .wordmark-text')).toHaveText(cfg.name)
    await expect(anonPage.locator('.showcase-brand img.brand-mark')).toHaveAttribute('src', /\/site-assets\/logo-light\?v=/)
    await expect(anonPage.locator('link[rel~="icon"]')).toHaveAttribute('href', /\/site-assets\/favicon\?v=/)
    await expect(anonPage.locator('.showcase-desc')).toHaveText(cfg.subtitle)
    await expect(anonPage.locator('.site-footer')).toContainText(cfg.footer)
    await expect(anonPage.locator('.site-footer')).toContainText(cfg.icp)
    await waitForVisualReady(anonPage)

    // 9. Verify unauthenticated requests cannot read admin settings or mutate settings/assets.
    const unauthResults = await anonPage.evaluate(async () => {
      const getAdmin = (await fetch('/api/v1/admin/site-settings')).status
      const putRes = await fetch('/api/v1/admin/site-settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: '非法修改', language: 'zh-CN', timezone: 'Asia/Shanghai', revision: 1 }),
      })
      const fd = new FormData()
      fd.append('file', new Blob(['<svg xmlns="http://www.w3.org/2000/svg"/>'], { type: 'image/svg+xml' }), 'bad.svg')
      const postAsset = (await fetch('/api/v1/admin/site-settings/assets/logo-light', { method: 'POST', body: fd })).status
      const delAsset = (await fetch('/api/v1/admin/site-settings/assets/logo-light', { method: 'DELETE' })).status
      const publicSite = await (await fetch('/api/v1/site')).json()
      return { getAdmin, putStatus: putRes.status, postAsset, delAsset, publicName: publicSite.name, publicLogo: publicSite.logoLight }
    })
    expect([401, 403]).toContain(unauthResults.getAdmin)
    expect([401, 403]).toContain(unauthResults.putStatus)
    expect([401, 403]).toContain(unauthResults.postAsset)
    expect([401, 403]).toContain(unauthResults.delAsset)
    expect(unauthResults.publicName).toBe(cfg.name)
    expect(unauthResults.publicLogo).toMatch(/^\/site-assets\/logo-light\?v=/)

    await anonPage.close()
  } finally {
    await anonCtx.close()
    await app.stop()
  }
})
