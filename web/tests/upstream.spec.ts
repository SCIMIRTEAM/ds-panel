import { bindDomain, finishInstallToLogin, fixtureBuild, fixtureServe } from './install-domain'
import { createServer } from 'node:http'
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
  root = mkdtempSync(join(tmpdir(), 'ds-panel-upstream-'))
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
  if (mode === 'demo') db.DS_DEMO_TOPUP = 'true'

  const cwd = mkdtempSync(join(root, 'site-'))
  let logs = ''
  const child = spawn(binary, fixtureServe(), { cwd, env: { ...baseEnv, ...db } })
  child.stdout.on('data', data => { logs += data })
  child.stderr.on('data', data => { logs += data })
  await expect.poll(() => logs.includes('HTTP listening on'), { timeout: 20_000 }).toBe(true)
  const origin = 'http://' + logs.match(/127\.0\.0\.1:\d+/)![0]
  const code = execFileSync(binary, ['init'], { cwd, env: baseEnv, encoding: 'utf8' }).trim()

  return {
    origin, code,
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
      await field('站点名称').fill(mode === 'demo' ? '演示面板' : '正式面板')
      if (mode === 'production') await field('正式').check()
      await field('管理员邮箱').fill(email)
      await field('管理员密码').fill(password)
      await field('确认密码').fill(password)
      await button('核对安装信息').click()
      await button('确认并安装').click()
      await finishInstallToLogin(page)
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

test('production · blocks mock upstream adapter in UI and API across both themes', async ({ page }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(90_000)
  const app = await bootSite('production')
  try {
    await page.emulateMedia({ colorScheme: 'light' })
    await app.install(page)
    await page.goto(app.origin + '/admin/upstreams')
    await expect(page.getByRole('heading', { name: '上游账号管理' })).toBeVisible()
    await expect(page.getByText('正式环境')).toBeVisible()
    await expect(page.getByRole('alert')).toContainText('正式站禁用模拟适配器')
    await checkLayout(page)

    await page.getByRole('button', { name: '新增账号' }).click()
    const options = await page.getByRole('dialog').locator('select').first().locator('option').allInnerTexts()
    expect(options.some(t => t.includes('模拟适配器'))).toBe(false)
    await checkLayout(page)
    await page.getByRole('button', { name: '关闭弹层' }).click()

    // Direct API attempt to enable mock in production must return 403 mock_forbidden.
    const status = await page.evaluate(async () => {
      const s = await (await fetch('/api/v1/auth/session')).json()
      const res = await fetch('/api/v1/admin/upstreams', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf },
        body: JSON.stringify({ name: 'bad-mock', pluginId: 'mock', status: 'enabled' }),
      })
      return { status: res.status, body: await res.json() }
    })
    expect(status.status).toBe(403)
    expect(status.body.error).toBe('mock_forbidden')

    await page.getByLabel('深色', { exact: true }).check()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
    await checkLayout(page)
  } finally {
    await app.stop()
  }
})

