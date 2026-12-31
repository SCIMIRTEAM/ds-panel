import { ref } from 'vue'

export type AssetKind = 'logo-light' | 'logo-dark' | 'favicon'

export type SiteSettings = {
  name: string
  subtitle: string
  description: string
  logoLight: string
  logoDark: string
  favicon: string
  footer: string
  icp: string
  contactEmail: string
  contactQQ: string
  contactTelegram: string
  contactPhone: string
  seoTitle: string
  seoDescription: string
  seoKeywords: string
  language: string
  timezone: string
  currency: string
  currencySymbol: string
  revision: number
}

export const ADMIN_PREFIX = '/admin'
export const ADMIN_API_BASE = 'admin/site-settings'

export function adminPath(suffix = '') {
  const clean = suffix.replace(/^\/+/, '')
  return clean ? ADMIN_PREFIX + '/' + clean : ADMIN_PREFIX
}

export function isAdminPath(path: string) {
  return path === ADMIN_PREFIX || path.startsWith(ADMIN_PREFIX + '/')
}

export const DEFAULT_SITE_SETTINGS: SiteSettings = {
  name: 'DS-Panel',
  subtitle: '',
  description: '',
  logoLight: '',
  logoDark: '',
  favicon: '',
  footer: '',
  icp: '',
  contactEmail: '',
  contactQQ: '',
  contactTelegram: '',
  contactPhone: '',
  seoTitle: '',
  seoDescription: '',
  seoKeywords: '',
  language: 'zh-CN',
  timezone: 'Asia/Shanghai',
  currency: 'CNY',
  currencySymbol: '¥',
  revision: 1,
}

const currencySymbols: Record<string, string> = {
  CNY: '¥', USD: '$', EUR: '€', HKD: 'HK$', JPY: '¥', KRW: '₩', SGD: 'S$', GBP: '£', TWD: 'NT$',
}

export const assetKinds: AssetKind[] = ['logo-light', 'logo-dark', 'favicon']

export const siteInfo = ref<SiteSettings>({ ...DEFAULT_SITE_SETTINGS })
export const siteLoaded = ref(false)

const stringKeys = [
  'name', 'subtitle', 'description', 'logoLight', 'logoDark', 'favicon', 'footer', 'icp',
  'contactEmail', 'contactQQ', 'contactTelegram', 'contactPhone', 'seoTitle', 'seoDescription',
  'seoKeywords', 'language', 'timezone', 'currency', 'currencySymbol',
] as const

export function normalizeSiteSettings(input: unknown): SiteSettings | null {
  if (!input || typeof input !== 'object') return null
  const outer = input as Record<string, unknown>
  const raw = outer.settings && typeof outer.settings === 'object'
    ? outer.settings as Record<string, unknown> : outer
  if (typeof raw.name !== 'string') return null
  const next: SiteSettings = { ...DEFAULT_SITE_SETTINGS }
  for (const key of stringKeys) {
    if (typeof raw[key] === 'string') next[key] = raw[key] as string
  }
  next.name = next.name.trim() || DEFAULT_SITE_SETTINGS.name
  next.language = next.language === 'zh-TW' ? 'zh-TW' : 'zh-CN'
  next.timezone = next.timezone || DEFAULT_SITE_SETTINGS.timezone
  next.currency = next.currency || DEFAULT_SITE_SETTINGS.currency
  next.revision = typeof raw.revision === 'number' && Number.isFinite(raw.revision)
    ? raw.revision : DEFAULT_SITE_SETTINGS.revision
  return next
}

export function siteAssetUrl(kind: AssetKind, value: string, revision?: number) {
  if (!value) return ''
  const v = revision ?? value
  if (value.startsWith('/site-assets/')) {
    return value.includes('?') ? value : `${value}?v=${encodeURIComponent(String(v))}`
  }
  if (value.startsWith('/') && !value.includes('..')) return value
  return `/site-assets/${kind}?v=${encodeURIComponent(String(v))}`
}

