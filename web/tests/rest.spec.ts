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
  root = mkdtempSync(join(tmpdir(), 'ds-panel-rest-'))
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
      await field('站点名称').fill(mode === 'demo' ? 'REST 演练站' : '正式 REST 站')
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

async function bootRESTFixture() {
  const proc = spawn('go', ['run', './tests/restfixture'], { cwd: '..', env: baseEnv })
  let out = ''
  proc.stdout.on('data', d => { out += d })
  const done = once(proc, 'close')
  await expect.poll(() => out.includes('\n') || proc.exitCode !== null, { timeout: 30_000 }).toBe(true)
  const info: { url: string; controlUrl: string; token: string } = JSON.parse(out.split('\n')[0])
  return {
    ...info,
    async setMode(body: Record<string, unknown>) {
      const r = await fetch(info.controlUrl, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      })
      expect(r.ok).toBe(true)
    },
    async stop() {
      proc.stdin.end()
      await done
    },
  }
}

test('production · blocks local endpoints and SSRF targets across light and dark themes', async ({ page }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(90_000)
  const app = await bootSite('production')
  try {
    await page.emulateMedia({ colorScheme: 'light' })
    const { password } = await app.install(page)
    await page.getByRole('link', { name: '上游账号' }).click()
    await expect(page.getByText('正式环境')).toBeVisible()
    await expect(page.getByRole('alert')).toContainText('公网 HTTPS 端点')
    await checkLayout(page)

    await page.getByRole('button', { name: '新增端点' }).click()
    const dlg = page.getByRole('dialog')
    await expect(dlg.getByText('允许本地回环测试')).toHaveCount(0)
    await dlg.getByLabel('当前账号密码', { exact: true }).fill(password)
    await page.getByRole('button', { name: '验证身份' }).click()
    await expect(dlg.getByText('已验证身份')).toBeVisible()
    await page.getByRole('button', { name: '关闭弹层' }).click()

    const results = await page.evaluate(async () => {
      const s = await (await fetch('/api/v1/auth/session')).json()
      const post = (body: unknown) => fetch('/api/v1/admin/upstreams/endpoints', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf },
        body: JSON.stringify(body),
      }).then(async r => ({ status: r.status, body: await r.json() }))
      return {
        local: await post({ id: 'loc-1', name: 'Loc', baseUrl: 'http://127.0.0.1:9999', status: 'enabled', allowLocal: true }),
        meta: await post({ id: 'meta-1', name: 'Meta', baseUrl: 'https://169.254.169.254', status: 'enabled', allowLocal: false }),
      }
    })
    expect(results.local.status).toBe(403)
    expect(results.local.body.error).toBe('local_endpoint_forbidden')
    expect(results.meta.status).toBe(422)
    expect(results.meta.body.error).toBe('endpoint_ssrf_blocked')

    await page.getByLabel('深色', { exact: true }).check()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
    await checkLayout(page)
  } finally {
    await app.stop()
  }
})