test('demo · upstream lifecycle, disconnect recovery, risk suspend, termination and manual retry', async ({ page, browser }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, 'Requires a disposable loopback PostgreSQL cluster')
  test.setTimeout(120_000)
  const app = await bootSite('demo')
  try {
    await page.emulateMedia({ colorScheme: 'light' })
    const { password: ownerPassword } = await app.install(page)
    const adminBtn = (name: string) => page.getByRole('button', { name, exact: true })
    const adminField = (label: string) => page.getByLabel(label, { exact: true })

    // 1. Configure Mock upstream in disconnect mode to verify real recovery in browser.
    await page.goto(app.origin + '/admin/upstreams')
    await expect(page.getByText('演示环境')).toBeVisible()
    await adminBtn('新增账号').click()
    await adminField('账号名称').fill('本地演练上游')
    await page.getByRole('dialog').getByLabel('适配器类型').selectOption('mock')
    await adminBtn('保存配置').click()
    await expect(page.getByText('模拟适配器')).toBeVisible()

    await adminBtn('配置演练').click()
    await page.getByRole('dialog').getByLabel('演练模式').selectOption('disconnect')
    await adminBtn('保存配置').click()
    await expect(page.getByText('已受理但断连')).toBeVisible()
    await checkLayout(page)

    // Verify /home reflects configured upstream.
    await page.goto(app.origin + '/home')
    await expect(page.getByText('上游已配置')).toBeVisible()

    // 2. Publish product mapped to the Mock account.
    await page.goto(app.origin + '/admin/products')
    await adminBtn('新增商品').click()
    await adminField('商品名称').fill('云主机演练版')
    await adminField('商品编码 SKU').fill('DEMO-VM-1')
    await adminBtn('保存').click()
    await adminBtn('追加价格').click()
    await adminField('新购金额').fill('2000')
    await adminField('续费金额').fill('2500')
    await adminBtn('保存').click()
    await adminBtn('追加映射').click()
    await adminField('远端 SKU').fill('MOCK-STD')
    await adminBtn('保存').click()
    await adminBtn('上架').click()
    await adminBtn('确认上架').click()
    await expect(page.getByText('已上架', { exact: true })).toBeVisible()

    // 3. Open registration and register a buyer in a second browser context.
    await page.getByRole('link', { name: '管理后台' }).click()
    await adminField('当前账号密码').fill(ownerPassword)
    await adminBtn('验证身份').click()
    await adminBtn('开启注册').click()
    await adminBtn('确认操作').click()
    await expect(page.getByRole('button', { name: '关闭注册' })).toBeVisible()

    const ctx = await browser.newContext({ colorScheme: 'dark', reducedMotion: 'reduce' })
    try {
      const user = await ctx.newPage()
      const userField = (label: string) => user.getByLabel(label, { exact: true })
      const userBtn = (name: string) => user.getByRole('button', { name, exact: true })
      const buyerEmail = 'clouduser@example.invalid'
      const buyerPassword = randomBytes(18).toString('base64url') + '1aZ!'

      await user.goto(app.origin + '/register')
      await userField('邮箱').fill(buyerEmail)
      await userField('密码').fill(buyerPassword)
      await userField('确认密码').fill(buyerPassword)
      await userBtn('创建账号').click()
      await expect(user.getByRole('status')).toContainText('注册请求已处理')
      await user.getByRole('link', { name: '返回登录' }).click()
      await userField('邮箱').fill(buyerEmail)
      await userField('密码').fill(buyerPassword)
      await userBtn('登录').click()
      await expect(user).toHaveURL(app.origin + '/home')

      // Fund wallet via demo top-up.
      await user.getByRole('link', { name: '我的钱包' }).click()
      await userBtn('演示充值').click()
      await user.getByLabel('充值金额（CNY）').fill('200.00')
      await userBtn('确认充值').click()
      await expect(user.locator('.paper .kpi')).toHaveText('¥ 200.00')

      // Buy product and pay with wallet balance.
      await user.getByRole('link', { name: '商城' }).click()
      await userBtn('选择配置').click()
      await userBtn('获取报价').click()
      await userBtn('确认下单').click()
      await expect(user).toHaveURL(app.origin + '/orders')
      await userBtn('余额支付').click()
      await userBtn('确认余额支付').click()
      await expect(user.getByText('余额支付成功')).toBeVisible()

      // Switch to /services and wait for disconnect -> backoff lookup -> active recovery!
      await user.getByRole('link', { name: '我的服务器' }).click()
      await expect(async () => {
        await userBtn('刷新列表').click()
        await expect(user.locator('.badge').filter({ hasText: '运行中' }).first()).toBeVisible({ timeout: 1500 })
      }).toPass({ timeout: 25_000 })
      await checkLayout(user)

      // Switch Mock to immediate for rapid suspend/resume/renew interaction.
      await page.getByRole('link', { name: '上游账号' }).click()
      await adminBtn('配置演练').click()
      await page.getByRole('dialog').getByLabel('演练模式').selectOption('immediate')
      await adminBtn('保存配置').click()

      // User manual refresh, renew, and check detail sheet.
      await userBtn('查看详情').click()
      const dialog = user.getByRole('dialog')
      const serviceNo = (await dialog.locator('.mono').first().innerText()).trim()
      // A completed sync advances the optimistic version used for renewal.
      const readVersion = () => user.evaluate(async () => {
        const result = await (await fetch('/api/v1/services')).json()
        return result.services[0].version as number
      })
      const beforeSync = await readVersion()
      await userBtn('手动刷新').click()
      await expect(user.getByText('已加入同步队列')).toBeVisible()
      await expect.poll(readVersion, { timeout: 15_000 }).toBeGreaterThan(beforeSync)
      await userBtn('关闭弹层').click()
      await userBtn('查看详情').click()
      await userBtn('续费').click()
      await userBtn('创建续费订单').click()
      await userBtn('确认余额支付').click()
      await expect(user.getByText('续费订单已支付')).toBeVisible()
      await user.getByLabel('浅色', { exact: true }).check()
      await checkLayout(user)

      // Wait for renewal operation to complete (revision advances to r2), then admin suspends with risk_control.
      await page.getByRole('link', { name: '实例与处置' }).click()
      await expect(async () => {
        await adminBtn('刷新').click()
        await expect(page.getByText('修订 2')).toBeVisible({ timeout: 1500 })
      }).toPass({ timeout: 15_000 })
      await checkLayout(page)
      await adminBtn('管理实例').click()
      await adminBtn('暂停实例').click()
      await page.getByRole('dialog').getByLabel('暂停原因').selectOption('risk_control')
      await adminBtn('确认暂停').click()
      await expect(page.getByText('暂停操作已入队')).toBeVisible()
      await expect(async () => {
        await userBtn('刷新列表').click()
        await expect(user.getByText('风控暂停')).toBeVisible({ timeout: 1500 })
      }).toPass({ timeout: 15_000 })

      await userBtn('查看详情').click()
      await expect(user.getByRole('dialog')).toContainText('风控暂停，续费无法解封，请联系管理员。')
      await expect(user.getByRole('dialog').getByRole('button', { name: '恢复' })).toHaveCount(0)

      // User requests termination with reauth + double confirmation.
      await userBtn('申请终止').click()
      await user.getByRole('dialog').getByLabel('输入「' + serviceNo + '」确认目标').fill(serviceNo)
      await user.getByRole('dialog').getByLabel('当前账号密码', { exact: true }).fill(buyerPassword)
      await userBtn('验证身份').click()
      await userBtn('确认提交终止申请').click()
      await expect(user.locator('.badge').filter({ hasText: '终止中' }).first()).toBeVisible()

      // Admin executes termination (with out_of_order mode enabled first).
      await page.getByRole('link', { name: '上游账号' }).first().click()
      await adminBtn('配置演练').click()
      await page.getByRole('dialog').getByLabel('演练模式').selectOption('out_of_order')
      await adminBtn('保存配置').click()

      await page.getByRole('link', { name: '实例与处置' }).first().click()
      await adminBtn('管理实例').click()
      await adminBtn('执行终止').click()
      await page.getByRole('dialog').getByLabel('输入「' + serviceNo + '」确认目标').fill(serviceNo)
      await adminBtn('确认执行终止').click()
      await expect(async () => {
        await adminBtn('刷新').click()
        await expect(page.locator('.badge').filter({ hasText: '已终止' }).first()).toBeVisible({ timeout: 1500 })
      }).toPass({ timeout: 15_000 })

      // Quota-exceeded provision -> Manual intervention tab -> restore quota -> manual retry!
      await page.getByRole('link', { name: '上游账号' }).first().click()
      await adminBtn('配置演练').click()
      await page.getByRole('dialog').getByLabel('演练模式').selectOption('quota_exceeded')
      await adminBtn('保存配置').click()

      await user.getByRole('link', { name: '商城' }).first().click()
      await userBtn('选择配置').click()
      await userBtn('获取报价').click()
      await userBtn('确认下单').click()
      await userBtn('余额支付').click()
      await userBtn('确认余额支付').click()

      await page.getByRole('link', { name: '实例与处置' }).first().click()
      await page.getByRole('radio', { name: /人工处置/ }).check()
      await expect(async () => {
        await adminBtn('刷新').click()
        await expect(page.locator('[data-error-code=quota_exceeded]')).toHaveText('额度不足', { timeout: 1500 })
      }).toPass({ timeout: 15_000 })
      await checkLayout(page)

      // Restore quota to immediate, then run manual retry on the manual intervention page.
      await page.getByRole('link', { name: '上游账号' }).first().click()
      await adminBtn('配置演练').click()
      await page.getByRole('dialog').getByLabel('演练模式').selectOption('immediate')
      await adminBtn('保存配置').click()

      await page.getByRole('link', { name: '实例与处置' }).first().click()
      await page.getByRole('radio', { name: /人工处置/ }).check()
      await adminBtn('人工处置').click()
      await page.getByRole('dialog').getByLabel('处置动作').selectOption('retry')
      await adminField('处置原因').fill('上游额度已补充')
      await adminField('核实证据').fill('已核对上游日志确认未执行')
      await adminBtn('提交处置').click()
      await expect(page.getByText('按原操作键重新入队')).toBeVisible()

      await expect(async () => {
        await user.getByRole('link', { name: '我的服务器' }).click()
        await userBtn('刷新列表').click()
        await expect(user.locator('.badge').filter({ hasText: '运行中' }).first()).toBeVisible({ timeout: 1500 })
      }).toPass({ timeout: 15_000 })

      // Check dark theme on admin pages as well.
      await page.getByLabel('深色', { exact: true }).check()
      await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
      await checkLayout(page)
    } finally {
      await ctx.close()
    }
  } finally {
    await app.stop()
  }
})

