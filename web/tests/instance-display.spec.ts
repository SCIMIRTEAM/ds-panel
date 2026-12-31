import { expect, test, type Page } from '@playwright/test'
import { mkdirSync, readFileSync } from 'node:fs'

test.use({ reducedMotion: 'reduce' })

const theme = JSON.parse(readFileSync('../extensions/samples/theme.json', 'utf8'))
const sid = '11111111-1111-4111-8111-111111111111'
const aid = '22222222-2222-4222-8222-222222222222'
const now = Date.now()
const iso = (ms: number) => new Date(now + ms).toISOString()

const powerOn = { status: 'on', task: '', des: '', label: '运行中', busy: false }
const baseService = {
  id: sid, serviceNo: 'SV20261231001', userId: '33333333-3333-4333-8333-333333333333',
  originOrderId: '44444444-4444-4444-8444-444444444444', productId: '55555555-5555-4555-8555-555555555555',
  accountId: aid, accountName: '演示上游 A', pluginId: 'mock', remoteId: 'vm-10240', name: '标准云计算 · 一区',
  cycle: 'month', options: { 区域: '一区', 线路: 'BGP' }, status: 'active', lastTrustedStatus: 'active',
  rawRemoteStatus: 'running', expiresAt: iso(24 * 86400_000 * 26), remoteRevision: 12,
  lastSyncAt: iso(-2 * 60_000), lastSyncResult: 'ok', version: 4, createdAt: iso(-20 * 86400_000),
  ip: '192.0.2.64', ips: ['192.0.2.64', '198.51.100.19'], username: 'root', password: 'DemoPass#2026',
  port: 22, os: 'Ubuntu 24.04 64位', cpu: 4, memoryMB: 8192, diskGB: 80, dataDiskGB: 100, bandwidthMbps: 50, ipCount: 2,
  power: powerOn, daysLeft: 26,
  actions: ['on', 'off', 'reboot', 'hard_off', 'hard_reboot', 'vnc', 'reinstall', 'crack_pass'],
  capabilities: { power: true, powerStatus: true, reinstall: true, password: true, vnc: true, monitor: true, os: true, logs: true, hostDetail: true },
  live: true,
}
const secondService = {
  ...baseService, id: '66666666-6666-4666-8666-666666666666', serviceNo: 'SV20261231002', name: '轻量应用 · 二区',
  status: 'active', ip: '192.0.2.88', ips: ['192.0.2.88'], cpu: 2, memoryMB: 2048, diskGB: 40, dataDiskGB: 0, bandwidthMbps: 10,
  ipCount: 1, power: { status: 'off', task: '', des: '', label: '已关机', busy: false }, lastSyncResult: 'failed', lastSyncError: 'sync_failed',
}
const upstreams = [
  {
    id: aid, name: '演示上游 A', pluginId: 'mock', status: 'enabled', syncMinutes: 15, version: 1, serviceCount: 2,
    lastSyncAt: iso(-3 * 60_000), nextSyncAt: iso(12 * 60_000), lastSyncStatus: 'ok', stockSyncedAt: iso(-3 * 60_000),
    capabilities: { power: true, reinstall: true, catalog: true, adapterVersion: 'mock/v1', cycles: ['month', 'quarter', 'year'], provision: true, renew: true, suspend: true, resume: true, terminate: true, syncStatus: true, idempotent: true, asyncQuery: true },
  },
  {
    id: '77777777-7777-4777-8777-777777777777', name: '备用上游 B', pluginId: 'generic-rest', status: 'enabled', syncMinutes: 30, version: 1, serviceCount: 0,
    lastSyncAt: iso(-25 * 60_000), nextSyncAt: iso(5 * 60_000), lastSyncStatus: 'failed', lastSyncError: 'catalog_failed',
  },
]

function monitorPoints(metric: string) {
  const unit = metric === 'cpu' || metric === 'memory' ? '%' : metric === 'disk' ? 'KB/s' : 'Mbps'
  const points = Array.from({ length: 60 }, (_, i) => {
    const base = 18 + 22 * Math.abs(Math.sin(i / 7 + metric.length))
    const v = metric === 'cpu' ? { cpu: base } : metric === 'memory' ? { memory: 42 + 8 * Math.sin(i / 10) } : metric === 'disk' ? { read: base * 8, write: base * 5 } : { in: base / 2, out: base / 4 }
    return { t: Math.floor(now / 1000) - (60 - i) * 60, v }
  })
  return { metric, unit, points }
}

const logItems = [
  { id: 'l1', kind: 'result', action: 'power', detail: '电源指令已执行', outcome: 'succeeded', createdAt: iso(-5 * 60_000), source: 'local' },
  { id: 'l2', kind: 'result', action: 'password', detail: '登录密码已重置', outcome: 'succeeded', createdAt: iso(-3600_000), source: 'local' },
  { id: 'u1', kind: 'upstream', action: '', detail: '上游平台健康检查通过', createdAt: iso(-7200_000), source: 'upstream' },
]

