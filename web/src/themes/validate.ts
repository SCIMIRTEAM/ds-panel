import contract from '../../theme/contract.json'
import type { ThemeArea } from '../portal/adminPath'
import type { IconName } from '../ui/icons'

// Browser-side check for authored styles, SVG paints and declarative color overrides.
// Let the CSS engine evaluate units, calc(), aliases and color spaces, including HSL.
// Force opaque *before* sampling sRGB so even transparent forbidden paints are caught.
export function colorReader(overrides: Record<string, string> = {}) {
  const probe = document.createElement('span')
  probe.hidden = true
  for (const [key, value] of Object.entries(overrides)) {
    probe.style.setProperty(key.startsWith('--') ? key : '--' + key, value)
  }
  document.body.append(probe)
  const canvas = document.createElement('canvas')
  canvas.width = canvas.height = 1
  const ctx = canvas.getContext('2d', { willReadFrequently: true })!
  ctx.globalCompositeOperation = 'copy'

  function read(paint: string) {
    if (!CSS.supports('color', paint)) throw new Error('Invalid color: ' + paint)
    probe.style.color = paint
    const resolved = getComputedStyle(probe).color
    ctx.fillStyle = 'rgb(from ' + resolved + ' r g b / 1)'
    ctx.fillRect(0, 0, 1, 1)
    const [red, green, blue] = ctx.getImageData(0, 0, 1, 1).data
    ctx.fillStyle = resolved
    ctx.fillRect(0, 0, 1, 1)
    return { red, green, blue, alpha: ctx.getImageData(0, 0, 1, 1).data[3] / 255 }
  }

  return { read, dispose: () => probe.remove() }
}

// Inspect nested arguments as well, e.g. a gradient stop or an unused var() fallback.
function* expressions(source: string) {
  const text = source
    .replace(/%([a-f\d]{2})/gi, (_, pair: string) => String.fromCharCode(parseInt(pair, 16)))
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/&#(x[\da-f]+|\d+);/gi, (_, code: string) =>
      String.fromCodePoint(/^x/i.test(code) ? parseInt(code.slice(1), 16) : Number(code)))
  const pattern = /#[\da-f]{3,8}\b|\b(?:rgba?|hsla?|hwb|(?:ok)?l(?:ab|ch)|color(?:-mix)?|light-dark|var)\(/gi
  for (const match of text.matchAll(pattern)) {
    if (match[0][0] === '#') {
      yield match[0]
      continue
    }
    let depth = 1
    let end = match.index + match[0].length
    while (end < text.length && depth) {
      if (text[end] === '(') depth++
      if (text[end] === ')') depth--
      end++
    }
    if (!depth) yield text.slice(match.index, end)
  }
}

type ColorMap = { [key: string]: string | ColorMap }

function flatten(map: ColorMap, prefix = ''): Record<string, string> {
  return Object.fromEntries(Object.entries(map).flatMap(([name, value]) => {
    const key = prefix + name
    return typeof value === 'string' ? [[key, value]] : Object.entries(flatten(value, key + '-'))
  }))
}

export function forbiddenColors(source: string, overrides: ColorMap = {}) {
  const variables: Record<string, string> = {}
  for (const [, key, value] of source.matchAll(/(--[\w-]+)\s*:\s*([^;{}]+)/g)) {
    // Active theme aliases come from the document. Also resolve local channel lists.
    if (!getComputedStyle(document.documentElement).getPropertyValue(key)) variables[key] = value
  }
  const colors = flatten(overrides)
  const reader = colorReader({ ...variables, ...colors })
  try {
    const values = [source, ...Object.values(colors)].join('\n')
    return [...new Set(expressions(values))].filter(paint => {
      if (!CSS.supports('color', paint)) return false
      const { red, green, blue } = reader.read(paint)
      return red === 255 && green === 81 && blue === 75
    })
  } finally {
    reader.dispose()
  }
}

// Theme packages have a narrower grammar than authored application CSS.
// Return canonical paints so a browser never interprets plugin-supplied CSS.
type Palette = Record<string, string>

export type HomeVariant = 'split' | 'split-reverse' | 'centered' | 'stacked'
export type HomeSection = 'access' | 'notice' | 'highlights' | 'announcements'
export type PortalDashboardVariant = 'bento' | 'banner' | 'compact'
export type PortalNavStyle = 'sidebar' | 'sidebar-right' | 'compact-sidebar'
export type PortalSection = 'hero' | 'status' | 'slots' | 'announcements' | 'security'
export type AdminShellVariant = 'default' | 'tinted' | 'compact'
export type AdminOverviewVariant = 'grid' | 'two-col' | 'list'
export type AdminSection = 'orders' | 'ledger' | 'jobs' | 'operations' | 'tickets' | 'announcements'

