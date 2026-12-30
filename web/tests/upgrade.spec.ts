import { expect, test, type Page } from '@playwright/test'

test.use({ reducedMotion: 'reduce' })

const now = '2026-12-30T08:00:00Z'

const stepDefs = [
  { key: 'download', label: '下载' },
  { key: 'verify', label: '校验' },
  { key: 'backup', label: '备份' },
  { key: 'pause', label: '停止任务' },
  { key: 'replace', label: '替换' },
  { key: 'migrate', label: '迁移' },
  { key: 'restart', label: '重启' },
  { key: 'healthcheck', label: '健康检查' },
]

function makeSteps(activeIndex: number, done: boolean): { key: string; label: string; state: string; message: string }[] {
  return stepDefs.map((s, i) => ({
    ...s,
    state: done ? 'done' : i < activeIndex ? 'done' : i === activeIndex ? 'running' : 'pending',
    message: s.label + '阶段',
  }))
}

function makeStatus(state: string, stepIdx: number) {
  return {
    id: 'job-1',
    action: 'upgrade',
    state,
    fromVersion: '0.1.0',
    toVersion: 'v0.2.0',
    currentStep: state === 'succeeded' ? 'healthcheck' : stepDefs[stepIdx]?.key ?? 'download',
    steps: makeSteps(stepIdx, state === 'succeeded'),
    logs: [
      { at: now, level: 'info', step: 'download', message: '开始升级：0.1.0 -> v0.2.0' },
      ...(state === 'succeeded' ? [{ at: now, level: 'info', step: 'healthcheck', message: '/readyz 健康检查通过，升级成功' }] : []),
    ],
    backupArchive: 'pre-upgrade-0.1.0-to-0.2.0.dsbak',
    startedAt: now,
    updatedAt: now,
  }
}

function makeRelease(tag: string, body: string, overrides: Record<string, unknown> = {}) {
  return {
    tag,
    version: tag.replace(/^v/, ''),
    name: tag,
    body,
    prerelease: tag.includes('-'),
    publishedAt: now,
    htmlUrl: 'https://example.invalid/releases/' + tag,
    hasAsset: true,
    assetName: `ds-panel_${tag.replace(/^v/, '')}_linux_amd64.tar.gz`,
    assetSize: 24 * 1024 * 1024,
    hasChecksums: true,
    hasSignature: true,
    isCurrent: tag === '0.1.0',
    isDowngrade: tag === 'v0.0.9',
    ...overrides,
  }
}

const xssBody = [
  '### 安全说明',
  '',
  '- 修复 **重要漏洞** 与 `配置` 问题',
  '- 参考 [官方说明](https://example.invalid/docs)',
  '- [恶意脚本链接](javascript:window.__xssExecuted=1)',
  '- [数据链接](data:text/html,<script>window.__xssExecuted=2</script>)',
  '',
  '<img src=x onerror="window.__xssExecuted=(window.__xssExecuted||0)+10">',
  '<script>window.__xssExecuted=(window.__xssExecuted||0)+20</script>',
  '<svg onload="window.__xssExecuted=30"></svg>',
].join('\n')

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