export async function mockDisplayRoutes(page: Page) {
  await page.route('**/api/v1/**', route => {
    const url = new URL(route.request().url())
    const path = url.pathname.slice('/api/v1/'.length)
    const method = route.request().method()
    const ok = (json: unknown) => route.fulfill({ json })
    if (path === 'auth/session') return ok({
      site: '演示面板', mode: 'demo', currency: 'CNY', timezone: 'Asia/Shanghai', csrf: 'test-csrf', demoTopUp: true, mockAllowed: true,
      account: { id: '33333333-3333-4333-8333-333333333333', name: '演示用户', email: 'demo@example.invalid', roles: ['owner'], permissions: ['service.use', 'shop.use', 'delivery.read', 'catalog.manage', 'service.manage', 'service.terminate', 'extensions.manage', 'users.read'], recent: true },
    })
    if (path === 'appearance' || path === 'admin/appearance') return ok({ slots: [], theme })
    if (path === 'products') return ok({
      catalog: {
        products: [
          {
            id: baseService.productId, name: '标准云计算', sku: 'CLOUD-STD', group: '通用计算', status: 'published', soldOut: false, purchaseLimit: 0,
            optionsSchema: { 区域: ['一区', '二区'], 系统: ['Ubuntu 24.04', 'Debian 12'] },
            specs: { cpu: 4, memoryMB: 8192, diskGB: 80, bandwidthMbps: 50, ipCount: 2, region: '一区' },
            prices: [
              { cycle: 'month', amountMinor: '6800', renewMinor: '6800', currency: 'CNY', revision: 1, validFrom: iso(-1) },
              { cycle: 'quarter', amountMinor: '18800', renewMinor: '18800', currency: 'CNY', revision: 1, validFrom: iso(-1) },
              { cycle: 'year', amountMinor: '68000', renewMinor: '68000', currency: 'CNY', revision: 1, validFrom: iso(-1) },
            ],
          },
          {
            id: '88888888-8888-4888-8888-888888888888', name: '高性能存储型', sku: 'DISK-PRO', group: '存储计算', status: 'published', soldOut: true, purchaseLimit: 2,
            optionsSchema: {}, specs: { cpu: 8, memoryMB: 16384, diskGB: 500, bandwidthMbps: 100, ipCount: 1, region: '二区' },
            prices: [{ cycle: 'month', amountMinor: '23800', renewMinor: '23800', currency: 'CNY', revision: 1, validFrom: iso(-1) }],
          },
        ],
      },
    })
    if (path === 'services' && method === 'GET') return ok({ services: [baseService, secondService] })
    if (path === `services/${sid}`) return ok({ ...baseService, service: baseService })
    if (path === `services/${secondService.id}`) return ok({ ...secondService, service: secondService })
    if (path === `services/${sid}/logs` || path.endsWith('/logs')) return ok({ items: logItems })
    if (path.endsWith('/monitor')) return ok(monitorPoints(url.searchParams.get('metric') || 'cpu'))
    if (path.endsWith('/status')) return ok({ power: powerOn, powerStatus: 'on' })
    if (path.endsWith('/power')) return ok({ ok: true, result: { outcome: 'succeeded' }, operation: { id: 'op-p', action: 'power', state: 'succeeded', errorCode: '', safeMessage: '已执行', attempts: 1 } })
    if (path.endsWith('/os')) return ok({ items: [{ id: 'ubuntu-24.04', name: 'Ubuntu 24.04 64位' }, { id: 'debian-12', name: 'Debian 12 64位' }] })
    if (path.endsWith('/vnc')) return ok({ mode: 'page', url: 'https://console.example.invalid/session/demo', password: 'console-demo' })
    if (path.endsWith('/password') || path.endsWith('/reinstall')) return ok({ ok: true, result: { outcome: 'succeeded' }, operation: { id: 'op-x', action: 'password', state: 'succeeded', errorCode: '', safeMessage: '已完成', attempts: 1 } })
    if (path === 'services/sync') return ok({ queued: true, synced: true })
    if (path === 'admin/services') return ok({ services: [baseService, secondService] })
    if (path === `admin/services/${sid}`) return ok({ ...baseService, service: baseService })
    if (path.startsWith('admin/services/') && path.endsWith('/power')) return ok({ ok: true, result: { outcome: 'succeeded' } })
    if (path === 'admin/operations') return ok({ operations: [] })
    if (path === 'admin/upstreams') return ok({ upstreams, mockAllowed: true, endpoints: [], plugins: [], canManageEndpoints: true })
    if (path === 'admin/upstreams/sync') return ok({ ok: true })
    return ok({})
  })
}

