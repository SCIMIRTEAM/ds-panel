import { expect, test, type Page } from '@playwright/test'

test.use({ reducedMotion: 'reduce' })

const now = '2026-12-30T08:00:00Z'
const certPemText = '-----BEGIN CERTIFICATE-----\nMIIFakeCertChainForBrowserTest\n-----END CERTIFICATE-----'
const keyPemText = '-----BEGIN PRIVATE KEY-----\nSuperSecretPrivateKeyNeverEcho123456\n-----END PRIVATE KEY-----'

type MockDomain = {
  id: string
  host: string
  displayHost: string
  isPrimary: boolean
  dnsStatus: 'unchecked' | 'ok' | 'mismatch' | 'error'
  dnsCheckedAt?: string
  dnsIps: string[]
  dnsError: string
  certSource: 'acme' | 'custom'
  certStatus: 'none' | 'pending' | 'valid' | 'failed'
  certNotAfter?: string
  certIssuer: string
  certError: string
  certCheckedAt?: string
  createdAt: string
  updatedAt: string
}

function seedDomains(): MockDomain[] {
  return [
    {
      id: 'd1', host: 'example.com', displayHost: 'example.com', isPrimary: true,
      dnsStatus: 'ok', dnsCheckedAt: now, dnsIps: ['203.0.113.10'], dnsError: '',
      certSource: 'acme', certStatus: 'valid', certNotAfter: '2027-03-15T12:00:00Z',
      certIssuer: "Let's Encrypt R12", certError: '', certCheckedAt: now, createdAt: now, updatedAt: now,
    },
    {
      id: 'd2', host: 'xn--fiqs8s.example.com', displayHost: '测试.example.com', isPrimary: false,
      dnsStatus: 'mismatch', dnsCheckedAt: now, dnsIps: ['198.51.100.99'], dnsError: '解析 IP 与服务器公网 IP 不一致',
      certSource: 'acme', certStatus: 'failed', certIssuer: '', certError: 'acme: HTTP-01 challenge 验证超时',
      createdAt: now, updatedAt: now,
    },
  ]
}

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
  await page.evaluate(() => { document.documentElement.style.fontSize = '' })
  await checkColors(page)
}