export type ThemeHighlight = {
  title: string
  description: string
  icon?: IconName
}

export type ThemeQuickLink = {
  label: string
  href: string
  icon?: IconName
}

export type HomePageTheme = {
  variant?: HomeVariant
  headline?: string
  subtitle?: string
  formTitle?: string
  notice?: string
  showGlobe?: boolean
  showStatus?: boolean
  showAnnouncements?: boolean
  sections?: HomeSection[]
  highlights?: ThemeHighlight[]
}

export type PortalPageTheme = {
  dashboardVariant?: PortalDashboardVariant
  navStyle?: PortalNavStyle
  welcomeTitle?: string
  welcomeSubtitle?: string
  notice?: string
  showGlobe?: boolean
  showStatus?: boolean
  showAnnouncements?: boolean
  showSecurity?: boolean
  sections?: PortalSection[]
  quickLinks?: ThemeQuickLink[]
}

export type AdminPageTheme = {
  shellVariant?: AdminShellVariant
  overviewVariant?: AdminOverviewVariant
  headerBadge?: string
  bannerTitle?: string
  bannerSubtitle?: string
  notice?: string
  showHero?: boolean
  showBadges?: boolean
  sections?: AdminSection[]
}

export type ThemePages = {
  home?: HomePageTheme
  portal?: PortalPageTheme
  admin?: AdminPageTheme
}

export type Theme = {
  areas?: ThemeArea[]
  light: Palette
  dark: Palette
  layout: Record<string, number>
  mark?: { path: string; fill: string; stroke: string }
  pages?: ThemePages
}

const unsafeText = /[<>{}\\;@]|:\/\/|javascript:|data:|expression *\(|url *\(/i

function invalid(): never { throw new Error('invalid_theme') }
function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) invalid()
  return value as Record<string, unknown>
}
function safeText(value: unknown, max: number): string {
  if (typeof value !== 'string' || !value || value.trim() !== value || [...value].length > max) invalid()
  if (/[\p{Cc}]/u.test(value) || unsafeText.test(value)) invalid()
  return value
}
function strictBool(value: unknown): boolean {
  if (typeof value !== 'boolean') invalid()
  return value
}
function enumValue<T extends string>(value: unknown, allowed: readonly string[]): T {
  if (typeof value !== 'string' || !allowed.includes(value)) invalid()
  return value as T
}
function uniqueEnums<T extends string>(value: unknown, allowed: readonly string[], required?: string): T[] {
  if (!Array.isArray(value) || value.length === 0 || value.length > allowed.length) invalid()
  const seen = new Set<string>()
  const out: T[] = []
  for (const item of value) {
    const v = enumValue<T>(item, allowed)
    if (seen.has(v)) invalid()
    seen.add(v)
    out.push(v)
  }
  if (required && !seen.has(required)) invalid()
  return out
}

function paint(value: unknown) {
  if (typeof value !== 'string' || value.length > 128) invalid()
  const s = value.toLowerCase().replace(/[\t\r\n\f]/g, ' ').replace(/^ +| +$/g, '')
  let channels: number[]
  if (/^#(?:[0-9a-f]{3,4}|[0-9a-f]{6}|[0-9a-f]{8})$/.test(s)) {
    let hex = s.slice(1)
    if (hex.length <= 4) hex = [...hex].map(c => c + c).join('')
    channels = hex.padEnd(8, 'f').match(/../g)!.map(pair => parseInt(pair, 16))
  } else {
    const match = /^(rgba?|hsla?)\(([0-9.,% /deg-]+)\)$/.exec(s)
    if (!match) invalid()
    const hsl = match[1][0] === 'h'
    let parts: string[]
    if (match[2].includes(',')) parts = match[2].split(',')
    else {
      const fields = match[2].split('/')
      parts = fields[0].trim().split(/ +/)
      if (parts.length !== 3 || fields.length > 2) invalid()
      if (fields.length === 2) parts.push(fields[1])
    }
    if (parts.length === 3) parts.push('1')
    if (parts.length !== 4) invalid()
    let values = parts.map((part, i) => {
      const field = hsl && i === 0 ? part.trim().replace(/deg$/, '') : part.trim()
      if (!/^-?(?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+)%?$/.test(field)) invalid()
      const percentage = field.endsWith('%')
      let n = parseFloat(field)
      if (hsl && i === 0) {
        if (percentage || Math.abs(n) > 3600) invalid()
        return ((n % 360) + 360) % 360 / 60
      }
      if (percentage) n /= 100
      else if (i < 3) {
        if (hsl) invalid()
        n /= 255
      }
      if (n < 0 || n > 1) invalid()
      return n
    })
    if (hsl) {
      const [h, saturation, light, alpha] = values
      const a = saturation * Math.min(light, 1 - light)
      values = [0, 8, 4].map(offset => {
        const k = (offset + 2 * h) % 12
        return light - a * Math.max(-1, Math.min(1, k - 3, 9 - k))
      })
      values.push(alpha)
    }
    channels = values.map(n => Math.round(n * 255))
  }
  if (channels[0] === 255 && channels[1] === 81 && channels[2] === 75) invalid()
  return { hex: '#' + channels.map(n => n.toString(16).padStart(2, '0')).join(''), rgba: channels.map(n => n / 255) }
}

