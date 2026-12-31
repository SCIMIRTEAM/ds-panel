import { bindDomain, finishInstallToLogin, fixtureBuild, fixtureServe, secureLogin } from './install-domain'
import { expect, test, type Page } from '@playwright/test'
import { execFileSync, spawn } from 'node:child_process'
import { createHmac, randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { chmodSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createDiagnostics } from './diagnostics'

// Keep transient installation credentials out of browser trace archives.
test.use({ ignoreHTTPSErrors: true, trace: 'off', reducedMotion: 'reduce' })

let root: string
let binary: string
let pgfixture: string
const env = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith('DS_')))

test.beforeAll(() => {
  test.setTimeout(120_000)
  root = mkdtempSync(join(tmpdir(), 'ds-panel-browser-'))
  const ext = process.platform === 'win32' ? '.exe' : ''
  binary = join(root, 'ds-panel' + ext)
  pgfixture = join(root, 'pgfixture' + ext)
  execFileSync('go', [...fixtureBuild, binary, './cmd/ds-panel'], { cwd: '..', env })
  execFileSync('go', ['build', '-o', pgfixture, './tests/pgfixture'], { cwd: '..', env })
})

test.afterAll(() => rmSync(root, { recursive: true, force: true }))

async function site(page: Page, config: Record<string, string> = {}) {
  const cwd = mkdtempSync(join(root, 'site-'))
  let logs = ''
  function start(address: string) {
    const child = spawn(binary, fixtureServe(address), { cwd, env: { ...env, ...config } })
    child.stdout.on('data', data => { logs += data })
    child.stderr.on('data', data => { logs += data })
    return child
  }
  let child = start('127.0.0.1:0')
  try {
    await expect.poll(() => logs.includes('HTTP listening on') || child.exitCode !== null, { timeout: 20_000 }).toBe(true)
    expect(logs.includes('HTTP listening on'), `server did not listen (exit=${child.exitCode})`).toBe(true)
    const origin = 'http://' + logs.match(/127\.0\.0\.1:\d+/)![0]
    const requests: string[] = []
    page.on('request', req => { requests.push(req.url()) })
    return {
      cwd, origin,
      issue(command: 'init' | 'reissue-code') {
        return execFileSync(binary, [command], { cwd, env, encoding: 'utf8' }).trim()
      },
      async leaked(value: string) {
        const stored = await page.evaluate(() => JSON.stringify([sessionStorage, localStorage]))
        return [logs, stored, ...requests].some(text => text.includes(value))
      },
      async restart(offline: () => Promise<void>) {
        const exit = once(child, 'exit')
        child.kill('SIGKILL')
        await exit
        await offline()
        const at = logs.length
        child = start(new URL(origin).host)
        await expect.poll(() => logs.slice(at).includes('HTTP listening on') || child.exitCode !== null, { timeout: 20_000 }).toBe(true)
        expect(logs.slice(at).includes('HTTP listening on'), `server did not listen after restart (exit=${child.exitCode})`).toBe(true)
      },
      async stop() {
        if (child.exitCode !== null || child.signalCode !== null) return
        const exit = once(child, 'exit')
        child.kill()
        await exit
      },
    }
  } catch (error) {
    child.kill()
    throw error
  }
}

