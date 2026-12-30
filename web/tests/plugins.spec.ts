import { bindDomain, fixtureBuild, fixtureServe, secureLogin } from './install-domain'
import { expect, test, type Page } from '@playwright/test'
import { execFileSync, spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createDiagnostics } from './diagnostics'

test.use({ ignoreHTTPSErrors: true, trace: 'off', reducedMotion: 'reduce' })

let root: string
let binary: string
let pgfixture: string
let bundles: {
  themeKey: string
  themeV1: { packageBase64: string }
  themeV2: { packageBase64: string }
  catalog: unknown
  revokedCatalog: unknown
  keyId: string
  publisher: string
  publicKey: string
  v1: { packageBase64: string; envelope: Record<string, unknown> }
  v2: { packageBase64: string; envelope: Record<string, unknown> }
  v2Fail: { packageBase64: string; envelope: Record<string, unknown> }
  badSig: { packageBase64: string; envelope: Record<string, unknown> }
}

const baseEnv = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith('DS_')))

test.beforeAll(() => {
  test.setTimeout(120_000)
  root = mkdtempSync(join(tmpdir(), 'ds-panel-plugins-'))
  const ext = process.platform === 'win32' ? '.exe' : ''
  binary = join(root, 'ds-panel' + ext)
  pgfixture = join(root, 'pgfixture' + ext)
  execFileSync('go', [...fixtureBuild, binary, './cmd/ds-panel'], { cwd: '..', env: baseEnv })
  execFileSync('go', ['build', '-o', pgfixture, './tests/pgfixture'], { cwd: '..', env: baseEnv })
  const raw = execFileSync('go', ['run', './extensions/samples/cmd/mkbundle'], { cwd: '..', env: baseEnv, encoding: 'utf8' })
  bundles = JSON.parse(raw)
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

async function bootSite(mode: 'demo' | 'production') {
  const dir = mkdtempSync(join(root, 'db-'))
  const fixture = spawn(pgfixture, [dir], { cwd: '..' })
  let output = ''
  fixture.stdout.on('data', data => { output += data })
  const fixtureDone = once(fixture, 'close')
  await expect.poll(() => output.includes('\n') || fixture.exitCode !== null, { timeout: 30_000 }).toBe(true)
  const db: Record<string, string> = JSON.parse(output.split('\n')[0])

  const cwd = mkdtempSync(join(root, 'site-'))
  let logs = ''
  const child = spawn(binary, fixtureServe(), { cwd, env: { ...baseEnv, ...db } })
  child.stdout.on('data', data => { logs += data })
  child.stderr.on('data', data => { logs += data })
  await expect.poll(() => logs.includes('HTTP listening on') || child.exitCode !== null, { timeout: 20_000 }).toBe(true)
  expect(logs.includes('HTTP listening on'), `server did not listen (exit=${child.exitCode})`).toBe(true)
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
      await field('站点名称').fill(mode === 'demo' ? '插件演练站' : '正式插件站')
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

test('production · blocks test trust keys and unsigned plugins across light and dark themes', async ({ page }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(90_000)
  const app = await bootSite('production')
  try {
    await page.emulateMedia({ colorScheme: 'light' })
    const { password } = await app.install(page)
    await page.getByRole('link', { name: '插件宿主' }).click()
    await expect(page.getByRole('heading', { name: '插件宿主管理' })).toBeVisible()
    await page.getByRole('radio', { name: '信任根与端点' }).check()
    await expect(page.getByText('正式站禁用测试密钥和未签名的插件包')).toBeVisible()
    await checkLayout(page)

    await page.getByRole('button', { name: '登记信任根' }).click()
    await expect(page.getByRole('dialog').getByRole('checkbox', { name: '仅用于演示测试' })).toHaveCount(0)
    await page.getByRole('dialog').getByLabel('当前账号密码', { exact: true }).fill(password)
    await page.getByRole('button', { name: '验证身份' }).click()
    await expect(page.getByRole('dialog').getByText('已验证身份')).toBeVisible()
    await page.getByRole('button', { name: '关闭弹层' }).click()

    // Direct API test-key registration must be rejected with 403 test_key_forbidden.
    const res = await page.evaluate(async b => {
      const s = await (await fetch('/api/v1/auth/session')).json()
      const r = await fetch('/api/v1/admin/plugins/keys', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf },
        body: JSON.stringify({ keyId: b.keyId, publisher: b.publisher, publicKey: b.publicKey, isTestKey: true }),
      })
      return { status: r.status, body: await r.json() }
    }, bundles)
    expect(res.status).toBe(403)
    expect(res.body.error).toBe('test_key_forbidden')

    await page.getByLabel('深色', { exact: true }).check()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
    await checkLayout(page)
  } finally {
    await app.stop()
  }
})

test('demo · offline import, bad signature rejection, dynamic settings, upgrade rollback, upgrade v2 and uninstall', async ({ page }, testInfo) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(120_000)
  const diag = createDiagnostics(testInfo)
  diag.track(page, 'admin')
  let failed = false
  let app: Awaited<ReturnType<typeof bootSite>> | undefined
  try {
    diag.phase('boot-site')
    app = await bootSite('demo')
    await page.emulateMedia({ colorScheme: 'light' })
    diag.phase('install-site')
    const { password } = await app.install(page)
    const btn = (name: string) => page.getByRole('button', { name, exact: true })

    diag.phase('trust-and-endpoint')
    await page.getByRole('link', { name: '插件宿主' }).click()
    await page.getByRole('radio', { name: '信任根与端点' }).check()

    // 1. Register TEST-ONLY signing key + authorized endpoint.
    await btn('登记信任根').click()
    const dlg = page.getByRole('dialog')
    await dlg.getByLabel('密钥编号', { exact: true }).fill(bundles.keyId)
    await dlg.getByLabel('发布者', { exact: true }).fill(bundles.publisher)
    await dlg.getByLabel('Ed25519 公钥（32 字节 Base64）', { exact: true }).fill(bundles.publicKey)
    await dlg.locator('input[type="checkbox"]').check()
    await dlg.getByLabel('当前账号密码', { exact: true }).fill(password)
    await btn('验证身份').click()
    await expect(dlg.getByText('已验证身份')).toBeVisible()
    await btn('保存').click()
    await expect(dlg).toHaveCount(0)
    await expect(page.getByText(bundles.keyId)).toBeVisible()

    await btn('新增端点').click()
    await dlg.getByLabel('端点标识 ID', { exact: true }).fill('ep-1')
    await dlg.getByLabel('显示名称', { exact: true }).fill('受控演示端点')
    await dlg.getByLabel('HTTPS 地址', { exact: true }).fill('https://api.example.invalid')
    await btn('保存').click()
    await expect(dlg).toHaveCount(0)
    await expect(page.getByText('受控演示端点')).toBeVisible()
    await checkLayout(page)

    diag.phase('offline-import-v1')
    // 2. Reject bad signature offline import.
    await btn('离线导入').click()
    await dlg.getByLabel('或粘贴插件包 Base64', { exact: true }).fill(bundles.badSig.packageBase64)
    await dlg.locator('textarea').fill(JSON.stringify(bundles.badSig.envelope))
    await btn('核验并导入').click()
    await expect(dlg.getByRole('alert')).toContainText('签名无效')

    // 3. Import valid signed v1 package.
    await dlg.getByLabel('或粘贴插件包 Base64', { exact: true }).fill(bundles.v1.packageBase64)
    await dlg.locator('textarea').fill(JSON.stringify(bundles.v1.envelope))
    await btn('核验并导入').click()
    await expect(dlg).toHaveCount(0)
    await expect(page.getByText('已离线核验并导入 org.dspanel.sample@1.0.0')).toBeVisible()

    await page.getByRole('radio', { name: /已安装/ }).check()
    await expect(page.getByText('通用示例扩展')).toBeVisible()
    await checkLayout(page)

    diag.phase('grants-settings-and-enable')
    // 4. Grant capabilities, configure dynamic schema settings (with x-secret!), test and enable.
    await btn('管理插件').click()
    await btn('能力授权').click()
    for (const cb of await dlg.locator('input[type="checkbox"]').all()) {
      await cb.check()
    }
    await btn('保存授权').click()
    await expect(page.getByText('已更新版本 1.0.0 的能力授权')).toBeVisible()

    await btn('插件设置').click()
    await dlg.locator('select').first().selectOption('ep-1')
    const secretVal = 'secret-e2e-never-disclose-42'
    await dlg.locator('input[type="password"]').first().fill(secretVal)
    await btn('保存设置').click()
    await expect(page.getByText('设置已保存至修订 #1')).toBeVisible()
    await expect(dlg).toContainText('凭据已加密保存')
    expect(await page.content()).not.toContain(secretVal)

    await btn('只读测试').click()
    await expect(dlg.getByRole('status')).toContainText('只读健康检查通过')
    await btn('返回').click()

    await btn('启用插件').click()
    await expect(page.getByText('插件已通过检查并启用')).toBeVisible()
    await btn('关闭弹层').click()
    await expect(dlg).toHaveCount(0)

    diag.phase('upgrade-rollback-v2.1.0')
    // 5. Import failing v2.1.0 -> attempt upgrade -> rolls back cleanly keeping v1.0.0!
    await btn('离线导入').click()
    await dlg.getByLabel('或粘贴插件包 Base64', { exact: true }).fill(bundles.v2Fail.packageBase64)
    await dlg.locator('textarea').fill(JSON.stringify(bundles.v2Fail.envelope))
    await btn('核验并导入').click()
    await expect(dlg).toHaveCount(0)
    await expect(page.getByText('已离线核验并导入 org.dspanel.sample@2.1.0')).toBeVisible()

    await btn('管理插件').click()
    await btn('升级版本').click()
    await dlg.locator('select').selectOption('2.1.0')
    await btn('验证并切换版本').click()
    await expect(dlg.getByRole('alert')).toContainText('已回退并保留原版本')
    await btn('返回').click()
    await expect(dlg).toContainText('1.0.0（当前启用）')
    await btn('关闭弹层').click()
    await expect(dlg).toHaveCount(0)

    diag.phase('upgrade-v2.0.0')
    // 6. Import valid v2.0.0 -> approve newly requested ui.slot capability -> upgrade succeeds!
    await btn('离线导入').click()
    await dlg.getByLabel('或粘贴插件包 Base64', { exact: true }).fill(bundles.v2.packageBase64)
    await dlg.locator('textarea').fill(JSON.stringify(bundles.v2.envelope))
    await btn('核验并导入').click()
    await expect(dlg).toHaveCount(0)
    await expect(page.getByText('已离线核验并导入 org.dspanel.sample@2.0.0')).toBeVisible()

    await btn('管理插件').click()
    await btn('升级版本').click()
    await dlg.locator('select').selectOption('2.0.0')
    await btn('验证并切换版本').click()
    await expect(dlg.getByRole('alert')).toContainText('新版本申请了额外权限')
    await dlg.locator('input[type="checkbox"]').first().check()
    await btn('验证并切换版本').click()
    await expect(page.getByText('已切换至版本 2.0.0')).toBeVisible()

    diag.phase('disable-uninstall-and-events')
    // 7. Graceful drain/disable and uninstall cleanly.
    await btn('排空并停用').click()
    await expect(page.getByText('插件已停用，授权已撤销')).toBeVisible()
    await btn('卸载').click()
    await btn('确认卸载').click()
    await expect(dlg).toHaveCount(0)
    await expect(page.getByText('插件已卸载，配置历史与审计已保留')).toBeVisible()

    // 8. Verify dark theme and responsive layout on events tab too.
    await page.getByLabel('深色', { exact: true }).check()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
    await page.getByRole('radio', { name: /事件队列/ }).check()
    await checkLayout(page)
  } catch (err) {
    failed = true
    throw err
  } finally {
    await diag.flushOnFailure(failed)
    await app?.stop()
  }
})

