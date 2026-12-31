import { test, expect } from '@playwright/test'
import { existsSync, readFileSync, readdirSync } from 'node:fs'
import { formatAmount } from '../src/ui/format'

const validator = '/src/themes/validate.ts'
type Validator = typeof import('../src/themes/validate')

test('missing, zero and grouped amounts stay distinct', () => {
  expect([null, undefined, NaN, 0, 12345.6].map(formatAmount)).toEqual(['—', '—', '—', '0.00', '12,345.60'])
})

test('color guard rejects equivalent paints, channels, aliases and SVG', async ({ page }) => {
  await page.goto('/')
  const examples = [
    'url("data:image/svg+xml,%3Csvg%20fill%3D%22%23ff514b%22/%3E")',
    '#FF514B', '#ff514b00', 'rgb(255, 81, 75)', 'rgba(255,81,75,.1)',
    'rgb(100% 31.7647% 29.41176% / 0%)', 'hsl(2 100% 64.705882%)',
    'hsla(362deg, 100%, 64.706%, 0.2)', 'color(srgb 1 .317647 .294118)',
    'rgb(calc(200 + 55) 81 75)', 'linear-gradient(black, var(--missing, #ff514b))',
    '<path stroke="&#35;fF514B"/>', '<svg fill="rgba(255 81 75 / 0)"/>',
    '--a: 255 81 75; --b: var(--a); fill: rgb(var(--b) / 25%)',
  ]
  const misses = await page.evaluate(async ({ validator, examples }) => {
    const { forbiddenColors }: Validator = await import(validator)
    return examples.filter(value => !forbiddenColors(value).length)
  }, { validator, examples })
  expect(misses).toEqual([])
  const result = await page.evaluate(async url => {
    const { forbiddenColors }: Validator = await import(url)
    return forbiddenColors('stroke:var(--chart-bar)', {
      channels: '255,81,75', alias: 'var(--channels)', chart: { bar: 'rgba(var(--alias), 0)' },
    })
  }, validator)
  expect(result).toContain('var(--chart-bar)')
})

for (const scheme of ['light', 'dark'] as const) {
  test(scheme + ' has zero forbidden paints across all sources', async ({ page }) => {
    const paths = ['index.html', ...['src', 'public'].filter(dir => existsSync(dir)).flatMap(dir =>
      readdirSync(dir, { recursive: true, encoding: 'utf8' })
        .filter(file => /\.(css|svg|vue|[jt]sx?|json|html)$/i.test(file)).map(file => dir + '/' + file))]
    const sources = paths.map(path => ({ path, source: readFileSync(path, 'utf8') }))
    await page.emulateMedia({ colorScheme: scheme })
    await page.goto('/')
    const hits = await page.evaluate(async ({ sources, validator }) => {
      const { forbiddenColors }: Validator = await import(validator)
      return sources.flatMap(({ path, source }) => forbiddenColors(source).map(paint => ({ path, paint })))
    }, { sources, validator })
    expect(hits).toEqual([])
  })

  test(scheme + ' palette and composited text, graphics and focus contrast', async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme })
    await page.goto('/')
    const tokens = `background surface surface-subtle well border divider brand-primary brand-secondary
      brand-hover brand-soft brand-navy paper brand-navy-border text-primary text-secondary text-muted
      text-placeholder text-inverse text-disabled success success-soft warning warning-soft danger
      danger-soft info info-soft neutral neutral-soft disabled disabled-soft scrim ripple chart-bar
      chart-paper chart-selected chart-grid chart-label heading primary on-primary on-danger on-paper
      paper-secondary focus link segment field-edge nav-idle nav-label nav-active beam-start beam-mid
      beam-end shimmer shadow`.split(/\s+/)
    const colors = await page.evaluate(async ({ validator, tokens }) => {
      const { colorReader }: Validator = await import(validator)
      const reader = colorReader()
      const styles = getComputedStyle(document.documentElement)
      const palette = Object.fromEntries(tokens.map(key => [key, reader.read(styles.getPropertyValue('--' + key))]))
      reader.dispose()
      return palette
    }, { validator, tokens })
    expect(colors).toHaveProperty('on-primary', colors[scheme === 'dark' ? 'background' : 'text-inverse'])
    expect(colors['on-danger']).toEqual(colors['on-primary'])

    function luminance(layers: string[]) {
      const rgb = layers.reduce((under, key) => {
        const { red, green, blue, alpha } = colors[key]
        return [red, green, blue].map((v, i) => (v / 255) * alpha + under[i] * (1 - alpha))
      }, [0, 0, 0])
      const [r, g, b] = rgb.map(c => c <= .04045 ? c / 12.92 : ((c + .055) / 1.055) ** 2.4)
      return .2126 * r + .7152 * g + .0722 * b
    }
    function contrast(ink: string, layers: string[], min = 4.5) {
      const a = luminance([...layers, ink])
      const b = luminance(layers)
      expect.soft((Math.max(a, b) + .05) / (Math.min(a, b) + .05),
        ink + ' on ' + layers.join(' + ')).toBeGreaterThanOrEqual(min)
    }

    for (const background of ['background', 'surface', 'well']) {
      for (const ink of ['text-primary', 'text-secondary', 'heading', 'link', 'danger']) contrast(ink, [background])
      for (const ink of ['focus', 'brand-primary', 'field-edge']) contrast(ink, [background], 3)
    }
    for (const status of ['success', 'warning', 'danger', 'info', 'neutral']) {
      contrast(status, ['surface', status + '-soft'])
    }
    contrast('on-primary', ['primary'])
    contrast('on-primary', ['segment'])
    contrast('on-danger', ['danger'])
    contrast('on-paper', ['paper'])
    contrast('paper-secondary', ['paper'])
    contrast('nav-label', ['surface'])
    contrast('nav-idle', ['surface'], 3)
    contrast('nav-active', ['surface', 'beam-mid'])
    contrast('brand-primary', ['surface', 'beam-mid'], 3)
  })
}