function over(ink: number[], bg: number[]) {
  return ink.slice(0, 3).map((v, i) => v * ink[3] + bg[i] * (1 - ink[3]))
}
function luminance(rgb: number[]) {
  const [r, g, b] = rgb.map(c => c <= .04045 ? c / 12.92 : ((c + .055) / 1.055) ** 2.4)
  return .2126 * r + .7152 * g + .0722 * b
}
function palette(mode: 'light' | 'dark', value: unknown): Palette {
  const fields = object(value)
  if (Object.keys(fields).length !== contract.tokens.length) invalid()
  const colors = Object.fromEntries(contract.tokens.map(k => [k, paint(fields[k])]))
  for (const [k, v] of Object.entries(contract.fixed[mode])) if (colors[k].hex !== v) invalid()
  for (const k of contract.opaque) if (colors[k].rgba[3] !== 1) invalid()
  for (const { ink, base, layer, min } of contract.contrast) {
    const bg = layer ? over(colors[layer].rgba, colors[base].rgba) : colors[base].rgba
    const a = luminance(over(colors[ink].rgba, bg))
    const b = luminance(bg)
    if ((Math.max(a, b) + .05) / (Math.min(a, b) + .05) < min) invalid()
  }
  return Object.fromEntries(contract.tokens.map(k => [k, colors[k].hex]))
}

function validateHomePage(value: unknown): HomePageTheme {
  const fields = object(value)
  const out: HomePageTheme = {}
  const allowed = ['variant', 'headline', 'subtitle', 'formTitle', 'notice', 'showGlobe', 'showStatus', 'showAnnouncements', 'sections', 'highlights']
  for (const [k, v] of Object.entries(fields)) {
    if (!allowed.includes(k)) invalid()
    if (k === 'variant') out.variant = enumValue<HomeVariant>(v, contract.pages.home.variants)
    else if (k === 'headline') out.headline = safeText(v, 48)
    else if (k === 'subtitle') out.subtitle = safeText(v, 96)
    else if (k === 'formTitle') out.formTitle = safeText(v, 32)
    else if (k === 'notice') out.notice = safeText(v, 120)
    else if (k === 'showGlobe') out.showGlobe = strictBool(v)
    else if (k === 'showStatus') out.showStatus = strictBool(v)
    else if (k === 'showAnnouncements') out.showAnnouncements = strictBool(v)
    else if (k === 'sections') out.sections = uniqueEnums<HomeSection>(v, contract.pages.home.sections, 'access')
    else if (k === 'highlights') {
      if (!Array.isArray(v) || v.length === 0 || v.length > contract.pages.home.maxHighlights) invalid()
      out.highlights = v.map(item => {
        const obj = object(item)
        if (Object.keys(obj).some(ik => !['title', 'description', 'icon'].includes(ik))) invalid()
        const h: ThemeHighlight = { title: safeText(obj.title, 32), description: safeText(obj.description, 80) }
        if ('icon' in obj) h.icon = enumValue<IconName>(obj.icon, contract.pages.icons)
        return h
      })
    }
  }
  return out
}

function validatePortalPage(value: unknown): PortalPageTheme {
  const fields = object(value)
  const out: PortalPageTheme = {}
  const allowed = ['dashboardVariant', 'navStyle', 'welcomeTitle', 'welcomeSubtitle', 'notice', 'showGlobe', 'showStatus', 'showAnnouncements', 'showSecurity', 'sections', 'quickLinks']
  for (const [k, v] of Object.entries(fields)) {
    if (!allowed.includes(k)) invalid()
    if (k === 'dashboardVariant') out.dashboardVariant = enumValue<PortalDashboardVariant>(v, contract.pages.portal.dashboardVariants)
    else if (k === 'navStyle') out.navStyle = enumValue<PortalNavStyle>(v, contract.pages.portal.navStyles)
    else if (k === 'welcomeTitle') out.welcomeTitle = safeText(v, 48)
    else if (k === 'welcomeSubtitle') out.welcomeSubtitle = safeText(v, 96)
    else if (k === 'notice') out.notice = safeText(v, 120)
    else if (k === 'showGlobe') out.showGlobe = strictBool(v)
    else if (k === 'showStatus') out.showStatus = strictBool(v)
    else if (k === 'showAnnouncements') out.showAnnouncements = strictBool(v)
    else if (k === 'showSecurity') out.showSecurity = strictBool(v)
    else if (k === 'sections') out.sections = uniqueEnums<PortalSection>(v, contract.pages.portal.sections)
    else if (k === 'quickLinks') {
      if (!Array.isArray(v) || v.length === 0 || v.length > contract.pages.portal.maxQuickLinks) invalid()
      out.quickLinks = v.map(item => {
        const obj = object(item)
        if (Object.keys(obj).some(ik => !['label', 'href', 'icon'].includes(ik))) invalid()
        const q: ThemeQuickLink = {
          label: safeText(obj.label, 24),
          href: enumValue(obj.href, contract.pages.portalHrefs),
        }
        if ('icon' in obj) q.icon = enumValue<IconName>(obj.icon, contract.pages.icons)
        return q
      })
    }
  }
  return out
}

