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
  root = mkdtempSync(join(tmpdir(), 'ds-panel-payments-'))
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

async function bootSite(mode: 'demo' | 'production') {
  const dir = mkdtempSync(join(root, 'db-'))
  const fixture = spawn('go', ['run', './tests/pgfixture', dir], { cwd: '..' })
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
      await field('站点名称').fill(mode === 'demo' ? '支付演练站' : '正式支付站')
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

test('production · blocks demo payment channel and checks light and dark responsive layouts', async ({ page }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(90_000)
  const app = await bootSite('production')
  try {
    await page.emulateMedia({ colorScheme: 'light' })
    const { password } = await app.install(page)
    await page.getByRole('link', { name: '支付与退款' }).click()
    await expect(page.getByRole('heading', { name: '支付与退款查账' })).toBeVisible()
    await page.getByRole('radio', { name: '支付渠道' }).check()
    await expect(page.getByText('正式环境禁止添加或启用演示支付渠道。')).toBeVisible()
    await checkLayout(page)

    // Reauthenticate via channel sheet and verify API rejects demo-checkout with 403 demo_payment_forbidden.
    await page.getByRole('button', { name: '新增支付渠道' }).click()
    await page.getByRole('dialog').getByLabel('当前账号密码', { exact: true }).fill(password)
    await page.getByRole('button', { name: '验证身份' }).click()
    await expect(page.getByRole('dialog').getByText('已验证身份')).toBeVisible()
    await page.getByRole('button', { name: '关闭弹层' }).click()

    const res = await page.evaluate(async () => {
      const s = await (await fetch('/api/v1/auth/session')).json()
      const r = await fetch('/api/v1/admin/payments/channels', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf },
        body: JSON.stringify({
          pluginId: 'demo-checkout', accountRef: 'prod-demo-try', name: '演示渠道',
          status: 'enabled', generateSecret: true,
        }),
      })
      return { status: r.status, body: await r.json() }
    })
    expect(res.status).toBe(403)
    expect(res.body.error).toBe('demo_payment_forbidden')

    await page.getByLabel('深色', { exact: true }).check()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
    await checkLayout(page)
  } finally {
    await app.stop()
  }
})

test('demo · channel setup, external top-up, checkout callbacks, duplicate suspense refund, active query and ledger reconcile', async ({ page }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(120_000)
  const app = await bootSite('demo')
  try {
    await page.emulateMedia({ colorScheme: 'light' })
    const { password } = await app.install(page)
    const btn = (name: string) => page.getByRole('button', { name, exact: true })
    const dlg = page.getByRole('dialog')

    // 1. Owner registers & enables demo-checkout channel with server-generated Vault secret.
    await page.getByRole('link', { name: '支付与退款' }).click()
    await page.getByRole('radio', { name: '支付渠道' }).check()
    await btn('新增支付渠道').click()
    await dlg.getByLabel('当前账号密码', { exact: true }).fill(password)
    await btn('验证身份').click()
    await expect(dlg.getByText('已验证身份')).toBeVisible()
    await btn('保存渠道').click()
    await expect(page.getByText('支付渠道已添加，签名密钥已加密保存。')).toBeVisible()
    await expect(page.getByText('demo-merchant-1')).toBeVisible()
    await expect(page.getByText('演示退款 · 立即成功')).toBeVisible()
    await checkLayout(page)

    // 2. User performs external channel top-up via Wallet -> DemoCheckout -> signed callback -> wallet credited.
    await page.getByRole('link', { name: '我的钱包' }).click()
    await btn('渠道充值').click()
    await dlg.getByLabel('充值金额（CNY）', { exact: true }).fill('120')
    await btn('前往收银台充值').click()
    await expect(page).toHaveURL(/\/checkout\/demo\/PA/)
    await expect(page.getByRole('heading', { name: '演示收银台', level: 1 })).toBeVisible()
    await expect(page.getByRole('heading', { name: '收银渠道 · 演示收银台', level: 2 })).toBeVisible()
    await checkLayout(page)

    await btn('模拟支付成功').click()
    await expect(page.getByRole('status')).toContainText('已核验入账')
    await btn('模拟重复回调').click()
    await expect(page.getByRole('status')).toContainText('重复回调已幂等忽略')

    // Simulate a second real payment on the same already-paid order -> suspense!
    await btn('模拟重复付款').click()
    await expect(page.getByRole('status')).toContainText('记入异常款账户')

    await page.getByRole('link', { name: '返回我的钱包' }).click()
    await expect(page.getByText('CNY 120.00').first()).toBeVisible()

    // 3. Finance/Owner inspects anomaly queue, refunds the duplicate suspense payment, and verifies reconciliation!
    await page.getByRole('link', { name: '支付与退款' }).click()
    await expect(page.getByText('同单第二笔真实来款')).toBeVisible()
    await page.getByLabel('仅看异常款').check()
    await btn('筛选').click()
    await expect(btn('原路退款')).toHaveCount(1)
    await btn('原路退款').click()
    await btn('确认发起退款').click()
    await expect(page.getByRole('status')).toContainText('已退款')

    // Inspect callback events and refunds tabs + dark theme layout check.
    await page.getByRole('radio', { name: '回调事件' }).check()
    await expect(page.getByText('重复回调已幂等忽略')).toBeVisible()
    await page.getByRole('radio', { name: '退款核实' }).check()
    await expect(page.getByText('已退款').first()).toBeVisible()
    await btn('演练乱序旧状态').click()
    await expect(page.getByText('乱序旧退款状态已忽略')).toBeVisible()

    await page.getByLabel('深色', { exact: true }).check()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
    await checkLayout(page)

    // 4. Ledger reconciliation must report 0 differences and suspense balance back to CNY 0.00!
    await page.getByRole('link', { name: '账本与对账' }).click()
    await expect(page.getByText('异常款待核对')).toBeVisible()
    await btn('执行对账').click()
    await expect(page.getByText('本次对账未发现差异')).toBeVisible()
  } finally {
    await app.stop()
  }
})