test('stage 12 · offline market review, theme preview, preferences, approval, slots, revocation and builtin fallback', async ({ page }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(120_000)
  const app = await bootSite('demo')
  const btn = (name: string) => page.getByRole('button', { name, exact: true })
  const view = (name: string | RegExp) => page.getByRole('radio', { name, exact: true }).check()
  const dlg = page.getByRole('dialog')
  const token = (key: string) => page.evaluate(name => getComputedStyle(document.documentElement).getPropertyValue('--' + name).trim(), key)
  async function publish(catalog: unknown) {
    await page.getByLabel('选择目录 JSON').setInputFiles({ name: 'catalog.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(catalog)) })
    await btn('核验并刷新目录').click()
    await expect(page.getByText(/目录签名已核验/)).toBeVisible()
  }
  async function install(b: { packageBase64: string }) {
    await btn('市场详情').first().click()
    await expect(dlg).toContainText('数据去向')
    await dlg.getByLabel('选择市场 ZIP').setInputFiles({ name: 'theme.zip', mimeType: 'application/zip', buffer: Buffer.from(b.packageBase64, 'base64') })
    await btn('核验本地包').click()
    await expect(dlg).toContainText('尚未安装')
    expect(await token('radius-card')).toBe(b === bundles.themeV1 ? '26px' : '20px')
    await btn('确认安装此版本').click()
    await expect(page.getByText(/已安装，尚未启用/)).toBeVisible()
  }
  try {
    await page.emulateMedia({ colorScheme: 'light' })
    const { password } = await app.install(page)
    await page.getByRole('link', { name: '插件宿主' }).click()
    await view('信任根与端点')
    await btn('登记信任根').click()
    await dlg.getByLabel('密钥编号').fill('tide')
    await dlg.getByLabel('发布者').fill(bundles.publisher)
    await dlg.getByLabel('Ed25519 公钥（32 字节 Base64）').fill(bundles.themeKey)
    await dlg.getByRole('checkbox').check()
    await dlg.getByLabel('当前账号密码', { exact: true }).fill(password)
    await btn('验证身份').click()
    await expect(dlg.getByText('已验证身份')).toBeVisible()
    await btn('保存').click()
    await expect(dlg).toHaveCount(0)
    await expect(page.getByText('tide', { exact: true })).toBeVisible()
    await view('市场')
    await page.getByLabel('目录来源').selectOption('offline')
    await page.getByLabel('目录签名密钥').selectOption('tide')
    await btn('保存市场设置').click()
    await publish(bundles.catalog)
    await page.getByLabel('插件类型').selectOption('theme')
    await page.getByLabel('版本兼容性').selectOption('false')
    await expect(btn('市场详情')).toHaveCount(0)
    await page.getByLabel('版本兼容性').selectOption('true')
    await expect(btn('市场详情')).toHaveCount(2)
    await checkLayout(page)
    await install(bundles.themeV1)
    await view(/已安装/)
    await btn('管理插件').click()
    await btn('安全预览').click()
    await expect(dlg.locator('.preview')).toHaveCSS('border-radius', '20px')
    await dlg.getByRole('radio', { name: '深色' }).check()
    await expect(dlg.locator('.preview')).toHaveCSS('background-color', 'rgb(14, 17, 22)')
    expect(await token('radius-card')).toBe('26px')
    await btn('退出预览').click()
    await btn('启用插件').click()
    await expect.poll(() => token('radius-card')).toBe('20px')
    await btn('关闭弹层').click()
    await expect(dlg).toHaveCount(0)
    const saved = page.waitForResponse(r => r.url().endsWith('/auth/theme') && r.status() === 204)
    await view('深色')
    await saved
    await page.reload()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
    await expect.poll(() => token('chart-bar')).toBe('#6fa6ebff')
    await view('待处理更新')
    await expect(page.getByText(/新增权限.*声明式界面插槽/)).toBeVisible()
    await install(bundles.themeV2)
    await btn('审核升级').click()
    await btn('验证并切换版本').click()
    await expect(dlg.getByRole('alert')).toContainText('额外权限')
    await dlg.getByRole('checkbox').check()
    await btn('验证并切换版本').click()
    await expect(page.getByText(/已切换/)).toBeVisible()
    await btn('关闭弹层').click()
    await expect(dlg).toHaveCount(0)
    await view('市场')
    await publish(bundles.revokedCatalog)
    await view(/已安装/)
    await expect(page.getByRole('alert')).toContainText('已撤销')
    await expect(page.getByText('主题版本')).toBeVisible()
    await page.goto(app.origin + '/home')
    await expect(page.getByText('服务指南')).toBeVisible()
    await btn('返回顶部').click()
    await page.goto(app.origin + '/admin/plugins')
    await btn('管理插件').click()
    await btn('排空并停用').click()
    await expect.poll(() => token('radius-card')).toBe('26px')
    expect(await token('brand-primary')).toBe('#4c8ce0')
    expect(await token('background')).toBe('#0e1116')
    await btn('卸载').click()
    await btn('确认卸载').click()
    await expect(page.getByText('主题版本')).toHaveCount(0)
    await page.goto(app.origin + '/home')
    await expect(page.getByRole('heading', { name: '站点概览' })).toBeVisible()
    await expect(page.getByText('服务指南')).toHaveCount(0)
    await view('浅色')
    expect(await token('brand-primary')).toBe('#336ab5')
    expect(await token('background')).toBe('#f4f6f8')
  } finally { await app.stop() }
})
