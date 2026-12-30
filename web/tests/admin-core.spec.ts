import { expect, test } from '@playwright/test'
import { readFileSync } from 'node:fs'

test.use({ reducedMotion: 'reduce' })

const timestamp = '2026-01-12T08:30:00Z'
const ticket = {
  id: '1', ticketNo: 'T-001', subject: '实例网络延迟排查', state: 'open', category: 'technical',
  priority: 'high', userName: '用户', userEmail: 'user@example.invalid', lastMessageAt: timestamp, messages: [],
}
const responses: Record<string, unknown> = {
  'admin/overview': { overview: {
    mode: 'demo', currency: 'CNY', unpaidOrders: 2, pendingDeliveries: 1, suspenseBalanceMinor: '1250',
    anomalyPayments: 1, manualRefunds: 0, backlogJobs: 2, reviewOutbox: 1, pendingOperations: 1,
    manualOperations: 1, activeServices: 3, unknownServices: 0, openTickets: 2, unassignedTickets: 1,
    totalOpenTickets: 3, activeAnnouncements: 1, publicAnnouncements: 1, scheduledAnnouncements: 0,
  } },
  'admin/users': { users: [{
    id: '2', email: 'user@example.invalid', name: '用户', roles: ['user'], status: 'active', created: timestamp,
  }] },
  'admin/ledger': { overview: {
    walletsMinor: '10000', salesMinor: '5000', clearingMinor: '0', suspenseMinor: '0', postings: 10,
    runs: [{ id: '1', requestId: 'req-1', checkedAt: timestamp, differences: [] }],
  } },
  'admin/jobs': { jobs: [] },
  'admin/ledger/reconcile': { report: { differences: [] } },
  'admin/payments': { payments: [{
    id: '1', orderNo: 'O-001', channelName: '演示收银台', orderPayState: 'paid', attemptNo: 1,
    amountMinor: '5000', currency: 'CNY', state: 'succeeded', createdAt: timestamp, attemptRef: 'A-001',
  }], events: [], channels: [], refunds: [], canManageChannels: true },
  'admin/tickets': { tickets: [ticket], ticket, staff: [] },
  'admin/announcements': { announcements: [{
    id: '1', title: '维护通知', body: '周末维护', state: 'published', pinned: true, audience: 'public', publishAt: timestamp,
  }] },
}

test.beforeEach(async ({ page, colorScheme }) => {
  const theme = colorScheme === 'dark' ? JSON.parse(readFileSync('../extensions/samples/theme.json', 'utf8')) : undefined
  await page.route('**/api/v1/**', route => {
    const path = new URL(route.request().url()).pathname.slice('/api/v1/'.length)
    if (path === 'auth/session') return route.fulfill({ json: {
      site: '测试站点', mode: 'demo', timezone: 'Asia/Shanghai', currency: 'CNY', demoPaymentAllowed: true,
      account: { id: '1', name: '管理员', roles: ['owner'], recent: true, permissions: [
        'users.read', 'overview.read', 'ledger.reconcile', 'refund.review', 'ticket.manage', 'ticket.reply', 'content.manage',
      ] },
    } })
    if (path === 'admin/appearance') return route.fulfill({ json: { theme, slots: [] } })
    return route.fulfill({ json: responses[path] ?? {} })
  })
})

for (const colorScheme of ['light', 'dark'] as const) {
  test.describe(colorScheme, () => {
    test.use({ colorScheme })
    test('admin headers, filters and tables follow the workspace grid', async ({ page }) => {
      for (const [path, content] of [
        ['/admin/overview', '.hero-banner'], ['/admin', '.users-table'], ['/admin/ledger', '.data-table'],
        ['/admin/payments', '.data-table'], ['/admin/tickets', '.tickets-table'], ['/admin/announcements', '.card-grid'],
      ]) {
        await page.goto(path)
        await expect(page.locator(content)).toBeVisible()
        if (colorScheme === 'dark') {
          await expect(page.locator('html')).toHaveCSS('--radius-card', '20px')
        }
        const header = page.locator('main .page-header')
        for (const [width, height, x, y, gap, control] of [
          [390, 844, 16, 72, 16, 44], [768, 1024, 248, 80, 20, 40], [1440, 900, 284, 88, 20, 40],
        ]) {
          await page.setViewportSize({ width, height })
          await expect(page.locator('html')).toHaveAttribute('data-theme', colorScheme)
          expect(await header.locator('h1').boundingBox(), path).toMatchObject({ x, y, height: 28 })
          const bottom = await header.evaluate(el => el.getBoundingClientRect().bottom)
          expect(await page.locator('.page-header + *').boundingBox(), path).toMatchObject({ x, y: bottom + gap })
          expect(await page.evaluate(() => document.documentElement.scrollWidth), path).toBe(width)
          const filters = page.locator('.filter-bar')
          if (await filters.count()) {
            const heights = await filters.locator('.well, select, button[type="submit"]').evaluateAll(
              nodes => nodes.map(el => el.getBoundingClientRect().height),
            )
            expect([...new Set(heights)], path).toEqual([control])
            const button = await filters.getByRole('button', { name: '筛选' }).boundingBox()
            const first = await filters.locator('.well').boundingBox()
            if (width === 390) expect(button?.width, path).toBe(first?.width)
            if (width === 1440) expect(button?.y, path).toBe(first?.y)
          }
          if (width === 1440 && await page.locator('table').count()) {
            for (const cell of ['th', 'td']) await expect(page.locator(cell).first()).toHaveCSS('padding', '14px 16px')
          }
        }
      }
    })
  })
}

test('ledger reconciliation and queue share the page header and expose help on focus', async ({ page }) => {
  await page.goto('/admin/ledger')
  await page.getByRole('button', { name: '对账说明' }).focus()
  await expect(page.getByRole('tooltip')).toContainText('最近 10 次')
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: '执行对账' }).click()
  await expect(page.getByRole('status')).toHaveText('本次对账未发现差异。')
  await page.getByRole('radio', { name: '任务队列' }).check()
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('账本与对账')
  await expect(page.getByRole('status')).toHaveText('暂无任务')
  await page.getByRole('button', { name: '投递说明' }).focus()
  await expect(page.getByRole('tooltip')).toContainText('优先显示待处理任务')
})
