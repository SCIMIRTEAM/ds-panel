import { fixtureBuild, fixtureServe } from './install-domain'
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
let pgfixture: string
const baseEnv = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith('DS_')))

test.beforeAll(() => {
  test.setTimeout(120_000)
  root = mkdtempSync(join(tmpdir(), 'ds-panel-adminpath-'))
  const ext = process.platform === 'win32' ? '.exe' : ''
  binary = join(root, 'ds-panel' + ext)
  pgfixture = join(root, 'pgfixture' + ext)
  execFileSync('go', [...fixtureBuild, binary, './cmd/ds-panel'], { cwd: '..', env: baseEnv })
  execFileSync('go', ['build', '-o', pgfixture, './tests/pgfixture'], { cwd: '..', env: baseEnv })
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

test('install wizard validates admin path, hides /admin with 404, isolates portal and updates path with reauth', async ({ page, browser }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(120_000)

  const dbDir = mkdtempSync(join(root, 'db-'))
  const fixture = spawn(pgfixture, [dbDir], { cwd: '..' })
  let pgOut = ''
  fixture.stdout.on('data', data => { pgOut += data })
  const pgDone = once(fixture, 'close')
  await expect.poll(() => pgOut.includes('\n') || fixture.exitCode !== null, { timeout: 30_000 }).toBe(true)
  const db: Record<string, string> = JSON.parse(pgOut.split('\n')[0])

  const cwd = mkdtempSync(join(root, 'site-'))
  let logs = ''
  const child = spawn(binary, fixtureServe(), {
    cwd,
    env: { ...baseEnv, ...db, DS_ADMIN_PATH: '/preset-ops' },
  })
  child.stdout.on('data', data => { logs += data })
  child.stderr.on('data', data => { logs += data })

  try {
    await expect.poll(() => logs.includes('HTTP listening on') || child.exitCode !== null, { timeout: 20_000 }).toBe(true)
    expect(logs.includes('HTTP listening on')).toBe(true)
    const origin = 'http://' + logs.match(/127\.0\.0\.1:\d+/)![0]
    const code = execFileSync(binary, ['init'], { cwd, env: baseEnv, encoding: 'utf8' }).trim()
    const email = 'owner@example.invalid'
    const password = randomBytes(18).toString('base64url') + '1zA!'
    const field = (label: string) => page.getByLabel(label, { exact: true })
    const button = (name: string) => page.getByRole('button', { name, exact: true })

    // 1. Walk wizard to Step 5 (后台路径), verify DS_ADMIN_PATH prefill and validation.
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto(origin + '/install')
    await field('一次性安装码').fill(code)
    await button('验证并检测环境').click()
    await button('配置数据库').click()
    await button('验证并继续').click()
    await field('站点域名').fill('panel.example.test')
    await button('检测并开启 HTTPS').click()

    const pathField = field('后台路径')
    await expect(pathField).toBeVisible()
    await expect(pathField).toHaveValue('/preset-ops')
    await checkColors(page)

    // Invalid format and reserved paths blocked.
    await pathField.fill('/login')
    await expect(page.getByText('该路径为系统保留路径')).toBeVisible()
    await expect(button('保存后台路径')).toBeDisabled()

    await pathField.fill('/api')
    await expect(page.getByText('该路径为系统保留路径')).toBeVisible()
    await expect(button('保存后台路径')).toBeDisabled()

    await pathField.fill('/a')
    await expect(page.getByText('后台路径须以 / 开头')).toBeVisible()
    await expect(button('保存后台路径')).toBeDisabled()

    await pathField.fill('/a/b')
    await expect(page.getByText('后台路径须以 / 开头')).toBeVisible()
    await expect(button('保存后台路径')).toBeDisabled()

    // Valid custom admin path accepted.
    await pathField.fill('/xyz-manage')
    await expect(button('保存后台路径')).toBeEnabled()
    await expect(page.locator('.preview-box code')).toContainText('/xyz-manage')
    await button('保存后台路径').click()

    await field('站点名称').fill('分离站点')
    await field('管理员邮箱').fill(email)
    await field('管理员密码').fill(password)
    await field('确认密码').fill(password)
    await button('核对安装信息').click()
    await expect(page.getByText('/xyz-manage', { exact: true })).toBeVisible()
    await button('确认并安装').click()

    // 2. Completion page shows full HTTPS admin URL.
    await expect(page.getByRole('heading', { name: '安装完成' })).toBeVisible({ timeout: 20_000 })
    const adminUrlText = await page.locator('dd.mono').first().innerText()
    expect(adminUrlText).toMatch(/^https:\/\/panel\.example\.test:\d+\/xyz-manage$/)
    await expect(page.getByRole('link', { name: '前往管理后台' })).toHaveAttribute('href', adminUrlText)

    // 3. Old /admin and /admin/* return 404 identical to nonexistent route.
    const notFound = await page.request.get(origin + '/no-such-page')
    expect(notFound.status()).toBe(404)
    const notFoundBody = await notFound.text()
    for (const oldPath of ['/admin', '/admin/overview', '/admin/products', '/admin/admin-path']) {
      const res = await page.request.get(origin + oldPath)
      expect(res.status(), oldPath).toBe(404)
      expect(await res.text(), oldPath).toBe(notFoundBody)
    }

    // 4. Anonymous access at /xyz-manage renders Admin Login without exposing portal registration.
    await page.goto(origin + '/xyz-manage')
    await expect(page.getByRole('heading', { name: '管理后台登录' })).toBeVisible()
    await expect(page.getByRole('link', { name: '注册账号' })).toHaveCount(0)
    await field('邮箱').fill(email)
    await field('密码').fill(password)
    await button('管理后台登录').click()
    await expect(page).toHaveURL(origin + '/xyz-manage/overview', { timeout: 15_000 })
    await expect(page.getByRole('heading', { name: '管理概览' })).toBeVisible()

    // Verify navigation links use /xyz-manage prefix.
    const nav = page.getByRole('navigation', { name: '账号导航' })
    await expect(nav.getByRole('link', { name: '后台路径' })).toHaveAttribute('href', '/xyz-manage/admin-path')
    await expect(nav.getByRole('link', { name: '商品管理' })).toHaveAttribute('href', '/xyz-manage/products')

    // 5. Portal /home does NOT expose /xyz-manage or admin navigation.
    const portalPage = await browser.newPage({ storageState: await page.context().storageState() })
    try {
      await portalPage.goto(origin + '/home')
      await expect(portalPage.getByRole('heading', { name: '站点概览' })).toBeVisible()
      const portalHtml = await portalPage.content()
      expect(portalHtml).not.toContain('xyz-manage')
      await expect(portalPage.getByRole('link', { name: '运营总览' })).toHaveCount(0)
      await expect(portalPage.getByRole('link', { name: '后台路径' })).toHaveCount(0)
    } finally {
      await portalPage.close()
    }

    // 6. Change admin path in Settings with reauth: /xyz-manage -> /ops-panel.
    await nav.getByRole('link', { name: '后台路径' }).click()
    await expect(page).toHaveURL(origin + '/xyz-manage/admin-path')
    await expect(page.getByRole('heading', { level: 1, name: '后台路径', exact: true })).toBeVisible()
    await checkColors(page)

    // Save disabled prior to reauth.
    await field('新后台路径').fill('/ops-panel')
    await expect(button('保存修改')).toBeDisabled()

    // Complete reauth.
    await field('当前账号密码').fill(password)
    await button('验证身份').click()
    await expect(page.getByText('已验证身份', { exact: true })).toBeVisible()
    await expect(button('保存修改')).toBeEnabled()

    await button('保存修改').click()
    const dlg = page.getByRole('dialog')
    await expect(dlg.getByRole('heading', { name: '确认修改后台路径' })).toBeVisible()
    await dlg.getByRole('button', { name: '确认修改', exact: true }).click()

    await expect(page.getByRole('heading', { name: '后台路径已更新' })).toBeVisible()
    await expect(page.locator('.updated-card')).toContainText(origin + '/ops-panel')
    await checkColors(page)

    // Old /xyz-manage immediately returns 404.
    expect((await page.request.get(origin + '/xyz-manage')).status()).toBe(404)
    expect((await page.request.get(origin + '/xyz-manage/overview')).status()).toBe(404)

    // New /ops-panel works immediately.
    await page.getByRole('link', { name: '前往新后台地址' }).click()
    await expect(page).toHaveURL(origin + '/ops-panel/admin-path')
    await expect(page.locator('.current-card')).toContainText('/ops-panel')
  } finally {
    if (child.exitCode === null && child.signalCode === null) {
      const exit = once(child, 'exit')
      child.kill()
      await exit
    }
    fixture.stdin.end()
    await pgDone
  }
})