function validateAdminPage(value: unknown): AdminPageTheme {
  const fields = object(value)
  const out: AdminPageTheme = {}
  const allowed = ['shellVariant', 'overviewVariant', 'headerBadge', 'bannerTitle', 'bannerSubtitle', 'notice', 'showHero', 'showBadges', 'sections']
  for (const [k, v] of Object.entries(fields)) {
    if (!allowed.includes(k)) invalid()
    if (k === 'shellVariant') out.shellVariant = enumValue<AdminShellVariant>(v, contract.pages.admin.shellVariants)
    else if (k === 'overviewVariant') out.overviewVariant = enumValue<AdminOverviewVariant>(v, contract.pages.admin.overviewVariants)
    else if (k === 'headerBadge') out.headerBadge = safeText(v, 20)
    else if (k === 'bannerTitle') out.bannerTitle = safeText(v, 48)
    else if (k === 'bannerSubtitle') out.bannerSubtitle = safeText(v, 96)
    else if (k === 'notice') out.notice = safeText(v, 120)
    else if (k === 'showHero') out.showHero = strictBool(v)
    else if (k === 'showBadges') out.showBadges = strictBool(v)
    else if (k === 'sections') out.sections = uniqueEnums<AdminSection>(v, contract.pages.admin.sections)
  }
  return out
}

export function validateTheme(value: unknown): Theme {
  const input = object(value)
  if (Object.keys(input).some(k => !['areas', 'light', 'dark', 'layout', 'mark', 'pages'].includes(k))) invalid()
  const theme: Theme = { light: palette('light', input.light), dark: palette('dark', input.dark), layout: {} }
  if ('areas' in input) {
    const raw = uniqueEnums<ThemeArea>(input.areas, contract.areas)
    theme.areas = (contract.areas as ThemeArea[]).filter(a => raw.includes(a))
  }
  if ('layout' in input) {
    for (const [k, n] of Object.entries(object(input.layout))) {
      if (!Object.hasOwn(contract.layout, k)) invalid()
      const [min, max] = contract.layout[k as keyof typeof contract.layout]
      if (typeof n !== 'number' || !Number.isInteger(n) || n < min || n > max) invalid()
      theme.layout[k] = n
    }
  }
  if ('mark' in input) {
    const mark = object(input.mark)
    if (Object.keys(mark).length !== 3 || typeof mark.path !== 'string' || !/^M[0-9MLHVQCZ., -]{2,511}$/.test(mark.path)) invalid()
    const fields = mark.path.replaceAll(',', ' ').trim().split(/ +/)
    const arity: Record<string, number> = { M: 2, L: 2, Q: 4, C: 6, H: 1, V: 1, Z: 0 }
    for (let i = 0; i < fields.length;) {
      const count = arity[fields[i++]]
      if (count === undefined || i + count > fields.length) invalid()
      for (let j = 0; j < count; j++) {
        const s = fields[i++]
        if (!/^-?(?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+)$/.test(s) || Number(s) < 0 || Number(s) > 24) invalid()
      }
    }
    theme.mark = { path: mark.path, fill: paint(mark.fill).hex, stroke: paint(mark.stroke).hex }
  }
  if ('pages' in input) {
    const allowedAreas = theme.areas ?? (contract.areas as ThemeArea[])
    const pagesObj = object(input.pages)
    const pages: ThemePages = {}
    for (const [area, cfg] of Object.entries(pagesObj)) {
      if (!allowedAreas.includes(area as ThemeArea)) invalid()
      if (area === 'home') pages.home = validateHomePage(cfg)
      else if (area === 'portal') pages.portal = validatePortalPage(cfg)
      else if (area === 'admin') pages.admin = validateAdminPage(cfg)
      else invalid()
    }
    theme.pages = pages
  }
  return theme
}
