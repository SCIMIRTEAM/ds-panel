import { expect, test, type Page } from '@playwright/test'

async function spotlightPosition(page: Page) {
  return page.locator('.beam').evaluate(el => {
    const rect = el.getBoundingClientRect()
    return (rect.x - el.parentElement!.getBoundingClientRect().x) / rect.width
  })
}

test('first reveal only, spotlight retargeting, snapping on resize and motion preference', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 })
  await page.goto('/')
  await expect(page.locator('.enter')).toHaveCount(0)
  expect(await spotlightPosition(page)).toBe(0)
  const items = page.getByRole('navigation').getByRole('button')
  await items.last().click()
  await expect.poll(() => spotlightPosition(page)).toBeGreaterThan(0)
  // Change direction twice during the flight, without waiting for animation stability.
  const samples = await items.evaluateAll(async elements => {
    const read = () => {
      const beam = document.querySelector('.beam')!.getBoundingClientRect()
      return beam.x / beam.width
    }
    const positions = [read()]
    for (const target of [0, 3, 1]) {
      (elements[target] as HTMLButtonElement).click()
      await new Promise(requestAnimationFrame)
      positions.push(read())
    }
    return positions
  })
  for (const x of samples) {
    expect(x).toBeGreaterThanOrEqual(0)
    expect(x).toBeLessThanOrEqual(4)
  }
  await expect.poll(() => spotlightPosition(page)).toBeCloseTo(1, 4)
  await items.last().click()
  await page.setViewportSize({ width: 768, height: 850 })
  await expect.poll(() => spotlightPosition(page)).toBeCloseTo(4, 4)
  await items.first().click()
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await expect.poll(() => spotlightPosition(page)).toBe(0)
  await items.nth(2).press('Enter')
  expect(await spotlightPosition(page)).toBeCloseTo(2, 4)
  await items.first().press('Enter')
  await expect(page.locator('.enter')).toHaveCount(0)
  expect(await page.evaluate(() => document.getAnimations().length)).toBe(0)
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await expect(page.locator('.enter')).toHaveCount(0)
})

test('pointer scale changes with target and returns to rest on reduced motion', async ({ page }) => {
  await page.goto('/')
  for (const [el, scale] of [
    [page.getByRole('button', { name: '余额明细' }), '0.97'],
    [page.locator('.metric').first(), '0.985'],
  ] as const) {
    await el.hover()
    await page.mouse.down()
    await expect(el).toHaveCSS('scale', scale)
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await expect(el).toHaveCSS('scale', 'none')
    await page.mouse.move(0, 0)
    await page.mouse.up()
    await page.emulateMedia({ reducedMotion: 'no-preference' })
  }
})

test('each tab retains its filters and scroll, including keyboard activation', async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 470 })
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.goto('/')
  const nav = page.getByRole('navigation')
  await page.getByLabel('备注').fill('演示备注')
  await page.evaluate(() => scrollTo(0, 450))
  await nav.getByRole('button', { name: '服务器' }).press('Enter')
  await page.getByRole('radio', { name: '7 天内到期' }).check()
  await page.evaluate(() => scrollTo(0, 140))
  await nav.getByRole('button', { name: '工单' }).click()
  await page.getByRole('radio', { name: '已终止' }).check()
  await expect(page.getByText('暂无工单')).toBeVisible()
  await nav.getByRole('button', { name: '概览' }).click()
  expect(await page.evaluate(() => scrollY)).toBe(450)
  await expect(page.getByLabel('备注')).toHaveValue('演示备注')
  await nav.getByRole('button', { name: '服务器' }).click()
  expect(await page.evaluate(() => scrollY)).toBe(140)
  await expect(page.getByRole('radio', { name: '7 天内到期' })).toBeChecked()
  await nav.getByRole('button', { name: '工单' }).click()
  await expect(page.getByRole('radio', { name: '已终止' })).toBeChecked()
})

test('shimmer runs only while visible, stops on hide or reduce, retry resolves', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 640 })
  await page.goto('/')
  await page.getByRole('radio', { name: '页面状态' }).check()
  const skeleton = page.locator('.skeleton').first()
  await skeleton.scrollIntoViewIfNeeded()
  await expect(skeleton).toHaveClass(/running/)
  const timing = await skeleton.locator('i').first().evaluate(el => {
    const style = getComputedStyle(el, '::after')
    return [style.width, style.animationDuration]
  })
  expect(timing).toEqual(['96px', '1.25s'])
  await page.evaluate(() => scrollTo(0, 0))
  await expect(skeleton).not.toHaveClass(/running/)
  await skeleton.scrollIntoViewIfNeeded()
  await expect(skeleton).toHaveClass(/running/)
  await page.evaluate(() => {
    Object.defineProperty(document, 'hidden', { value: true, configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await expect(skeleton).not.toHaveClass(/running/)
  await page.evaluate(() => {
    Reflect.deleteProperty(document, 'hidden')
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await expect(skeleton).toHaveClass(/running/)
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await expect(skeleton).not.toHaveClass(/running/)
  await page.getByRole('button', { name: '重新加载' }).click()
  await expect(page.locator('.skeleton')).toHaveCount(2)
  await expect(page.getByRole('button', { name: '再次模拟失败' })).toBeVisible()
  await page.getByRole('button', { name: '查看全部工单' }).click()
  await expect(page.getByRole('heading', { name: '工单', exact: true })).toBeVisible()
})