test('上游目录 · 筛选、批量定价、复核、去重与库存同步', async ({ page }) => {
  test.skip(!process.env.DS_TEST_PG_DSN, '需要本地测试数据库')
  test.setTimeout(120_000)
  const app = await bootSite('demo')
  try {
    const { password } = await app.install(page)
    const click = (name: string) => page.getByRole('button', { name, exact: true }).click()
    const dialog = page.getByRole('dialog')
    await page.goto(app.origin + '/admin/upstreams')
    await click('新增账号')
    await dialog.getByLabel('账号名称').fill('测试目录')
    await dialog.getByLabel('适配器类型').selectOption('mock')
    await click('保存配置')
    await click('拉取商品')
    await expect(dialog.getByText('售罄')).toBeVisible()
    await expect(dialog.getByText('库存不限')).toBeVisible()
    await expect(dialog.getByText(/上次拉取/)).toBeVisible()
    await checkLayout(page)
    await click('关闭弹层')
    await page.getByRole('link', { name: '商品管理' }).click()
    await click('从上游导入')
    await dialog.getByLabel('上游分组').selectOption('通用型')
    await expect(dialog.locator('article')).toHaveCount(2)
    await dialog.getByLabel('搜索商品').fill('精简系统')
    await expect(dialog.locator('article')).toHaveCount(1)
    await dialog.getByLabel('选择当前结果').check()
    await dialog.getByLabel('加价比例').fill('12.5')
    await expect(dialog.getByLabel('月付售价')).toHaveValue('11.25')
    await dialog.getByLabel('统一加价').selectOption('fixed')
    await dialog.getByLabel('加价金额').fill('2')
    await expect(dialog.getByLabel('季付售价')).toHaveValue('30.00')
    await dialog.getByLabel('月付售价').fill('12.34')
    await dialog.getByLabel('本地分组').fill('新分组')
    await expect(dialog.getByLabel('新商品状态')).toHaveValue('draft')
    if (await dialog.getByLabel('当前账号密码', { exact: true }).isVisible()) {
      await dialog.getByLabel('当前账号密码', { exact: true }).fill(password)
      await click('验证身份')
    }
    await click('一键导入')
    await expect(page.getByText(/导入完成，新增 1 件/)).toBeVisible()
    await expect(page.getByText('新分组')).toBeVisible()
    await page.getByText('价格修订（3）').click()
    await expect(page.getByText('¥ 12.34')).toHaveCount(2)
    await click('从上游导入')
    await expect(dialog.getByText('已导入')).toBeVisible()
    const existing = dialog.getByRole('checkbox', { name: '轻量计算' })
    await expect(existing).toBeDisabled()
    await dialog.getByLabel('选择当前结果').check()
    await expect(existing).not.toBeChecked()
    await dialog.getByLabel('选择当前结果').uncheck()
    await dialog.getByLabel('更新价格/资料').check()
    await existing.check()
    await dialog.getByLabel('新商品状态').selectOption('published')
    await click('一键导入')
    await expect(page.getByText(/新增 0 件，更新 1 件/)).toBeVisible()
    await expect(page.getByText('草稿', { exact: true })).toBeVisible()
    await click('拉取商品')
    await dialog.getByRole('button', { name: '立即同步' }).click()
    await expect(dialog.getByText('最近同步（1）')).toBeVisible()
    await dialog.getByText('最近同步（1）').click()
    await expect(dialog.getByText(/检查 1 件/)).toBeVisible()
    await click('重新拉取')
    await expect(dialog.getByRole('button', { name: '重新拉取' })).toBeEnabled()
    await dialog.getByRole('checkbox', { name: '大容量存储' }).check()
    await dialog.getByLabel('新商品状态').selectOption('published')
    await click('一键导入')
    await expect(page.getByText('已上架', { exact: true })).toBeVisible()
    await expect(page.getByText('售罄', { exact: true })).toBeVisible()
    await click('新增账号')
    await dialog.getByLabel('账号名称').fill('占位测试')
    await click('保存')
    await click('从上游导入')
    await dialog.getByLabel('上游账号').selectOption({ label: '占位测试' })
    await expect(dialog.getByText('该上游未提供商品目录接口')).toBeVisible()
  } finally {
    await app.stop()
  }
})

