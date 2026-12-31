export const DEFAULT_ADMIN_PATH = '/admin'

const ADMIN_PATH_PATTERN = /^\/[A-Za-z0-9_-]{2,32}$/

const RESERVED_ADMIN_PATHS = new Set([
  '/api',
  '/install',
  '/login',
  '/register',
  '/recover',
  '/home',
  '/account',
  '/shop',
  '/orders',
  '/services',
  '/tickets',
  '/wallet',
  '/assets',
  '/healthz',
  '/readyz',
  '/metrics',
  '/checkout',
  '/mark.svg',
  '/mode.js',
  '/.well-known',
])

export type AdminPathErrorCode = '' | 'bad_admin_path' | 'admin_path_reserved'

export function validateAdminPath(raw: string): AdminPathErrorCode {
  if (RESERVED_ADMIN_PATHS.has(raw.toLowerCase())) return 'admin_path_reserved'
  if (!ADMIN_PATH_PATTERN.test(raw)) return 'bad_admin_path'
  return ''
}

export const adminPathErrors: Record<Exclude<AdminPathErrorCode, ''>, string> = {
  bad_admin_path: '后台路径须以 / 开头，长度 2 至 32 位（不含 /），仅允许字母、数字、- 和 _。',
  admin_path_reserved: '该路径为系统保留路径，请更换其他后台路径。',
}

export function isAdminEntry(): boolean {
  return Boolean(document.documentElement.dataset.adminPath)
}

export function getAdminPath(): string {
  const injected = document.documentElement.dataset.adminPath
  if (injected && !validateAdminPath(injected)) return injected
  return DEFAULT_ADMIN_PATH
}

export function adminHref(sub = '', prefix = getAdminPath()): string {
  if (!sub) return prefix
  return prefix + (sub.startsWith('/') ? sub : '/' + sub)
}

export function adminSubpath(pathname: string, prefix = getAdminPath()): string | null {
  if (pathname === prefix) return ''
  if (pathname.startsWith(prefix + '/')) return pathname.slice(prefix.length)
  return null
}
