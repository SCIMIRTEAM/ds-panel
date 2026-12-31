import { adminHref, adminSubpath, getAdminPath, isAdminEntry } from '../shared/adminPath'

export type ThemeArea = 'home' | 'portal' | 'admin'

export function adminPrefix(): string {
  return getAdminPath()
}

export function adminPath(sub = ''): string {
  return adminHref(sub)
}

export function isAdminPath(pathname = location.pathname): boolean {
  return isAdminEntry() || adminSubpath(pathname) !== null
}

export function isHomePath(pathname = location.pathname): boolean {
  return pathname === '/login' || pathname === '/register' || pathname === '/recover'
}

export function currentThemeArea(pathname = location.pathname): ThemeArea {
  if (isAdminPath(pathname)) return 'admin'
  if (isHomePath(pathname)) return 'home'
  return 'portal'
}