test('魔方账号切换、凭据保留和目录拉取', async ({ page }) => {
  page.setDefaultTimeout(8_000)
  test.skip(!process.env.DS_TEST_PG_DSN, '需要本地测试数据库')
  test.setTimeout(120_000)
  const app = await bootSite('demo')
  const secret = randomBytes(16).toString('hex')
  const token = randomBytes(16).toString('hex')
  const opPass = randomBytes(16).toString('hex')
  let refundSubmitted = false
  let payGateway = ''
  const server = createServer((req, res) => {
    const path = req.url?.split('?')[0]
    let raw = ''
    req.on('data', chunk => { raw += chunk })
    req.on('end', () => {
      const body = raw ? JSON.parse(raw) : {}
      const send = (data: unknown) => res.end(JSON.stringify({ status: 200, data }))
      switch (path) {
        case '/zjmf_api_login':
        case '/api/v1/auth':
          return send({ jwt: token })
        case '/cart/all':
          return send({ products: [{ id: 1, name: '示例分组', products: [] }] })
        case '/cart/index':
          return send({ products: [{ id: 2, name: '财务商品', monthly: '1.23' }] })
        case '/console/v1/product/group/first':
          return send({ list: [] })
        case '/console/v1/product':
          return send({ list: [{ id: 3, name: '云端商品', monthly: '1.23' }] })
        case '/console/v1/product/settle':
          return send({ order_id: 41, status: 'Unpaid' })
        case '/console/v1/pay':
          payGateway = String(body.gateway ?? '')
          return res.end(JSON.stringify({ status: 'success', code: 'Paid' }))
        case '/console/v1/order/41':
          return send({ order: { id: 41, status: 'Paid', items: [{ host_id: 91 }] } })
        case '/console/v1/host/91':
          return send({ host: { id: 91, status: 'Active', due_time: 2000000000 } })
        case '/console/v1/refund/host/91/refund':
          return send({ refund_record: refundSubmitted ? { status: 'Pending' } : null })
        case '/console/v1/refund':
          refundSubmitted = body.host_id === 91 && body.type === 'Immediate' && body.security_verify_method === 'operate_password' && body.security_verify_value === opPass
          return send({ id: 501 })
        default:
          res.writeHead(404)
          res.end()
      }
    })
  })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  try {
    const { password } = await app.install(page)
    const dialog = page.getByRole('dialog')
    const click = (name: string) => page.getByRole('button', { name, exact: true }).click()
    const field = (name: string) => dialog.getByLabel(name, { exact: true })
    await page.goto(app.origin + '/admin/upstreams')
    await click('新增端点')
    await field('端点标识').fill('member')
    await field('端点名称').fill('会员接口')
    const addr = server.address()
    if (!addr || typeof addr === 'string') throw new Error('测试端点未启动')
    await field('基础地址').fill('http://127.0.0.1:' + addr.port)
    await dialog.getByRole('checkbox').check()
    await field('当前账号密码').fill(password)
    await click('验证身份')
    await expect(dialog.getByText('已验证身份')).toBeVisible()
    await click('保存配置')
    await expect(page.getByText('授权出站端点已保存')).toBeVisible()
    await click('新增账号')
    await field('账号名称').fill('演示账号')
    await dialog.getByLabel('适配器类型').selectOption('generic-rest')
    await click('认证与转发说明')
    await expect(page.getByText(/上游需实现本面板的标准接口/)).toBeVisible()
    await field('认证凭据').fill(secret)
    await click('保存配置')
    await click('拉取商品')
    await expect(dialog.getByText('该上游未提供商品目录接口')).toBeVisible()
    await click('关闭弹层')
    for (const finance of [true, false]) {
      await click('编辑账号')
      await dialog.getByLabel('适配器类型').selectOption({ label: finance ? '魔方财务' : '魔方 V10' })
      await expect(dialog.getByLabel('已授权出站端点')).toHaveValue('member')
      await expect(field('请求超时（秒）')).toHaveValue('15')
      await expect(field(finance ? '接口密钥' : '接口令牌')).toHaveValue('')
      if (finance) {
        await field('接口账号').fill('演示会员')
        await expect(dialog.getByLabel('接口模式')).toHaveValue('auto')
      } else {
        await expect(field('会员账号')).toHaveValue('演示会员')
        await expect(field('支付网关')).toHaveValue('')
        await expect(field('支付网关')).toHaveAttribute('placeholder', '默认余额')
        await field('支付网关').fill('bad gateway')
        expect(await field('支付网关').evaluate((e: HTMLInputElement) => e.validity.patternMismatch)).toBe(true)
        await field('支付网关').fill('demo_credit-2')
        await field('操作密码').fill(opPass)
      }
      await checkLayout(page)
      await click('保存配置')
      await expect(page.locator('.upstream-card').getByText(finance ? '魔方财务' : '魔方 V10', { exact: true })).toBeVisible()
      if (finance) {
        await expect(page.locator('.upstream-card').getByText('不支持删除', { exact: true })).toBeVisible()
      }
      await click('拉取商品')
      await expect(dialog.getByRole('checkbox', { name: finance ? '财务商品' : '云端商品' })).toBeVisible()
      expect(await page.content()).not.toContain(secret)
      expect(await page.content()).not.toContain(token)
      await click('关闭弹层')
    }
    await expect(page.getByText('申请停用', { exact: true })).toBeVisible()
    await click('编辑账号')
    await expect(field('支付网关')).toHaveValue('demo_credit-2')
    await expect(field('操作密码')).toHaveValue('')
    await click('关闭弹层')
    await click('新增账号')
    await dialog.getByLabel('适配器类型').selectOption('mofang-v10')
    await expect(field('支付网关')).toHaveValue('')
    await expect(field('支付网关')).toHaveAttribute('placeholder', '默认余额')
    await click('支付网关说明')
    await expect(page.getByText(/留空默认使用余额（credit）/)).toBeVisible()
    await click('关闭弹层')

    // End-to-end V10 provision + admin termination request flow.
    await page.evaluate(async () => {
      const s = await (await fetch('/api/v1/auth/session')).json()
      const post = async (url: string, body: unknown, key?: string) => {
        const headers: Record<string, string> = { 'Content-Type': 'application/json', 'X-CSRF-Token': s.csrf }
        if (key) headers['Idempotency-Key'] = key
        const r = await fetch('/api/v1/' + url, { method: 'POST', headers, body: JSON.stringify(body) })
        if (!r.ok) throw new Error(url + ':' + r.status)
        return r.json()
      }
      const up = (await (await fetch('/api/v1/admin/upstreams')).json()).upstreams[0]
      const dir = (await (await fetch('/api/v1/admin/catalog?accountId=' + up.id)).json()).directory
      await post('admin/catalog/import', { accountId: up.id, revision: dir.revision, status: 'published', items: [{ remoteSku: '3', prices: { month: '123' } }] })
      const prod = (await (await fetch('/api/v1/products')).json()).catalog.products[0]
      await post('me/wallet/topup', { amountMinor: '5000' }, 'mf-topup')
      const q = (await post('quotes', { productId: prod.id, cycle: 'month', options: {} })).quote
      const o = (await post('orders', { quoteId: q.id }, 'mf-order')).order
      await post('orders/balance', { id: o.id, version: o.version }, 'mf-pay')
    })

    await page.goto(app.origin + '/admin/services')
    await expect.poll(async () => {
      await click('刷新')
      return page.locator('tbody tr').first().innerText().catch(() => '')
    }, { timeout: 25_000 }).toContain('远端 91')
    expect(payGateway).toBe('demo_credit-2')

    const serviceNo = (await page.locator('tbody tr .id-line').first().innerText()).trim()
    await click('管理实例')
    await click('申请停用')
    await expect(dialog.getByText('仅向上游申请停用。确认终止后更新本站状态，不自动退款。')).toBeVisible()
    await checkLayout(page)
    await field('输入「' + serviceNo + '」确认目标').fill(serviceNo)
    await click('确认申请停用')
    await expect(page.getByText('停用申请已入队，等待上游确认。')).toBeVisible()
    await expect.poll(async () => {
      await click('刷新')
      return page.locator('tbody tr').first().innerText().catch(() => '')
    }, { timeout: 20_000 }).toContain('运行中')
    expect(refundSubmitted).toBe(false)
    await expect(page.locator('tbody tr').first()).not.toContainText('已终止')
  } finally {
    server.close()
    await app.stop()
  }
})