async function checkColors(page: Page) {
  // Use computed paints on the actual embedded UI, including stroke, fill and badges.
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

test('ordinary startup stays closed, expired and consumed codes require local reissue', async ({ page }) => {
  const app = await site(page)
  try {
    await page.goto(app.origin + '/install')
    await expect(page.getByText('安装入口未开启')).toBeVisible()
    await expect(page.locator('form')).toHaveCount(0)
    expect(existsSync(join(app.cwd, 'data'))).toBe(false)
    app.issue('init')
    const filename = join(app.cwd, 'data', 'state', 'bootstrap.json')
    const record = JSON.parse(readFileSync(filename, 'utf8'))
    record.issuedAt = new Date(Date.now() - 16 * 60000)
    record.expiresAt = new Date(+record.issuedAt + 15 * 60000)
    writeFileSync(filename, JSON.stringify(record))
    await page.getByRole('button', { name: '刷新状态' }).click()
    await expect(page.getByText('安装码已过期')).toBeVisible()
    const code = app.issue('reissue-code')
    await app.restart(async () => {})
    await page.reload()
    await page.getByLabel('一次性安装码', { exact: true }).fill(code)
    await page.getByRole('button', { name: '验证并检测环境' }).click()
    await expect(page.getByText('检测结果')).toBeVisible()
    await app.restart(async () => {})
    await page.reload()
    await expect(page.getByText('安装码已使用')).toBeVisible()
    await expect(page.locator('form')).toHaveCount(0)
  } finally {
    await app.stop()
  }
})

for (const colorScheme of ['light', 'dark'] as const) {
  test(colorScheme + ' embedded claim, protected checks, repair and session revocation', async ({ page }) => {
    const app = await site(page)
    try {
      await page.setViewportSize({ width: colorScheme === 'light' ? 1440 : 360, height: 840 })
      await page.emulateMedia({ colorScheme })
      const code = app.issue('init')
      await page.goto(app.origin)
      await expect(page).toHaveURL(app.origin + '/install')
      await expect(page.locator('html')).toHaveAttribute('data-theme', colorScheme)
      const submit = page.getByRole('button', { name: '验证并检测环境' })
      const field = page.getByLabel('一次性安装码', { exact: true })
      await expect(submit).toBeDisabled()
      await expect(field).toHaveAttribute('type', 'password')
      await checkColors(page)
      await field.fill(randomBytes(32).toString('base64url'))
      await field.press('Enter')
      await expect(page.getByRole('alert')).toContainText('安装码无效')
      await expect(field).toHaveValue('')
      await expect(page.locator('[data-check]')).toHaveCount(0)
      await field.fill(code)
      const request = page.waitForRequest('**/api/v1/install/claim')
      await submit.click()
      const claim = await request
      expect(claim.method()).toBe('POST')
      expect(claim.headers()['content-type']).toContain('application/x-www-form-urlencoded')
      expect(new URLSearchParams(claim.postData()!).get('code') === code).toBe(true)
      await expect(page.locator('[data-check]')).toHaveCount(9)
      await expect(page.locator('[data-check=database]')).toContainText('阻断')
      await expect(page.locator('[data-check=database]')).toContainText('DS_DB_ADDR')
      await expect(page.locator('[data-check=rootKey]')).toContainText('通过')
      expect(await app.leaked(code)).toBe(false)
      await checkColors(page)
      const unauthorized = await page.evaluate(async () =>
        (await fetch('/api/v1/install/checks', { method: 'POST' })).status)
      expect(unauthorized).toBe(403)
      await page.reload()
      await expect(page.locator('[data-check]')).toHaveCount(9)
      if (process.platform === 'linux') {
        const dir = join(app.cwd, 'data')
        chmodSync(dir, 0o500)
        try {
          await page.getByRole('button', { name: '重新检测' }).click()
          await expect(page.locator('[data-check=data]')).toContainText('挂载是否可写')
          await expect(page.locator('[data-check=replace]')).toContainText('阻断')
        } finally {
          chmodSync(dir, 0o700)
        }
        await page.getByRole('button', { name: '重新检测' }).click()
        await expect(page.locator('[data-check=replace]')).toContainText('通过')
      }
      await page.evaluate(() => { document.documentElement.style.fontSize = '200%' })
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
      await page.getByRole('radio', { name: colorScheme === 'light' ? '深色' : '浅色' }).check()
      await expect(page.locator('html')).toHaveAttribute('data-theme', colorScheme === 'light' ? 'dark' : 'light')
      app.issue('reissue-code')
      await page.getByRole('button', { name: '重新检测' }).click()
      await expect(page.getByText('安装码已使用')).toBeVisible()
      await expect(page.locator('[data-check]')).toHaveCount(0)
    } finally {
      await app.stop()
    }
  })
}

for (const source of ['bundled', 'external', 'security', 'commerce', 'ledger', 'remote']) {
  test(source === 'remote' ? 'remote HTTP wizard closes access after PostgreSQL install'
    : source === 'security' ? 'security · registration, challenge, administration and revocation'
    : source + ' · PostgreSQL install, concurrent confirmation, sign in and logout', async ({ page, browser }, testInfo) => {
    test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
    test.setTimeout(90_000)
    const diag = createDiagnostics(testInfo)
    diag.track(page, 'admin')
    let failed = false
    const dir = mkdtempSync(join(root, 'db-'))
    const fixture = spawn(pgfixture, [dir], { cwd: '..' })
    let output = ''
    fixture.stdout.on('data', data => { output += data })
    const done = once(fixture, 'close')
    try {
      diag.phase('pgfixture')
      await expect.poll(() => output.includes('\n') || fixture.exitCode !== null, { timeout: 30000 }).toBe(true)
      const db: Record<string, string> = JSON.parse(output.split('\n')[0])
      const external = source === 'external'
      if (source === 'ledger' || source === 'commerce') db.DS_DEMO_TOPUP = 'true'
      diag.phase('boot-site')
      const app = await site(page, external ? {
        DS_EXTERNAL_DB_ADDR: db.DS_DB_ADDR, DS_EXTERNAL_DB_NAME: db.DS_DB_NAME,
      } : db)
      const password = source === 'security' ? 'Aaaaaa!' : randomBytes(24).toString('base64url') + '1zA!'
      const email = 'Admin@example.invalid'
      const field = (label: string) => page.getByLabel(label, { exact: true })
      const button = (name: string) => page.getByRole('button', { name, exact: true })
      const checkView = async () => {
        await checkColors(page)
        for (const width of [360, 390, 768, 1440]) {
          await page.setViewportSize({ width, height: 840 })
          for (const size of ['200%', '100%']) {
            const fits = await page.evaluate(fontSize => {
              document.documentElement.style.fontSize = fontSize
              return document.documentElement.scrollWidth <= innerWidth
            }, size)
            expect(fits, String(width) + 'px at ' + size).toBe(true)
          }
        }
      }
      try {
        diag.phase('install-wizard')
        await page.emulateMedia({ colorScheme: external ? 'light' : 'dark' })
        const code = app.issue('init')
        const publicOrigin = app.origin.replace('127.0.0.1', '203.0.113.10')
        if (source === 'remote') {
          // Exercise browser origin and cookie rules while keeping all traffic on loopback.
          await page.route('**/*', async route => {
            const request = route.request()
            const url = new URL(request.url())
            // Chromium blocks public HTTP to a loopback subresource. Other journeys probe real TLS.
            if (url.hostname === 'panel.example.test' && url.pathname === '/healthz') return route.fulfill({ json: { ok: true } })
            if (url.hostname === 'panel.example.test') return route.continue()
            if (url.origin !== publicOrigin) return route.abort()
            const response = await route.fetch({
              url: app.origin + url.pathname + url.search,
              headers: { ...await request.allHeaders(), host: url.host },
              maxRedirects: 0,
            })
            await route.fulfill({ response })
          })
          await page.goto(publicOrigin + '/install')
          await expect(page.getByText(/当前为明文 HTTP/)).toBeVisible()
        } else {
          await page.goto(app.origin)
          await expect(page.getByText(/当前为明文 HTTP/)).toHaveCount(0)
        }
        await field('一次性安装码').fill(code)
        await button('验证并检测环境').click()
        await button('配置数据库').click()
        await expect(field('随包数据库')).toBeChecked()
        if (external) {
          await field('外部数据库').check()
          const peer = new URL('http://' + db.DS_DB_ADDR)
          await field('主机').fill(peer.hostname.replace(/^\[|\]$/g, ''))
          await field('端口').fill(peer.port)
          await field('库名').fill(db.DS_DB_NAME)
          await field('关闭（仅回环）').check()
          await field('迁移账号').fill(db.DS_DB_USER)
          await field('迁移密码').fill(readFileSync(db.DS_DB_PASSWORD_FILE, 'utf8'))
          await field('运行账号').fill(db.DS_DB_RUNTIME_USER)
          await field('运行密码').fill(readFileSync(db.DS_DB_RUNTIME_PASSWORD_FILE, 'utf8'))
        }
        await checkView()
        await button('验证并继续').click()
        await bindDomain(page)
        await field('站点名称').fill('星空站点')
        if (external || source === 'commerce') await field('正式').check()
        await field('管理员邮箱').fill(email)
        if (source === 'security') {
          await page.setViewportSize({ width: 360, height: 840 })
          const rules = page.locator('.password-rules')
          await expect(rules).toBeVisible()
          await expect(rules.locator('.met')).toHaveCount(0)
          await field('管理员密码').fill('Aaaaa!')
          await expect(rules.locator('.met')).toHaveCount(3)
          await field('管理员密码').fill('Aaaaaa1')
          await expect(rules.locator('.met')).toHaveText(['✓7 位以上', '✓大写', '✓小写'])
          await field('确认密码').fill('Aaaaaa1')
          await button('核对安装信息').click()
          await expect(page.getByRole('alert')).toContainText('缺少符号')
        }
        await field('管理员密码').fill(password)
        await expect(page.locator('.password-rules .met')).toHaveCount(4)
        await field('确认密码').fill(randomBytes(8).toString('hex'))
        await button('核对安装信息').click()
        await expect(page.getByRole('alert')).toContainText('两次密码须一致')
        await expect(field('管理员密码')).toHaveValue('')
        await checkView()
        await field('管理员密码').fill(password)
        await field('确认密码').fill(password)
        await button('核对安装信息').click()
        await expect(button('确认并安装')).toBeVisible()
        await expect(page.locator('main')).not.toContainText(email)
        await expect(page.locator('main input')).toHaveCount(0)
        await checkView()

        if (source === 'remote') {
          await button('确认并安装').click()
          await finishInstallToLogin(page)
          await field('邮箱').fill(email)
          await field('密码').fill(password)
          await button('登录').click()
          await expect(page).toHaveURL(/\/home$/)
          for (const path of ['/install', '/api/v1/install/status', '/mode.js', '/login', '/']) {
            const response = await page.request.get(app.origin + path, { headers: { host: new URL(publicOrigin).host } })
            expect(response.status()).toBe(403)
          }
          return
        }

        // Share only the already claimed cookie, as if two browsers resumed one
        // installation. Release both confirmations at the same network boundary.
        diag.phase('concurrent-submit')
        const second = await browser.newContext({ storageState: await page.context().storageState() })
        try {
          const other = await second.newPage()
          await other.goto(app.origin + '/install')
          await expect(other.getByText('检测结果')).toBeVisible()
          let statuses: number[] = []
          await page.route('**/api/v1/install/submit', async route => {
            const url = route.request().url()
            const body = route.request().postData()!
            const csrf = route.request().headers()['x-csrf-token']
            const [first, rival] = await Promise.all([
              route.fetch(),
              other.evaluate(async ({ url, body, csrf }) => (await fetch(url, {
                method: 'POST', body, headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
              })).status, { url, body, csrf }),
            ])
            statuses = [first.status(), rival]
            await route.fulfill({ response: first })
          })
          await button('确认并安装').click()
          await expect.poll(() => statuses.slice().sort(), { timeout: 20_000 }).toEqual([201, 409])
          if (statuses[0] === 409) {
            await expect(page.getByRole('alert')).toContainText('确认信息已失效')
            await page.getByRole('link', { name: '前往登录' }).click()
            await expect(page).toHaveURL(secureLogin)
          } else {
            await finishInstallToLogin(page)
          }
          await page.goto(app.origin + '/login')
          expect((await other.goto(app.origin + '/install'))?.status()).toBe(404)
        } finally {
          await second.close()
        }

        diag.phase('admin-login')
        expect((await page.request.get(app.origin + '/api/v1/install/status')).status()).toBe(404)
        await checkView()
        await field('邮箱').fill(email)
        await field('密码').fill(randomBytes(24).toString('hex'))
        await button('登录').click()
        await expect(page.getByRole('alert')).toHaveText('邮箱或密码不正确。')
        await field('密码').fill(password)
        await button('登录').click()
        await expect(page).toHaveURL(app.origin + '/home')
        for (const text of ['已安装', '支付未配置', '上游未配置', '绑定多因素认证', external || source === 'commerce' ? '正式环境' : '演示环境']) {
          await expect(page.getByText(text).first()).toBeVisible()
        }
        const preference = external ? 'dark' : 'light'
        const saved = page.waitForResponse('**/api/v1/auth/theme')
        await field(external ? '深色' : '浅色').check()
        expect((await saved).status()).toBe(204)
        await page.reload()
        await expect(page.locator('html')).toHaveAttribute('data-account-mode', preference)
        await expect(page.locator('html')).toHaveAttribute('data-theme', preference)
        await expect(button('退出登录')).toBeVisible()
        await checkView()
        for (const value of [password, code, readFileSync(db.DS_DB_RUNTIME_PASSWORD_FILE, 'utf8')]) {
          expect(await app.leaked(value)).toBe(false)
        }
        if (source === 'security' || source === 'commerce' || source === 'ledger') {
          diag.phase(source + '-journey')
          const visitor = await browser.newContext({ colorScheme: 'light', reducedMotion: 'reduce' })
          try {
            const user = await visitor.newPage()
            diag.track(user, 'user')
            if (source === 'security') await securityJourney(page, user, app.origin, password)
            else await commerceJourney(page, user, app.origin, password, async () => {
              fixture.stdin.write('expire-quotes\n')
              await expect.poll(() => output.includes('expired')).toBe(true)
            }, source === 'ledger' ? async () => {
              fixture.stdin.write('hold-jobs\n')
              await expect.poll(() => output.includes('held')).toBe(true)
              await fundWallet(user)
              await app.restart(async () => {
                fixture.stdin.write('release-jobs\n')
                await expect.poll(() => output.includes('released')).toBe(true)
              })
              await page.reload()
              await user.reload()
              await expect(user.locator('.paper .kpi')).toHaveText('CNY 100.00')
            } : undefined)
          } finally {
            await visitor.close()
          }
        }
        diag.phase('logout-and-maintenance')
        if (source === 'security' || source === 'commerce' || source === 'ledger') {
          await page.goto(app.origin + '/home')
        }
        expect(await page.evaluate(async () => (await fetch('/api/v1/auth/logout', { method: 'POST' })).status)).toBe(403)
        await button('退出登录').click()
        await expect(page).toHaveURL(app.origin + '/login')
        await expect(page.locator('html')).toHaveAttribute('data-mode', 'system')
        await page.goto(app.origin + '/home')
        await expect(page).toHaveURL(app.origin + '/login')
        rmSync(join(app.cwd, 'data', 'state', 'install.lock'))
        expect((await page.goto(app.origin))?.status()).toBe(503)
        await expect(page.locator('body')).toContainText('DS-I301')
        await expect(page.getByRole('heading', { name: '站点维护' })).toBeVisible()
        await checkView()
      } catch (err) {
        failed = true
        throw err
      } finally {
        await diag.flushOnFailure(failed)
        await app.stop()
      }
    } catch (err) {
      failed = true
      await diag.flushOnFailure(true)
      throw err
    } finally {
      fixture.stdin.end()
      await done
    }
    expect(output.trim().split('\n').at(-1)).toBe('1')
  })
}

// Independent authenticator for the randomly provisioned test account.
function authenticator(encoded: string) {
  const bits = [...encoded].map(c => 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0')).join('')
  const seed = Buffer.from(bits.match(/.{8}/g)!.map(b => parseInt(b, 2)))
  const step = Buffer.alloc(8)
  step.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30000)))
  const sum = createHmac('sha1', seed).update(step).digest()
  return String((sum.readUInt32BE(sum[19] & 15) & 0x7fffffff) % 1000000).padStart(6, '0')
}

