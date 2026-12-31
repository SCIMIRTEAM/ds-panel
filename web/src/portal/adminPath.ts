export const ADMIN_PREFIX = '/admin'

export type ThemeArea = 'home' | 'portal' | 'admin'

export function isAdminPath(pathname: string): boolean {
  return pathname === ADMIN_PREFIX || pathname.startsWith(ADMIN_PREFIX + '/')
}

export function adminPath(sub = ''): string {
  if (!sub) return ADMIN_PREFIX
  return ADMIN_PREFIX + (sub.startsWith('/') ? sub : '/' + sub)
}

export function isHomePath(pathname: string): boolean {
  return pathname === '/login' || pathname === '/register' || pathname === '/recover'
}

export function currentThemeArea(pathname = location.pathname): ThemeArea {
  if (isAdminPath(pathname)) return 'admin'
  if (isHomePath(pathname)) return 'home'
  return 'portal'
}