test('admin upgrade page shows versions, checks updates, runs upgrade with progress and blocks XSS', async ({ page }) => {
  let permissions = ['site.manage', 'users.read']
  let latestReleases = [
    makeRelease('v0.1.5', '## 旧版本说明\n\n- 早期修复'),
  ]
  const history: Record<string, unknown>[] = []
  let currentStatus: ReturnType<typeof makeStatus> | null = null
  let pollCount = 0
  let applyBody: Record<string, unknown> | undefined
  let settingsPutBody: Record<string, unknown> | undefined
  let checkPosts = 0
  let settingsState = {
    enabled: true,
    sourceUrl: 'https://api.github.com/repos/SCIMIRTEAM/ds-panel/releases',
    channel: 'stable',
    extraPublicKeys: [] as string[],
  }

  await page.context().route('**/api/v1/**', async route => {
    const req = route.request()
    const method = req.method()
    const path = new URL(req.url()).pathname.slice('/api/v1/'.length)
    const canManage = permissions.includes('site.manage')

    if (path === 'auth/session') {
      return route.fulfill({ json: {
        site: '测试站点', mode: 'production', timezone: 'Asia/Shanghai', currency: 'CNY', version: '0.1.0',
        demoTopUp: false, demoPaymentAllowed: false, paymentConfigured: true, upstreamConfigured: true,
        mockAllowed: false, registration: false, challenge: false, csrf: 'csrf-token',
        account: { id: '1', email: 'admin@example.invalid', name: '管理员', mfa: false, recent: true,
          roles: [canManage ? 'admin' : 'user'], permissions },
      } })
    }
    if (path === 'admin/appearance') return route.fulfill({ json: { theme: null, slots: [] } })
    if (path === 'auth/theme') return route.fulfill({ json: {} })

    if (path.startsWith('admin/upgrade') && !canManage) {
      return route.fulfill({ status: 403, json: { error: 'forbidden' } })
    }
    if (path === 'admin/upgrade' && method === 'GET') {
      return route.fulfill({ json: {
        current: { version: '0.1.0', commit: 'abc123456789', buildTime: '2026-12-29T12:00:00Z', goVersion: 'go1.27.0', os: 'linux', arch: 'amd64' },
        runtime: {
          deployMode: 'systemd', canSelfUpgrade: true, hasPublicKey: true, hasBackupKey: true,
          hasMigrationCreds: false, binaryDirWritable: true, canRollback: history.length > 0,
          ...(history.length ? { rollbackVersion: '0.1.0' } : {}),
        },
        settings: settingsState,
        check: {
          checkedAt: now, cached: true, disabled: !settingsState.enabled,
          latest: latestReleases[0], hasUpdate: latestReleases[0]?.tag !== 'v0.1.5',
          releases: latestReleases,
        },
        status: currentStatus,
        history,
      } })
    }
    if (path === 'admin/upgrade/check' && method === 'POST') {
      checkPosts += 1
      latestReleases = [
        makeRelease('v0.2.0', xssBody),
        makeRelease('v0.1.5', '## 旧版本说明\n\n- 早期修复'),
        makeRelease('v0.0.9', '历史版本', { isDowngrade: true }),
      ]
      return route.fulfill({ json: {
        check: {
          checkedAt: now, cached: false, disabled: false, latest: latestReleases[0], hasUpdate: true,
          releases: latestReleases,
        },
      } })
    }
    if (path === 'admin/upgrade/apply' && method === 'POST') {
      applyBody = req.postDataJSON() as Record<string, unknown>
      currentStatus = makeStatus('running', 0)
      pollCount = 0
      return route.fulfill({ status: 202, json: { status: currentStatus } })
    }
    if (path === 'admin/upgrade/status' && method === 'GET') {
      pollCount += 1
      if (pollCount === 1) {
        currentStatus = makeStatus('running', 2)
      } else {
        currentStatus = makeStatus('succeeded', 7)
        if (!history.length) {
          history.unshift({
            id: 'job-1', action: 'upgrade', fromVersion: '0.1.0', toVersion: 'v0.2.0', state: 'succeeded',
            backupArchive: 'pre-upgrade-0.1.0-to-0.2.0.dsbak', startedAt: now, finishedAt: now, durationMs: 12345,
          })
        }
      }
      return route.fulfill({ json: {
        current: { version: currentStatus.state === 'succeeded' ? 'v0.2.0' : '0.1.0', commit: 'abc123456789', buildTime: now, os: 'linux', arch: 'amd64' },
        runtime: {
          deployMode: 'systemd', canSelfUpgrade: true, hasPublicKey: true, hasBackupKey: true,
          hasMigrationCreds: false, binaryDirWritable: true, canRollback: history.length > 0, rollbackVersion: '0.1.0',
        },
        status: currentStatus,
        history,
      } })
    }
    if (path === 'admin/upgrade/settings' && method === 'PUT') {
      settingsPutBody = req.postDataJSON() as Record<string, unknown>
      settingsState = { ...settingsState, ...(settingsPutBody as typeof settingsState) }
      return route.fulfill({ json: {
        settings: settingsState,
        runtime: {
          deployMode: 'systemd', canSelfUpgrade: true, hasPublicKey: true, hasBackupKey: true,
          hasMigrationCreds: false, binaryDirWritable: true, canRollback: false,
        },
      } })
    }
    return route.fulfill({ json: {} })
  })

  await page.addInitScript(() => {
    window.addEventListener('error', () => {})
  })

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/admin/upgrade')
  await expect(page.getByRole('heading', { level: 1, name: '系统升级' })).toBeVisible()
  await expect(page.getByRole('navigation', { name: '账号导航' }).getByRole('link', { name: '系统升级' }))
    .toHaveAttribute('aria-current', 'page')

  // Current version, commit, build time, deploy mode and initial notes visible.
  const versionCard = page.locator('.version-card')
  await expect(versionCard.getByText('0.1.0', { exact: true })).toBeVisible()
  await expect(versionCard.getByText('abc123456789')).toBeVisible()
  await expect(versionCard.getByText('systemd 服务')).toBeVisible()
  await expect(page.locator('.release-card').first().locator('.rn-heading')).toContainText('旧版本说明')

  // Hint tooltip works on hover/focus.
  await page.getByRole('button', { name: '升级环境说明' }).focus()
  await expect(page.getByRole('tooltip')).toContainText('Ed25519')
  await page.keyboard.press('Escape')

  // Check updates fetches new release notes and renders safe AST without executing XSS.
  await page.getByRole('button', { name: '检查更新', exact: true }).click()
  expect(checkPosts).toBe(1)
  await expect(page.getByRole('status').first()).toHaveText('发现新版本 v0.2.0。')
  await expect(versionCard.getByText('v0.2.0', { exact: true }).first()).toBeVisible()

  const firstCard = page.locator('.release-card').first()
  await expect(firstCard.locator('.release-notes')).toContainText('安全说明')
  await expect(firstCard.locator('.release-notes strong')).toContainText('重要漏洞')
  const safeLink = firstCard.locator('.release-notes a', { hasText: '官方说明' })
  await expect(safeLink).toHaveAttribute('href', 'https://example.invalid/docs')
  // XSS payloads stay inert text; no executable nodes or javascript: hrefs.
  await expect(firstCard.locator('.release-notes img')).toHaveCount(0)
  await expect(firstCard.locator('.release-notes script')).toHaveCount(0)
  await expect(firstCard.locator('.release-notes svg')).toHaveCount(0)
  await expect(firstCard.locator('.release-notes a[href^="javascript:"]')).toHaveCount(0)
  await expect(firstCard.locator('.release-notes a[href^="data:"]')).toHaveCount(0)
  await expect(firstCard.locator('.release-notes')).toContainText('恶意脚本链接')
  const xssExecuted = await page.evaluate(() => (window as unknown as Record<string, unknown>).__xssExecuted)
  expect(xssExecuted).toBeUndefined()

  // Downgrade requires explicit confirmation checkbox.
  const oldCard = page.locator('.release-card').filter({ hasText: 'v0.0.9' })
  await oldCard.getByRole('button', { name: '降级到此版本' }).click()
  const downDialog = page.getByRole('dialog')
  await expect(downDialog.getByText('降级风险提示')).toBeVisible()
  await expect(downDialog.getByRole('button', { name: '确认降级' })).toBeDisabled()
  await downDialog.getByRole('button', { name: '取消' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)

  // Start upgrade from header one-click button and observe real-time polling progress.
  await page.getByRole('button', { name: '一键升级', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText('0.1.0 → v0.2.0')).toBeVisible()
  await dialog.getByRole('button', { name: '开始升级' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(applyBody).toMatchObject({ version: 'v0.2.0', allowDowngrade: false })

  const progressCard = page.locator('.progress-card')
  await expect(progressCard).toBeVisible()
  await expect(progressCard.getByText('0.1.0 → v0.2.0')).toBeVisible()
  await expect(progressCard.locator('.step-item[data-state="running"]').first()).toBeVisible({ timeout: 6000 })
  await expect(progressCard.getByText('已成功升级至 v0.2.0，服务运行正常。')).toHaveCount(0)
  await expect(page.getByRole('status').first()).toHaveText('已成功升级至 v0.2.0，服务运行正常。', { timeout: 8000 })
  await expect(progressCard.locator('.step-item[data-state="done"]')).toHaveCount(8)
  await expect(progressCard.locator('.upgrade-log')).toContainText('/readyz 健康检查通过')
  await expect(page.locator('.history-card').getByText('0.1.0 → v0.2.0')).toBeVisible()

  // Settings update via PUT.
  await page.getByLabel('更新源 URL', { exact: true }).fill('https://example.invalid/api/releases')
  await page.getByRole('radio', { name: '预发布版' }).check()
  await page.getByRole('button', { name: '保存设置' }).click()
  await expect(page.getByRole('status').first()).toHaveText('更新设置已保存。')
  expect(settingsPutBody).toMatchObject({ sourceUrl: 'https://example.invalid/api/releases', channel: 'prerelease' })

  // Responsive layout across mobile/tablet/desktop at 100% and 200% font size, plus dark colors.
  await checkLayout(page)
  await page.evaluate(() => { document.documentElement.dataset.theme = 'dark' })
  await checkColors(page)
  await page.evaluate(() => { document.documentElement.dataset.theme = '' })

  // RBAC: without site.manage the nav item is hidden and the API/page deny access.
  permissions = ['shop.use']
  const nonAdmin = await page.context().newPage()
  await nonAdmin.goto('/admin/upgrade')
  await expect(nonAdmin.getByRole('navigation', { name: '账号导航' }).getByRole('link', { name: '系统升级' })).toHaveCount(0)
  await expect(nonAdmin.getByText('当前账号无权执行此操作。')).toBeVisible()
  await expect(nonAdmin.getByRole('button', { name: '一键升级', exact: true })).toHaveCount(0)
  expect(await nonAdmin.evaluate(async () => (await fetch('/api/v1/admin/upgrade')).status)).toBe(403)
  await nonAdmin.close()
})