async function layout(page: Page) {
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

async function registerMember(admin: Page, visitor: Page, origin: string, ownerPassword: string) {
  const field = (label: string) => visitor.getByLabel(label, { exact: true })
  const click = (name: string) => visitor.getByRole('button', { name, exact: true }).click()
  const manage = (name: string) => admin.getByRole('button', { name, exact: true }).click()
  const email = 'member@example.invalid'
  const password = randomBytes(18).toString('hex') + '1aZ!'
  const login = async () => {
    await field('邮箱').fill(email)
    await field('密码').fill(password)
    await click('登录')
  }
  await expect(admin.getByRole('link', { name: '管理后台' })).toHaveCount(0)
  await admin.goto(origin + '/admin')
  await expect(admin.getByRole('button', { name: '开启注册' })).toBeDisabled()
  await admin.getByLabel('当前账号密码', { exact: true }).fill(ownerPassword)
  await manage('验证身份')
  await manage('开启注册')
  await manage('确认操作')
  await expect(admin.getByRole('button', { name: '关闭注册' })).toBeVisible()
  await layout(admin)
  await visitor.goto(origin + '/login')
  await expect(visitor.locator('.password-rules')).toHaveCount(0)
  await visitor.getByRole('link', { name: '注册账号' }).click()
  await field('邮箱').fill(email)
  await layout(visitor)
  await field('密码').fill(password)
  await expect(visitor.locator('.password-rules .met')).toHaveCount(4)
  await field('确认密码').fill(password)
  await click('创建账号')
  await expect(visitor.getByRole('status')).toContainText('注册请求已处理')
  await visitor.getByRole('link', { name: '返回登录' }).click()
  await login()
  await expect(visitor).toHaveURL(origin + '/home')
  await expect(visitor.getByRole('link', { name: '管理后台' })).toHaveCount(0)
  expect((await visitor.request.get(origin + '/admin')).status()).toBe(403)
  return { field, click, manage, email, password }
}

async function securityJourney(admin: Page, visitor: Page, origin: string, ownerPassword: string) {
  const member = await registerMember(admin, visitor, origin, ownerPassword)
  const { field, click, manage, email } = member
  let password = member.password
  const login = async () => {
    await field('邮箱').fill(email)
    await field('密码').fill(password)
    await click('登录')
  }
  await visitor.getByRole('link', { name: '个人中心' }).click()
  await field('显示名称').fill('星空用户')
  await click('保存资料')
  await expect(visitor.getByRole('status')).toContainText('已保存')
  await layout(visitor)
  await field('当前密码').fill(password)
  password = randomBytes(18).toString('hex') + '2rA!'
  await field('新密码').fill(password)
  await expect(visitor.locator('.password-rules .met')).toHaveCount(4)
  await field('确认新密码').fill(password)
  await click('更新密码')
  await expect(visitor.getByRole('status')).toContainText('密码已更改')
  await field('会话').check()
  await expect(visitor.getByText('当前会话')).toBeVisible()
  await field('安全').check()
  await field('当前账号密码').fill(password)
  await click('验证身份')
  await click('绑定验证器')
  const seed = await visitor.locator('[data-seed]').innerText()
  await field('验证器动态码').fill(authenticator(seed))
  await click('验证并绑定')
  await expect(visitor.locator('[data-recovery]')).toHaveCount(10)
  const code = await visitor.locator('[data-recovery]').first().innerText()
  await layout(visitor)
  await click('我已保存')
  await expect(visitor.locator('[data-recovery]')).toHaveCount(0)
  const stored = await visitor.evaluate(() => JSON.stringify([localStorage, sessionStorage]))
  expect([code, seed, password].some(value => stored.includes(value))).toBe(false)
  await click('退出登录')
  await login()
  await expect(visitor.getByRole('heading', { name: '二步验证' })).toBeVisible()
  expect((await visitor.request.get(origin + '/api/v1/me')).status()).toBe(401)
  await field('动态码或恢复码').fill(code)
  await click('验证并登录')
  await visitor.getByRole('link', { name: '个人中心' }).click()
  await field('活动').check()
  await expect(visitor.getByText('使用恢复码', { exact: true })).toBeVisible()
  await layout(visitor)
  await admin.getByLabel('搜索账号').fill(email)
  await manage('筛选')
  await admin.getByRole('article').filter({ hasText: email }).getByRole('button').click()
  await expect(admin.getByText('MFA 已绑定')).toBeVisible()
  await layout(admin)
  await manage('停用账号')
  await manage('确认操作')
  await expect(admin.getByRole('button', { name: '启用账号' })).toBeVisible()
  expect((await visitor.request.get(origin + '/api/v1/me')).status()).toBe(401)
  await manage('启用账号')
  await manage('确认操作')
  await manage('重置多因素认证')
  await admin.getByLabel('凭据遗失').check()
  await manage('确认操作')
  await expect(admin.getByText('MFA 未绑定')).toBeVisible()
  await manage('签发恢复令牌')
  await admin.getByLabel('身份核实').check()
  await manage('确认操作')
  const grant = await admin.locator('[data-grant]').innerText()
  await manage('完成交付')
  await visitor.context().clearCookies()
  await visitor.goto(origin + '/recover')
  await field('邮箱').fill(email)
  await field('恢复令牌').fill(grant)
  password = randomBytes(18).toString('hex') + '1eQ!'
  await field('新密码').fill(password)
  await expect(visitor.locator('.password-rules .met')).toHaveCount(4)
  await field('确认密码').fill(password)
  await click('重设密码')
  await expect(visitor.getByRole('status')).toContainText('密码已更新')
  await admin.getByLabel('审计日志', { exact: true }).check()
  await admin.getByLabel('操作', { exact: true }).fill('recovery.complete')
  await manage('查询审计日志')
  await expect(admin.getByRole('heading', { name: '重设密码', exact: true })).toBeVisible()
  await layout(admin)
}

async function commerceJourney(admin: Page, user: Page, origin: string, ownerPassword: string, expire: () => Promise<void>, fund?: () => Promise<void>) {
  const { click, manage } = await registerMember(admin, user, origin, ownerPassword)
  const fill = (name: string, value: string) => admin.getByLabel(name, { exact: true }).fill(value)
  const dialog = user.getByRole('dialog')
  const save = async () => {
    await manage('保存')
    await expect(admin.getByRole('dialog')).toHaveCount(0)
  }
  const addPrice = async (amount: string) => {
    await manage('追加价格')
    await fill('新购金额', amount)
    await fill('续费金额', '3500')
    await save()
  }
  await expect(user.getByRole('link', { name: '商品管理' })).toHaveCount(0)
  expect((await user.request.get(origin + '/admin/products')).status()).toBe(403)
  await admin.getByRole('link', { name: '商品管理' }).click()
  await manage('新增账号')
  await fill('账号名称', '通用资源池')
  await save()
  await manage('新增商品')
  await fill('商品名称', '通用计算')
  await fill('商品编码 SKU', 'COMPUTE-1')
  await manage('添加选项')
  await fill('配置名称', '区域')
  await fill('可选值（逗号分隔）', '一区，二区')
  await layout(admin)
  await save()
  await addPrice('2300')
  await manage('追加映射')
  await fill('远端 SKU', 'GENERAL')
  await fill('区域的远端字段', 'region')
  await save()
  await manage('上架')
  await manage('确认上架')
  await expect(admin.getByRole('dialog')).toHaveCount(0)
  await expect(admin.getByText('已上架', { exact: true })).toBeVisible()
  await layout(admin)
  const updated = admin.waitForResponse('**/api/v1/auth/theme')
  await admin.getByLabel('深色', { exact: true }).check()
  expect((await updated).status()).toBe(204)
  await layout(admin)
  await admin.setViewportSize({ width: 390, height: 880 })
  await expect(admin.getByRole('button', { name: '服务', exact: true })).toHaveAttribute('aria-current', 'page')

  await expect(user.getByRole('link', { name: '账本与对账' })).toHaveCount(0)
  if (fund) await fund()
  else {
    await user.getByRole('link', { name: '我的钱包' }).click()
    await expect(user.locator('.paper .kpi')).toHaveText('CNY 0.00')
    await expect(user.getByRole('button', { name: '演示充值' })).toHaveCount(0)
  }
  await click('商城')
  await expect(user.getByText('通用计算')).toBeVisible()
  await layout(user)
  await user.getByLabel('深色', { exact: true }).check()
  await expect(user.locator('html')).toHaveAttribute('data-theme', 'dark')
  await click('选择配置')
  await dialog.getByRole('combobox').selectOption({ label: '二区' })
  await click('获取报价')
  await expect(dialog).toContainText('CNY 23.00')
  await layout(user)
  await addPrice('2700')
  await click('确认下单')
  await expect(dialog.getByRole('alert')).toContainText('已变更')
  await click('重新获取报价')
  await expect(dialog).toContainText('CNY 27.00')
  await expire()
  await click('确认下单')
  await expect(dialog.getByRole('alert')).toContainText('已过期')
  await click('重新获取报价')
  await expect(dialog.getByRole('alert')).toHaveCount(0)

  let sameOrder = false
  await user.route('**/api/v1/orders', async route => {
    if (route.request().method() !== 'POST') return route.continue()
    const [a, b] = await Promise.all([route.fetch(), route.fetch()])
    sameOrder = a.ok() && b.ok() && !!(await a.json()).order.id && (await a.json()).order.id === (await b.json()).order.id
    await route.fulfill({ response: a })
  })
  await click('确认下单')
  await expect(user).toHaveURL(origin + '/orders')
  expect(sameOrder).toBe(true)
  await expect(dialog).toContainText('二区')
  if (fund) {
    await settleWallet(admin, user, click, manage)
    return
  }
  await click('发起付款')
  await expect(dialog.getByRole('alert')).toContainText('尚未启用支付渠道')
  await layout(user)
  await click('关闭弹层')
  await expect(user.getByRole('button', { name: '查看详情' })).toHaveCount(1)
  await layout(user)
  await user.getByLabel('浅色', { exact: true }).check()
  await expect(user.locator('html')).toHaveAttribute('data-theme', 'light')
  await layout(user)
  await addPrice('2900')
  await manage('交易')
  await expect(admin.getByText('CNY 27.00')).toBeVisible()
  await expect(admin.getByRole('button', { name: /已支付|发起付款/ })).toHaveCount(0)
  await layout(admin)
  await click('查看详情')
  await click('取消未付订单')
  await click('确认取消')
  await expect(user.getByText('已取消', { exact: true }).filter({ visible: true })).toBeVisible()
  await manage('刷新订单')
  await expect(admin.getByText('已取消', { exact: true }).filter({ visible: true })).toBeVisible()
}

async function fundWallet(user: Page) {
  await user.getByRole('link', { name: '我的钱包' }).click()
  await expect(user.locator('.paper .kpi')).toHaveText('CNY 0.00')
  await layout(user)
  await user.getByRole('button', { name: '演示充值' }).click()
  const input = user.getByLabel('充值金额（CNY）')
  await input.fill('0.001')
  await expect(user.getByRole('button', { name: '确认充值' })).toBeDisabled()
  await input.fill('100.00')
  await layout(user)
  await user.getByRole('button', { name: '确认充值' }).click()
  await expect(user.locator('.paper .kpi')).toHaveText('CNY 100.00')
}

async function settleWallet(admin: Page, user: Page, click: (name: string) => Promise<void>, manage: (name: string) => Promise<void>) {
  await click('余额支付')
  await expect(user.getByRole('dialog')).toContainText('CNY 100.00')
  await layout(user)
  await click('确认余额支付')
  await expect(user.getByText('余额支付成功')).toBeVisible()
  await user.getByRole('link', { name: '我的钱包' }).click()
  await expect(user.locator('.paper .kpi')).toHaveText('CNY 73.00')
  await expect(user.getByText('CNY −27.00')).toBeVisible()
  await layout(user)
  await admin.getByRole('link', { name: '订单管理' }).click()
  await admin.locator('tbody tr').filter({ hasText: '通用计算' }).getByRole('button', { name: '查看详情' }).click()
  await manage('整单冲正')
  await expect(admin.getByRole('button', { name: '确认整单冲正' })).toBeDisabled()
  await admin.getByRole('dialog').getByRole('combobox').selectOption('undelivered')
  await layout(admin)
  await manage('确认整单冲正')
  await expect(admin.getByText('整单冲正已入账')).toBeVisible()
  await click('刷新余额')
  await expect(user.locator('.paper .kpi')).toHaveText('CNY 100.00')
  await expect(user.getByText('整单冲正')).toBeVisible()
  await admin.getByRole('link', { name: '账本与对账' }).click()
  await manage('执行对账')
  await expect(admin.getByText('本次对账未发现差异。')).toBeVisible()
  await layout(admin)
  await admin.getByLabel('任务队列', { exact: true }).check()
  await expect(async () => {
    await manage('刷新')
    await expect(admin.getByText('已完成', { exact: true })).toHaveCount(6, { timeout: 1000 })
  }).toPass({ timeout: 12000 })
  await expect(admin.getByText('订单时间线 · 2 次尝试')).toBeVisible()
  await layout(admin)
  await admin.getByLabel('浅色', { exact: true }).check()
  await expect(admin.locator('html')).toHaveAttribute('data-theme', 'light')
  await layout(admin)
  await admin.getByLabel('账本概览', { exact: true }).check()
  await layout(admin)
}