export function defaultCurrencySymbol(currency: string) {
  return currencySymbols[currency] || currency
}

export function currencySymbol(currency = siteInfo.value.currency) {
  const code = currency.trim().toUpperCase()
  const siteCurrency = siteInfo.value.currency.trim().toUpperCase()
  if (code && code === siteCurrency) {
    return siteInfo.value.currencySymbol.trim() || defaultCurrencySymbol(code)
  }
  return defaultCurrencySymbol(code || siteCurrency)
}

export function siteLocale() {
  return siteInfo.value.language === 'zh-TW' ? 'zh-TW' : 'zh-CN'
}

export function formatDateTime(value: string) {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  try {
    return date.toLocaleString(siteLocale(), { hour12: false, timeZone: siteInfo.value.timezone })
  } catch {
    return date.toLocaleString(siteLocale(), { hour12: false })
  }
}

export function formatDate(value: string) {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value.slice(0, 10)
  try {
    return date.toLocaleDateString('sv-SE', { timeZone: siteInfo.value.timezone })
  } catch {
    return date.toLocaleDateString('sv-SE')
  }
}

export function formatNumber(value: number, options?: Intl.NumberFormatOptions) {
  return new Intl.NumberFormat(siteLocale(), {
    minimumFractionDigits: 2, maximumFractionDigits: 2, ...options,
  }).format(value)
}

function upsertMeta(name: string, content: string) {
  let meta = document.querySelector<HTMLMetaElement>(`meta[name="${name}"]`)
  if (!content) {
    meta?.remove()
    return
  }
  if (!meta) {
    meta = document.createElement('meta')
    meta.name = name
    document.head.appendChild(meta)
  }
  meta.content = content
}

export function applySiteDocument() {
  const s = siteInfo.value
  document.documentElement.lang = s.language === 'zh-TW' ? 'zh-TW' : 'zh-CN'
  let icon = document.querySelector<HTMLLinkElement>('link[rel~="icon"]')
  if (!icon) {
    icon = document.createElement('link')
    icon.rel = 'icon'
    document.head.appendChild(icon)
  }
  icon.href = siteAssetUrl('favicon', s.favicon, s.revision) || '/mark.svg'
  upsertMeta('description', s.seoDescription.trim() || s.description.trim())
  upsertMeta('keywords', s.seoKeywords.trim())
}

export function applySiteSettings(input: unknown, fromServer = true) {
  const next = normalizeSiteSettings(input)
  if (!next) return false
  siteInfo.value = next
  if (fromServer) siteLoaded.value = true
  applySiteDocument()
  return true
}

export function syncSessionSite(state: { timezone?: string; currency?: string }) {
  if (siteLoaded.value) return
  const nextCurrency = state.currency || siteInfo.value.currency
  siteInfo.value = {
    ...siteInfo.value,
    timezone: state.timezone || siteInfo.value.timezone,
    currency: nextCurrency,
    currencySymbol: nextCurrency !== siteInfo.value.currency
      ? defaultCurrencySymbol(nextCurrency)
      : siteInfo.value.currencySymbol,
  }
}

export function displaySiteName(fallback = '') {
  return siteLoaded.value ? siteInfo.value.name : (fallback || siteInfo.value.name)
}

export function siteDocumentTitle(pageLabel = '', fallback = '') {
  const seo = siteInfo.value.seoTitle.trim()
  if (seo) return seo
  const name = displaySiteName(fallback)
  return pageLabel ? pageLabel + ' · ' + name : name
}

export async function loadPublicSite() {
  try {
    const response = await fetch('/api/v1/site', {
      method: 'GET', credentials: 'same-origin', cache: 'no-store', redirect: 'error',
    })
    if (!response.ok) return false
    return applySiteSettings(await response.json(), true)
  } catch {
    return false
  }
}
