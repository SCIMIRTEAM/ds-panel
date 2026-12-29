import { expect, test, type Page } from '@playwright/test'
import { execFileSync, spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { chmodSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

// Keep transient installation credentials out of browser trace archives.
test.use({ trace: 'off', reducedMotion: 'reduce' })

let root: string
let binary: string
const env = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith('DS_')))

test.beforeAll(() => {
  test.setTimeout(120_000)
  root = mkdtempSync(join(tmpdir(), 'ds-panel-browser-'))
  binary = join(root, process.platform === 'win32' ? 'ds-panel.exe' : 'ds-panel')
  execFileSync('go', ['build', '-o', binary, './cmd/ds-panel'], { cwd: '..', env })
})

test.afterAll(() => rmSync(root, { recursive: true, force: true }))

async function site(page: Page, config: Record<string, string> = {}) {
  const cwd = mkdtempSync(join(root, 'site-'))
  const child = spawn(binary, ['serve', '--listen', '127.0.0.1:0'], { cwd, env: { ...env, ...config } })
  let logs = ''
  child.stdout.on('data', data => { logs += data })
  child.stderr.on('data', data => { logs += data })
  try {
    await expect.poll(() => logs.includes('HTTP listening on')).toBe(true)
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
      async stop() {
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
    await page.reload()
    await page.getByLabel('一次性安装码', { exact: true }).fill(code)
    await page.getByRole('button', { name: '验证并检测环境' }).click()
    await expect(page.getByText('检测结果')).toBeVisible()
    await page.context().clearCookies()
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

for (const source of ['bundled', 'external']) {
  test(source + ' · PostgreSQL install, concurrent confirmation, sign in and logout', async ({ page, browser }) => {
    test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
    test.setTimeout(90_000)
    const dir = mkdtempSync(join(root, 'db-'))
    const fixture = spawn('go', ['run', './tests/pgfixture', dir], { cwd: '..' })
    let output = ''
    fixture.stdout.on('data', data => { output += data })
    const done = once(fixture, 'close')
    try {
      await expect.poll(() => output.includes('\n') || fixture.exitCode !== null, { timeout: 30000 }).toBe(true)
      const db: Record<string, string> = JSON.parse(output.split('\n')[0])
      const external = source === 'external'
      const app = await site(page, external ? {
        DS_EXTERNAL_DB_ADDR: db.DS_DB_ADDR, DS_EXTERNAL_DB_NAME: db.DS_DB_NAME,
      } : db)
      const password = randomBytes(24).toString('base64url') + '1zA!'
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
        await page.emulateMedia({ colorScheme: external ? 'light' : 'dark' })
        const code = app.issue('init')
        await page.goto(app.origin)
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
        await field('站点名称').fill('星空站点')
        await expect(field('规范站点地址')).toHaveValue(app.origin)
        if (external) await field('正式').check()
        await field('管理员邮箱').fill(email)
        await field('管理员密码').fill(password)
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

        // Share only the already claimed cookie, as if two browsers resumed one
        // installation. Release both confirmations at the same network boundary.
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
          await expect.poll(() => statuses.slice().sort()).toEqual([201, 409])
          if (statuses[0] === 409) {
            await expect(page.getByRole('alert')).toContainText('确认信息已失效')
            await page.getByRole('link', { name: '查看首页' }).click()
          }
          await expect(page).toHaveURL(app.origin + '/login')
          expect((await other.goto(app.origin + '/install'))?.status()).toBe(404)
        } finally {
          await second.close()
        }

        expect((await page.request.get(app.origin + '/api/v1/install/status')).status()).toBe(404)
        await checkView()
        await field('邮箱').fill(email)
        await field('密码').fill(randomBytes(24).toString('hex'))
        await button('登录').click()
        await expect(page.getByRole('alert')).toHaveText('邮箱或密码不正确。')
        await field('密码').fill(password)
        await button('登录').click()
        await expect(page).toHaveURL(app.origin + '/home')
        for (const text of ['已安装', '支付未配置', '上游未配置', '绑定多因素认证', external ? '正式环境' : '演示环境']) {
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
      } finally {
        await app.stop()
      }
    } finally {
      fixture.stdin.end()
      await done
    }
    expect(output.trim().split('\n').at(-1)).toBe('1')
  })
}