test('type scales with the root, geometry and motion tokens stay stable', async ({ page }) => {
  await page.goto('/')
  const roles = {
    display: [32, 36, 500], 'page-title': [25, 28, 600], 'app-bar-title': [22, 29, 600],
    'section-title': [16, 22, 600], body: [14, 20, 400], 'body-strong': [14, 20, 600],
    'body-small': [13, 18, 400], label: [13, 18, 500], caption: [12, 16, 400],
    'tab-label': [12, 14, 500], button: [14, 20, 600], code: [12, 17, 400],
    kpi: [24, 30, 500], value: [18, 24, 600],
  }
  for (const factor of [1, 2]) {
    const actual = await page.evaluate(({ factor, keys }) => {
      document.documentElement.style.fontSize = 100 * factor + '%'
      const el = document.body.appendChild(document.createElement('span'))
      return keys.map(key => {
        el.style.font = 'var(--' + key + ')'
        const style = getComputedStyle(el)
        return [parseFloat(style.fontSize) / factor, parseFloat(style.lineHeight) / factor, +style.fontWeight]
      })
    }, { factor, keys: Object.keys(roles) })
    expect(actual).toEqual(Object.values(roles))
  }
  const values = await page.evaluate(() => {
    const css = getComputedStyle(document.documentElement)
    const read = (keys: string, prefix = '') => keys.split(' ').map(key => parseFloat(css.getPropertyValue('--' + prefix + key)))
    return [
      read('none xxs xs sm md lg xl xxl xxxl huge', 'space-'),
      read('none small control card sheet pill', 'radius-'),
      read('fast normal toggle slow page expand chart-duration selection'),
    ]
  })
  expect(values).toEqual([[0, 2, 4, 8, 12, 16, 20, 24, 32, 40], [0, 4, 18, 26, 30, 999], [100, 180, 210, 240, 270, 340, 490, 160]])
})

test('rendered text, charts, pseudo-elements, SVG and button paints stay clean', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.goto('/')
  for (const name of ['浅色', '深色']) {
    await page.getByRole('radio', { name }).check()
    for (const preview of ['页面状态', '主题令牌', '基础控件']) {
      await page.getByRole('radio', { name: preview }).check()
      if (preview === '基础控件') await page.getByRole('button', { name: '终止实例' }).click()
      const hits = await page.evaluate(async url => {
        const { forbiddenColors }: Validator = await import(url)
        const values = new Set<string>()
        const properties = ['color', 'backgroundColor', 'backgroundImage', 'borderColor',
          'outlineColor', 'boxShadow', 'fill', 'stroke', 'stopColor'] as const
        for (const element of document.querySelectorAll('body *')) {
          for (const pseudo of [null, '::before', '::after']) {
            const style = getComputedStyle(element, pseudo)
            if (pseudo && style.content === 'none') continue
            for (const key of properties) values.add(style[key])
          }
        }
        return forbiddenColors([...values].join('\n'))
      }, validator)
      expect(hits).toEqual([])
      await page.keyboard.press('Escape')
    }
  }
})