for (const vp of [{ name: '桌面', width: 1440, height: 1050 }, { name: '手机', width: 390, height: 844 }]) {
  test(`实例详情在${vp.name}视口显示配置、操作与监控图`, async ({ page }) => {
    await page.setViewportSize({ width: vp.width, height: vp.height })
    await mockDisplayRoutes(page)
    await page.goto('/services/' + sid)

    await expect(page.getByRole('heading', { name: '实例详情', exact: true }).first()).toBeVisible()
    for (const label of ['CPU', '内存', '系统盘', '数据盘', '带宽', 'IP 数量', '系统']) {
      await expect(page.locator('.spec-tile dt').filter({ hasText: new RegExp('^' + label + '$') })).toBeVisible()
    }
    await expect(page.getByText('192.0.2.64').first()).toBeVisible()
    await expect(page.locator('.pw-value')).toHaveText('••••••••')
    await page.getByRole('button', { name: '显示密码', exact: true }).click()
    await expect(page.locator('.pw-value')).toHaveText('DemoPass#2026')
    await page.getByRole('button', { name: '隐藏密码', exact: true }).click()

    await expect(page.locator('[data-power-action="on"]')).toBeVisible()
    await expect(page.locator('[data-power-action="off"]')).toBeVisible()
    await expect(page.locator('[data-power-action="reboot"]')).toBeVisible()
    await page.getByRole('button', { name: '更多', exact: true }).click()
    for (const label of ['强制关机', '强制重启', '重装系统', '重置密码', 'VNC 控制台']) {
      await expect(page.getByRole('menuitem', { name: new RegExp(label) })).toBeVisible()
    }
    await page.getByRole('menuitem', { name: /重装系统/ }).click()
    const reinstallDialog = page.getByRole('dialog')
    await expect(reinstallDialog.getByLabel('系统镜像')).toBeVisible()
    await reinstallDialog.getByRole('button', { name: '取消', exact: true }).click()

    await expect(page.locator('.metric-box')).toHaveCount(4)
    await expect(page.locator('.metric-box svg.chart-svg')).toHaveCount(4)
    await expect(page.locator('.metric-box polyline').first()).toBeVisible()
    await page.getByRole('radio', { name: '24小时', exact: true }).check()
    await expect(page.getByRole('radio', { name: '24小时', exact: true })).toBeChecked()
    await expect(page.locator('.log-row').first()).toBeVisible()

    const checks = await page.evaluate(() => {
      let red = false
      for (const node of document.querySelectorAll('*')) {
        const s = getComputedStyle(node)
        if (/^rgba?\(255, 81, 75[,)]/.test(s.color + ' ' + s.backgroundColor)) red = true
      }
      const text = document.body.innerText
      const banned = ['折云', '失控云', '魔方云节点', '007IDC', 'zero7', 'xuanmeng', 'DeepSky']
      return { overflow: document.documentElement.scrollWidth > innerWidth, red, banned: banned.filter(w => text.includes(w)) }
    })
    expect(checks).toEqual({ overflow: false, red: false, banned: [] })
  })
}

test('商城展示规格、各周期价格与售罄状态', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await mockDisplayRoutes(page)
  await page.goto('/shop')
  await expect(page.locator('.product').first()).toBeVisible()
  await expect(page.getByText('现货可购').first()).toBeVisible()
  await expect(page.getByText('已售罄', { exact: true }).first()).toBeVisible()
  await expect(page.locator('.cycle-plan')).toHaveCount(4)
  await expect(page.locator('.product').first().getByRole('button', { name: '选择配置' })).toBeEnabled()
  await expect(page.locator('.product').nth(1).getByRole('button', { name: '售罄' })).toBeDisabled()
})

test('管理端实例页展示上游、电源、IP 和同步状态', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await mockDisplayRoutes(page)
  await page.goto('/admin/services')
  await expect(page.getByText('上游同步状态')).toBeVisible()
  await expect(page.getByText('IP 192.0.2.64')).toBeVisible()
  await expect(page.getByText('电源 · 运行中').first()).toBeVisible()
  await expect(page.getByText('商品与库存同步失败')).toBeVisible()
  await page.getByRole('button', { name: '管理实例', exact: true }).first().click()
  await expect(page.getByRole('dialog')).toContainText('IP：192.0.2.64')
})

test('生成展示截图', async ({ page }) => {
  test.skip(!process.env.DS_CAPTURE_SHOTS, '仅在指定时生成截图')
  const dir = '/workspace/ds-panel-display-shots'
  mkdirSync(dir, { recursive: true })
  await page.emulateMedia({ colorScheme: 'light' })
  await mockDisplayRoutes(page)

  await page.setViewportSize({ width: 1440, height: 1100 })
  await page.goto('/services/' + sid)
  await expect(page.locator('.metric-box polyline').nth(3)).toBeVisible()
  await page.screenshot({ path: `${dir}/service-detail-desktop.png`, fullPage: true })

  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/services/' + sid)
  await expect(page.locator('.metric-box polyline').nth(3)).toBeVisible()
  await page.screenshot({ path: `${dir}/service-detail-mobile.png`, fullPage: true })

  await page.setViewportSize({ width: 1440, height: 1050 })
  await page.goto('/shop')
  await expect(page.locator('.cycle-plan').first()).toBeVisible()
  await page.screenshot({ path: `${dir}/shop.png`, fullPage: true })

  await page.goto('/admin/services')
  await expect(page.getByText('上游同步状态')).toBeVisible()
  await page.screenshot({ path: `${dir}/admin-services.png`, fullPage: true })
})
