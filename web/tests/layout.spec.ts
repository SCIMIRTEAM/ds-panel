import { expect, test, type Page } from '@playwright/test'

async function checkLayout(page: Page) {
  const outside = await page.evaluate(() => {
    const width = document.documentElement.clientWidth
    const errors: string[] = []
    for (const element of document.querySelectorAll<HTMLElement>('body *:not(svg, svg *)')) {
      const rect = element.getBoundingClientRect()
      if (!rect.width) continue
      if (rect.left < -1 || rect.right > width + 1 ||
          (element.clientWidth && element.scrollWidth > element.clientWidth + 1 &&
            !element.matches('input, textarea, .symbol'))) {
        errors.push(element.tagName + '.' + element.className + ' ' + element.textContent?.slice(0, 22))
      }
    }
    return errors
  })
  expect(outside).toEqual([])
}

for (const width of [360, 390, 768, 1440]) {
  for (const colorScheme of ['light', 'dark'] as const) {
    test(width + 'px ' + colorScheme + ' reflows at 100% and 200%', async ({ page }) => {
      const height = width >= 768 ? 900 : 800
      await page.setViewportSize({ width, height })
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
      await page.goto('/')
      await expect(page.getByRole('heading', { name: '概览' })).toBeVisible()
      await expect(page.locator('html')).toHaveAttribute('data-theme', colorScheme)

      for (const zoom of [100, 200]) {
        await page.evaluate(size => { document.documentElement.style.fontSize = size + '%' }, zoom)
        await checkLayout(page)
        const nav = page.getByRole('navigation')
        const navBoxes = await nav.getByRole('button').evaluateAll(nodes =>
          nodes.map(n => n.getBoundingClientRect().width))
        expect(navBoxes).toHaveLength(5)
        expect(Math.max(...navBoxes) - Math.min(...navBoxes)).toBeLessThan(.05)
        if (zoom === 100) expect((await nav.boundingBox())!.height).toBe(56)

        const rows = await page.locator('.metric').evaluateAll(nodes =>
          nodes.map(n => ['h2', '.kpi', '.icon-action'].map(sel => n.querySelector(sel)!.getBoundingClientRect().bottom)))
        if (width >= 768) expect(rows).toEqual([rows[0], rows[0], rows[0]])
        else expect(rows[1][0]).toBeGreaterThan(rows[0][0])

        await page.getByRole('button', { name: '展开标识' }).click()
        await checkLayout(page)
        await page.getByRole('button', { name: '收起标识' }).click()
        await page.getByRole('button', { name: '终止实例' }).click()
        const sheet = page.getByRole('dialog')
        const box = (await sheet.boundingBox())!
        expect(box.height).toBeLessThanOrEqual(height * .92 + 1)
        expect(box.width).toBeLessThanOrEqual(560)
        if (width < 768) expect(box.y + box.height).toBeCloseTo(height)
        else {
          expect(box.x + box.width / 2).toBeCloseTo(width / 2, 0)
          expect(box.y + box.height / 2).toBeCloseTo(height / 2, 0)
        }
        await checkLayout(page)
        await page.keyboard.press('Escape')
        for (const name of ['页面状态', '主题令牌', '基础控件']) {
          await page.getByRole('radio', { name }).check()
          await checkLayout(page)
        }
        for (const name of ['服务器', '商城', '工单', '我的', '概览']) {
          await nav.getByRole('button', { name }).click()
          await expect(page.getByRole('heading', { name, exact: true, level: 1 })).toBeVisible()
          await checkLayout(page)
        }
      }
    })
  }
}