test('stage 12 · validate complete theme, reject unsafe literals, layouts, markup and low contrast', async ({ page }) => {
  const theme = JSON.parse(readFileSync('../extensions/samples/theme.json', 'utf8'))
  await page.goto('/')
  const accepted = await page.evaluate(async ({ theme, validator }) => {
    const { validateTheme }: Validator = await import(validator)
    validateTheme(theme)
    const invalid = [
      (t: typeof theme) => { delete t.dark },
      (t: typeof theme) => { delete t.light['chart-bar'] },
      (t: typeof theme) => { t.light['text-primary'] = '#fff' },
      (t: typeof theme) => { t.mark.fill = '#FF514B00' },
      (t: typeof theme) => { t.mark.stroke = 'hsl(2 100% 64.705882%)' },
      (t: typeof theme) => { t.dark['chart-selected'] = 'rgba(255, 81, 75, .2)' },
      (t: typeof theme) => { t.layout['space-lg'] = 99 },
      (t: typeof theme) => { t.layout.display = 'none' },
      (t: typeof theme) => { t.mark.path = '<script>alert(1)</script>' },
      (t: typeof theme) => { t.dark.shadow = 'url(https://example.invalid)' },
      (t: typeof theme) => { t.overrides = { color: 'expression(1)' } },
    ]
    return invalid.flatMap((change, i) => {
      const t = structuredClone(theme)
      change(t)
      try { validateTheme(t); return [i] } catch { return [] }
    })
  }, { theme, validator })
  expect(accepted).toEqual([])
})

test('validate areas and declarative pages, rejecting unsafe overrides and missing login access', async ({ page }) => {
  const base = JSON.parse(readFileSync('../extensions/samples/theme.json', 'utf8'))
  const declarative = {
    ...base,
    areas: ['home', 'portal', 'admin'],
    pages: {
      home: {
        variant: 'stacked',
        headline: '极光门户',
        subtitle: '云服务控制台',
        formTitle: '账号登录',
        notice: '欢迎访问',
        showGlobe: true,
        showStatus: true,
        showAnnouncements: true,
        sections: ['notice', 'access', 'highlights', 'announcements'],
        highlights: [{ title: '节点', description: '多区域接入', icon: 'globe' }],
      },
      portal: {
        dashboardVariant: 'banner',
        navStyle: 'compact-sidebar',
        welcomeTitle: '星云工作台',
        notice: '快捷入口已就绪',
        sections: ['hero', 'status', 'announcements'],
        quickLinks: [{ label: '商城', href: '/shop', icon: 'shop' }],
      },
      admin: {
        shellVariant: 'tinted',
        overviewVariant: 'two-col',
        headerBadge: '青瓷运维',
        bannerTitle: '运营总控台',
        sections: ['operations', 'tickets', 'orders'],
      },
    },
  }
  await page.goto('/')
  const accepted = await page.evaluate(async ({ declarative, validator }) => {
    const { validateTheme }: Validator = await import(validator)
    const ok = validateTheme(declarative)
    if (ok.areas?.join(',') !== 'home,portal,admin' || ok.pages?.home?.variant !== 'stacked') throw new Error('unexpected parse')
    const invalid = [
      (t: Record<string, any>) => { t.areas = [] },
      (t: Record<string, any>) => { t.areas = ['home', 'unknown'] },
      (t: Record<string, any>) => { t.areas = ['home'] }, // pages still has portal/admin
      (t: Record<string, any>) => { t.pages.home.variant = 'floating' },
      (t: Record<string, any>) => { t.pages.home.sections = ['notice', 'announcements'] },
      (t: Record<string, any>) => { t.pages.home.headline = '<img src=x onerror=alert(1)>' },
      (t: Record<string, any>) => { t.pages.home.notice = 'javascript:alert(1)' },
      (t: Record<string, any>) => { t.pages.home.showGlobe = null },
      (t: Record<string, any>) => { t.pages.home.extra = 'x' },
      (t: Record<string, any>) => { t.pages.portal.quickLinks = [{ label: '后台', href: '/admin/plugins' }] },
      (t: Record<string, any>) => { t.pages.admin.headerBadge = '字'.repeat(21) },
      (t: Record<string, any>) => { t.pages.admin.shellVariant = 'glass' },
    ]
    return invalid.flatMap((change, i) => {
      const t = structuredClone(declarative)
      change(t)
      try { validateTheme(t); return [i] } catch { return [] }
    })
  }, { declarative, validator })
  expect(accepted).toEqual([])
})
