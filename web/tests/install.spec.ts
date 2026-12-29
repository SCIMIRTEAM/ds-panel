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

async function site(page: Page) {
  const cwd = mkdtempSync(join(root, 'site-'))
  const child = spawn(binary, ['serve', '--listen', '127.0.0.1:0'], { cwd, env })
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