test('demo · generic-rest config with masked secret, real local REST delivery and audited manual closeout', async ({ page }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(120_000)
  const restSrv = await bootRESTFixture()
  const app = await bootSite('demo', { DS_DEMO_TOPUP: 'true' })
  try {
    await page.emulateMedia({ colorScheme: 'light' })
    const { password } = await app.install(page)
    const btn = (name: string) => page.getByRole('button', { name, exact: true })
    const dlg = page.getByRole('dialog')

    // 1. Owner registers controlled local REST endpoint & generic-rest upstream account with encrypted credential.
    await page.getByRole('link', { name: '上游账号' }).click()
    await btn('新增端点').click()
    await dlg.getByLabel('端点标识', { exact: true }).fill('rest-local')
    await dlg.getByLabel('端点名称', { exact: true }).fill('本地 REST 契约服务')
    await dlg.getByLabel('基础地址', { exact: true }).fill(restSrv.url)
    await dlg.locator('input[type="checkbox"]').check()
    await dlg.getByLabel('当前账号密码', { exact: true }).fill(password)
    await btn('验证身份').click()
    await expect(dlg.getByText('已验证身份')).toBeVisible()
    await btn('保存配置').click()
    await expect(page.getByText('授权出站端点已保存')).toBeVisible()

    await btn('新增账号').click()
    await dlg.getByLabel('账号名称', { exact: true }).fill('通用 REST 上游')
    await dlg.getByLabel('适配器类型').selectOption('generic-rest')
    await dlg.getByLabel('已授权出站端点').selectOption('rest-local')
    await dlg.getByLabel('认证凭据', { exact: true }).fill(restSrv.token)
    await btn('保存配置').click()
    await expect(page.getByText('上游账号已保存')).toBeVisible()
    await expect(page.getByText('通用 REST 适配器', { exact: true })).toBeVisible()
    await expect(page.getByText(/已加密保存/)).toBeVisible()
    expect(await page.content()).not.toContain(restSrv.token)
    await checkLayout(page)

    await btn('拉取商品').click()
    await expect(dlg.getByRole('checkbox', { name: '通用计算示例' })).toBeVisible()
    await expect(dlg.getByText('月付成本 12.00 元')).toBeVisible()
    expect(await page.content()).not.toContain(restSrv.token)
    await btn('关闭弹层').click()

    // 2. Publish product mapped to generic-rest, top up wallet, purchase and verify live REST provisioning!
    const setupRes = await page.evaluate(async () => {
      const s = await (await fetch('/api/v1/auth/session')).json()
      const post = async (p: string, b: unknown, key?: string) => {
        const r = await fetch('/api/v1/' + p, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf, ...(key ? { 'Idempotency-Key': key } : {}) },
          body: JSON.stringify(b),
        })
        return { status: r.status, body: await r.json() }
      }
      const ups = await (await fetch('/api/v1/admin/upstreams')).json()
      const accId = ups.upstreams[0].id
      const prod = await post('admin/products', { name: 'REST 通用实例', sku: 'E2E-REST', optionsSchema: {} })
      const map = await post('admin/mappings', { productId: prod.body.id, accountId: accId, remoteSku: 'REST-STD', optionMap: {} })
      const price = await post('admin/prices', { productId: prod.body.id, cycle: 'month', amountMinor: '3000', renewMinor: '3000', currency: 'CNY' })
      const pub = await post('admin/products/status', { id: prod.body.id, version: 1, status: 'published' })
      const top = await post('me/wallet/topup', { amountMinor: '10000' }, 'e2e-rest-topup')
      const q = await post('quotes', { productId: prod.body.id, cycle: 'month', options: {} })
      const ord = await post('orders', { quoteId: q.body.quote.id }, 'e2e-rest-ord1')
      const pay = await post('orders/balance', { id: ord.body.order.id, version: 1 }, 'e2e-rest-pay1')
      return { prod, map, price, pub, top, q, ord, pay }
    })
    expect(setupRes.pay.status, JSON.stringify(setupRes)).toBe(200)

    await page.getByRole('link', { name: '我的服务器' }).click()
    await expect.poll(async () => {
      await btn('刷新列表').click()
      return await page.getByText(/rest-vm-/).count()
    }, { timeout: 20_000 }).toBeGreaterThan(0)
    await expect(page.locator('.badge', { hasText: '运行中' }).first()).toBeVisible()

    // 3. Fault test: switch REST service to missing_remote_id + no lookup -> escalates to manual -> audited closeout!
    await restSrv.setMode({ mode: 'missing_remote_id', supportsLookup: false, supportsResume: true })
    await page.evaluate(async () => {
      const s = await (await fetch('/api/v1/auth/session')).json()
      const post = (p: string, b: unknown, key?: string) => fetch('/api/v1/' + p, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf, ...(key ? { 'Idempotency-Key': key } : {}) },
        body: JSON.stringify(b),
      }).then(r => r.json())
      const ups = await (await fetch('/api/v1/admin/upstreams')).json()
      const u = ups.upstreams[0]
      await post('admin/upstreams', {
        id: u.id, version: u.version, name: u.name, pluginId: 'generic-rest', status: 'enabled', syncMinutes: 15,
        endpointId: 'rest-local', rest: { ...u.rest.config, supportsLookup: false },
      })
      const cat = await (await fetch('/api/v1/products')).json()
      const q = await post('quotes', { productId: cat.catalog.products[0].id, cycle: 'month', options: {} })
      const ord = await post('orders', { quoteId: q.quote.id }, 'e2e-rest-ord2')
      await post('orders/balance', { id: ord.order.id, version: 1 }, 'e2e-rest-pay2')
    })

    await page.getByRole('link', { name: '实例与处置' }).click()
    await expect.poll(async () => {
      await btn('刷新').click()
      return await page.getByRole('radio', { name: '人工处置 (1)' }).count()
    }, { timeout: 20_000 }).toBeGreaterThan(0)

    await page.getByRole('radio', { name: '人工处置 (1)' }).check()
    await expect(page.locator('[data-error-code=invalid_evidence]')).toHaveText('核验证据无效')
    await btn('人工处置').click()
    await dlg.getByLabel('处置动作').selectOption('close_unexecuted')
    await dlg.getByLabel('处置原因', { exact: true }).fill('上游返回缺少远端ID且不支持对查')
    await dlg.getByLabel('核实证据', { exact: true }).fill('已在本地契约服务确认无新实例')
    await btn('提交处置').click()
    await expect(page.getByRole('status')).toContainText('已核实未执行并结案')

    await page.getByLabel('深色', { exact: true }).check()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
    await checkLayout(page)
  } finally {
    await app.stop()
    await restSrv.stop()
  }
})