test('admin domain page covers binding, DNS, primary, certs, settings and responsive layout', async ({ page }) => {
  let permissions = ['site.manage', 'users.read']
  const domains = seedDomains()
  const settings = {
    acmeEmail: 'ops@example.com', acmeStaging: false, forceHttps: false,
    redirectToPrimary: false, hstsEnabled: false, hstsMaxAge: 31536000,
  }
  const runtime = { tlsMode: 'auto', httpListen: ':80', httpsListen: ':443', publicIps: ['203.0.113.10'] }
  let uploadedKey = ''
  let putBody: Record<string, unknown> | undefined
  const deletedUrls: string[] = []

  await page.context().route('**/api/v1/**', async route => {
    const req = route.request()
    const method = req.method()
    const path = new URL(req.url()).pathname.slice('/api/v1/'.length)
    const canManage = permissions.includes('site.manage')

    if (path === 'auth/session') {
      return route.fulfill({ json: {
        site: '测试站点', mode: 'demo', timezone: 'Asia/Shanghai', currency: 'CNY',
        demoTopUp: true, demoPaymentAllowed: true, paymentConfigured: false, upstreamConfigured: false,
        mockAllowed: true, registration: false, challenge: false, csrf: 'csrf-token',
        account: { id: canManage ? '1' : '2', email: 'admin@example.com', name: '管理员', mfa: false, recent: true,
          roles: [canManage ? 'admin' : 'user'], permissions },
      } })
    }
    if (path === 'admin/appearance') return route.fulfill({ json: { theme: null, slots: [] } })
    if (path === 'admin/domains/settings' && method === 'PUT') {
      if (!canManage) return route.fulfill({ status: 403, json: { error: 'forbidden' } })
      putBody = req.postDataJSON()
      Object.assign(settings, putBody)
      return route.fulfill({ json: { settings } })
    }
    if (path === 'admin/domains' && method === 'GET') {
      if (!canManage) return route.fulfill({ status: 403, json: { error: 'forbidden' } })
      return route.fulfill({ json: { domains, settings, runtime } })
    }
    if (path === 'admin/domains' && method === 'POST') {
      if (!canManage) return route.fulfill({ status: 403, json: { error: 'forbidden' } })
      const body = req.postDataJSON()
      const rawHost = String(body.host).toLowerCase()
      const puny = new URL('http://' + rawHost).hostname
      if (domains.some(d => d.host === puny)) return route.fulfill({ status: 409, json: { error: 'domain_exists' } })
      if (body.setPrimary) for (const d of domains) d.isPrimary = false
      const item: MockDomain = {
        id: 'd' + (domains.length + 1), host: puny, displayHost: rawHost,
        isPrimary: Boolean(body.setPrimary), dnsStatus: 'unchecked', dnsIps: [], dnsError: '',
        certSource: 'acme', certStatus: 'none', certIssuer: '', certError: '', createdAt: now, updatedAt: now,
      }
      domains.push(item)
      return route.fulfill({ status: 201, json: { domain: item } })
    }
    const match = path.match(/^admin\/domains\/([^/]+)(?:\/(check-dns|primary|issue-cert|upload-cert))?$/)
    if (match) {
      if (!canManage) return route.fulfill({ status: 403, json: { error: 'forbidden' } })
      const idx = domains.findIndex(d => d.id === match[1])
      if (idx < 0) return route.fulfill({ status: 404, json: { error: 'domain_not_found' } })
      const item = domains[idx]
      if (!match[2] && method === 'DELETE') {
        deletedUrls.push(req.url())
        domains.splice(idx, 1)
        return route.fulfill({ json: { ok: true } })
      }
      if (match[2] === 'check-dns' && method === 'POST') {
        item.dnsStatus = 'ok'
        item.dnsIps = ['203.0.113.10']
        item.dnsError = ''
        item.dnsCheckedAt = now
        return route.fulfill({ json: { domain: item } })
      }
      if (match[2] === 'primary' && method === 'POST') {
        for (const d of domains) d.isPrimary = d.id === item.id
        return route.fulfill({ json: { domain: item } })
      }
      if (match[2] === 'issue-cert' && method === 'POST') {
        if (item.dnsStatus !== 'ok') return route.fulfill({ status: 400, json: { error: 'dns_not_ready' } })
        item.certStatus = 'valid'
        item.certSource = 'acme'
        item.certNotAfter = '2027-03-15T12:00:00Z'
        item.certIssuer = "Let's Encrypt R12"
        item.certError = ''
        return route.fulfill({ json: { domain: item } })
      }
      if (match[2] === 'upload-cert' && method === 'POST') {
        const body = req.postDataJSON()
        uploadedKey = body.keyPem
        item.certSource = 'custom'
        item.certStatus = 'valid'
        item.certNotAfter = '2027-06-01T00:00:00Z'
        item.certIssuer = 'Custom CA'
        item.certError = ''
        return route.fulfill({ json: { domain: item } })
      }
    }
    return route.fulfill({ json: {} })
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/admin/domains')
  await expect(page.getByRole('heading', { level: 1, name: '域名与证书' })).toBeVisible()
  await expect(page.getByRole('navigation', { name: '账号导航' }).getByRole('link', { name: '域名与证书' }))
    .toHaveAttribute('aria-current', 'page')
  await expect(page.getByText('自动 HTTPS (:80/:443)')).toBeVisible()
  await expect(page.getByText('HTTP :80 · HTTPS :443')).toBeVisible()
  await expect(page.locator('.runtime-card').getByText('203.0.113.10', { exact: true })).toBeVisible()

  await page.getByRole('button', { name: '公网 IP 说明' }).focus()
  await expect(page.getByRole('tooltip')).toContainText('A 或 AAAA')
  await page.keyboard.press('Escape')

  const card = (host: string) => page.locator('.domain-card').filter({ hasText: host }).first()
  const first = card('example.com')
  await expect(first.getByText('主域名', { exact: true })).toBeVisible()
  await expect(first.getByText('有效至 2027-03-15')).toBeVisible()

  const second = card('测试.example.com')
  await expect(second.getByText('解析不匹配', { exact: true })).toBeVisible()
  await expect(second.getByText('xn--fiqs8s.example.com')).toBeVisible()
  await expect(second.getByText('失败原因：acme: HTTP-01 challenge 验证超时')).toBeVisible()
  await expect(second.getByRole('button', { name: '申请证书' })).toBeDisabled()

  // DNS re-check turns mismatch into ok and unlocks certificate issuance.
  await second.getByRole('button', { name: '重新检查' }).click()
  await expect(second.getByText('已生效', { exact: true })).toBeVisible()
  await expect(second.getByRole('button', { name: '申请证书' })).toBeEnabled()

  // Add a Chinese domain through the Sheet.
  await page.getByRole('button', { name: '添加域名', exact: true }).first().click()
  const addDialog = page.getByRole('dialog')
  await addDialog.getByLabel('域名', { exact: true }).fill('面板.example.org')
  await addDialog.getByRole('checkbox', { name: '设为主域名' }).check()
  await addDialog.getByRole('button', { name: '确认添加' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  const added = card('面板.example.org')
  await expect(added).toBeVisible()
  await expect(added.getByText('xn--')).toBeVisible()
  await expect(added.getByText('主域名', { exact: true })).toBeVisible()
  await expect(first.getByText('主域名', { exact: true })).toHaveCount(0)

  // Set primary on another domain.
  await first.getByRole('button', { name: '设为主域名' }).click()
  await expect(first.getByText('主域名', { exact: true })).toBeVisible()
  await expect(added.getByText('主域名', { exact: true })).toHaveCount(0)

  // Issue automatic certificate after DNS check.
  await added.getByRole('button', { name: '重新检查' }).click()
  await added.getByRole('button', { name: '申请证书' }).click()
  await expect(added.getByText('有效至 2027-03-15')).toBeVisible()

  // Upload custom certificate: private key must be encrypted and never rendered back.
  await first.getByRole('button', { name: '上传证书' }).click()
  const uploadDialog = page.getByRole('dialog')
  await uploadDialog.getByRole('button', { name: '私钥安全说明' }).focus()
  await expect(page.getByRole('tooltip')).toContainText('加密')
  await page.keyboard.press('Escape')
  const keyField = uploadDialog.getByLabel('私钥 PEM', { exact: true })
  await expect(keyField).toHaveAttribute('autocomplete', 'off')
  await expect(keyField).toHaveAttribute('spellcheck', 'false')
  await uploadDialog.getByLabel('证书链 PEM', { exact: true }).fill(certPemText)
  await keyField.fill(keyPemText)
  await uploadDialog.getByRole('button', { name: '上传并应用' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(uploadedKey).toBe(keyPemText)
  await expect(first.getByText('证书来源：自有证书')).toBeVisible()
  await expect(first.getByText('有效至 2027-06-01')).toBeVisible()
  expect(await page.content()).not.toContain('SuperSecretPrivateKeyNeverEcho')

  // Toggle HTTPS settings and save via PUT.
  await page.getByLabel('HTTP 自动跳转 HTTPS', { exact: true }).check()
  await page.getByLabel('启用 HSTS', { exact: true }).check()
  await page.getByLabel('HSTS max-age（秒）', { exact: true }).fill('63072000')
  await page.getByRole('button', { name: '保存设置' }).click()
  await expect(page.getByRole('status')).toHaveText('HTTPS 与 ACME 设置已保存。')
  expect(putBody).toMatchObject({ forceHttps: true, hstsEnabled: true, hstsMaxAge: 63072000 })

  // Delete a domain with confirmation.
  await second.getByRole('button', { name: '删除', exact: true }).click()
  await second.getByRole('button', { name: '确认删除' }).click()
  await expect(card('测试.example.com')).toHaveCount(0)
  expect(deletedUrls.some(u => u.endsWith('/api/v1/admin/domains/d2'))).toBe(true)

  await checkLayout(page)
  await page.evaluate(() => { document.documentElement.dataset.theme = 'dark' })
  await checkColors(page)

  // RBAC: without site.manage the navigation link is hidden and API/page deny access.
  permissions = ['shop.use']
  const nonAdmin = await page.context().newPage()
  await nonAdmin.goto('/admin/domains')
  await expect(nonAdmin.getByRole('navigation', { name: '账号导航' }).getByRole('link', { name: '域名与证书' })).toHaveCount(0)
  await expect(nonAdmin.getByText('当前账号无权执行此操作。')).toBeVisible()
  await expect(nonAdmin.locator('.domain-card')).toHaveCount(0)
  await expect(nonAdmin.getByRole('button', { name: '添加域名', exact: true })).toBeDisabled()
  expect(await nonAdmin.evaluate(async () => (await fetch('/api/v1/admin/domains')).status)).toBe(403)
  await nonAdmin.close()
})

test('install wizard requires domain and retries ACME before review', async ({ page }) => {
  let attempts = 0
  await page.route('https://panel.example.test/healthz', route => route.fulfill({ json: { ok: true } }))
  await page.route('**/api/v1/install/**', async route => {
    const path = new URL(route.request().url()).pathname.slice('/api/v1/install/'.length)
    if (path === 'status') return route.fulfill({ json: { phase: 'checking', csrf: 'install-csrf' } })
    if (path === 'checks') {
      return route.fulfill({ json: { origin: 'http://127.0.0.1:4173', external: false, checks: [
        { id: 'database', title: '数据库', status: 'pass', reason: '可连接' },
      ] } })
    }
    if (path === 'database') return route.fulfill({ json: { databaseId: 'db-1' } })
    if (path === 'domain') {
      if (!attempts++) return route.fulfill({ status: 422, json: { error: 'acme_challenge' } })
      return route.fulfill({ json: { origin: 'https://panel.example.test' } })
    }
    if (path === 'admin-path') {
      const body = route.request().postDataJSON()
      return route.fulfill({ json: { adminPath: body.adminPath } })
    }
    if (path === 'site') {
      const body = route.request().postDataJSON()
      return route.fulfill({ json: { requestId: 'req-1', settings: { ...body, domain: body.domain || undefined } } })
    }
    return route.fulfill({ json: {} })
  })

  await page.goto('/install')
  await page.getByRole('button', { name: '配置数据库' }).click()
  await page.getByRole('button', { name: '验证并继续' }).click()
  const domainField = page.getByLabel('站点域名', { exact: true })
  await expect(domainField).toBeVisible()
  await expect(page.getByRole('button', { name: '检测并开启 HTTPS' })).toBeDisabled()
  await domainField.fill('安装.example.com')
  await page.getByRole('button', { name: '检测并开启 HTTPS' }).click()
  await expect(page.getByRole('alert')).toContainText('防火墙和云安全组')
  await page.getByRole('button', { name: '重新检测并签发' }).click()
  await page.getByRole('button', { name: '保存后台路径' }).click()
  await page.getByLabel('站点名称', { exact: true }).fill('域名安装站')
  await page.getByLabel('管理员邮箱', { exact: true }).fill('owner@example.com')
  await page.getByLabel('管理员密码', { exact: true }).fill('Password123!x')
  await page.getByLabel('确认密码', { exact: true }).fill('Password123!x')
  await page.getByRole('button', { name: '核对安装信息' }).click()
  await expect(page.getByText('安装.example.com', { exact: true })).toBeVisible()
  await expect(page.getByText('站点域名', { exact: true })).toBeVisible()
})
