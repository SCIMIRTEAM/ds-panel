import type { ThemeArea } from '../portal/adminPath'
import type { IconName } from '../ui/icons'
import type {
  AdminOverviewVariant, AdminSection, AdminShellVariant, HomeSection, HomeVariant,
  PortalDashboardVariant, PortalNavStyle, PortalSection, Theme, ThemeHighlight, ThemeQuickLink,
} from './validate'

export const themeAreas: readonly {
  key: ThemeArea
  label: string
  shortLabel: string
  icon: IconName
  hint: string
  defaultSummary: string
}[] = [
  {
    key: 'home',
    label: '首页主题',
    shortLabel: '首页',
    icon: 'globe',
    hint: '作用于未登录时的登录、注册与找回密码等访客页。',
    defaultSummary: '分栏展示、点阵地球与公开公告',
  },
  {
    key: 'portal',
    label: '用户中心主题',
    shortLabel: '用户中心',
    icon: 'layers',
    hint: '作用于用户登录后的概览、商城、订单、服务器与个人中心页面。',
    defaultSummary: '左侧导航、卡片概览与快捷操作',
  },
  {
    key: 'admin',
    label: '管理后台主题',
    shortLabel: '管理后台',
    icon: 'shield',
    hint: '作用于管理后台的运营总览及各项系统管理页面。',
    defaultSummary: '侧边菜单、运营横幅与六宫格指标',
  },
]

export const areaLabels: Record<ThemeArea, string> = {
  home: '首页',
  portal: '用户中心',
  admin: '管理后台',
}

export const homeVariantLabels: Record<HomeVariant, string> = {
  split: '左右分栏（默认）',
  'split-reverse': '右图左表分栏',
  centered: '居中卡片',
  stacked: '顶部横幅堆叠',
}

export const portalDashboardLabels: Record<PortalDashboardVariant, string> = {
  bento: '网格卡片（默认）',
  banner: '通栏横幅',
  compact: '紧凑三列',
}

export const portalNavLabels: Record<PortalNavStyle, string> = {
  sidebar: '左侧导航（默认）',
  'sidebar-right': '右侧导航',
  'compact-sidebar': '紧凑侧栏',
}

export const adminShellLabels: Record<AdminShellVariant, string> = {
  default: '标准工作区（默认）',
  tinted: '色带区分工作区',
  compact: '紧凑高密工作区',
}

export const adminOverviewLabels: Record<AdminOverviewVariant, string> = {
  grid: '三列指标卡（默认）',
  'two-col': '双列宽指标卡',
  list: '单列清单视图',
}

export function formatThemeAreas(areas?: string[]): string {
  if (!areas?.length || areas.length === 3) return '三区通用'
  return areas.map(a => areaLabels[a as ThemeArea] ?? a).join('、')
}

export type ResolvedHomeTheme = {
  variant: HomeVariant
  headline?: string
  subtitle: string
  formTitle?: string
  notice?: string
  showGlobe: boolean
  showStatus: boolean
  showAnnouncements: boolean
  sections: HomeSection[]
  highlights: ThemeHighlight[]
}

export type ResolvedPortalTheme = {
  dashboardVariant: PortalDashboardVariant
  navStyle: PortalNavStyle
  welcomeTitle?: string
  welcomeSubtitle?: string
  notice?: string
  showGlobe: boolean
  showStatus: boolean
  showAnnouncements: boolean
  showSecurity: boolean
  sections: PortalSection[]
  quickLinks: ThemeQuickLink[]
}

export type ResolvedAdminTheme = {
  shellVariant: AdminShellVariant
  overviewVariant: AdminOverviewVariant
  headerBadge?: string
  bannerTitle?: string
  bannerSubtitle?: string
  notice?: string
  showHero: boolean
  showBadges: boolean
  sections: AdminSection[]
}

const defaultHomeSections: HomeSection[] = ['notice', 'access', 'highlights', 'announcements']
const defaultPortalSections: PortalSection[] = ['hero', 'status', 'slots', 'announcements', 'security']
const defaultAdminSections: AdminSection[] = ['orders', 'ledger', 'jobs', 'operations', 'tickets', 'announcements']

export function resolveHomeTheme(theme?: Theme): ResolvedHomeTheme {
  const h = theme?.pages?.home
  return {
    variant: h?.variant ?? 'split',
    headline: h?.headline,
    subtitle: h?.subtitle ?? '云服务控制台',
    formTitle: h?.formTitle,
    notice: h?.notice,
    showGlobe: h?.showGlobe ?? true,
    showStatus: h?.showStatus ?? true,
    showAnnouncements: h?.showAnnouncements ?? true,
    sections: h?.sections ?? defaultHomeSections,
    highlights: h?.highlights ?? [],
  }
}

export function resolvePortalTheme(theme?: Theme): ResolvedPortalTheme {
  const p = theme?.pages?.portal
  return {
    dashboardVariant: p?.dashboardVariant ?? 'bento',
    navStyle: p?.navStyle ?? 'sidebar',
    welcomeTitle: p?.welcomeTitle,
    welcomeSubtitle: p?.welcomeSubtitle,
    notice: p?.notice,
    showGlobe: p?.showGlobe ?? true,
    showStatus: p?.showStatus ?? true,
    showAnnouncements: p?.showAnnouncements ?? true,
    showSecurity: p?.showSecurity ?? true,
    sections: p?.sections ?? defaultPortalSections,
    quickLinks: p?.quickLinks ?? [],
  }
}

export function resolveAdminTheme(theme?: Theme): ResolvedAdminTheme {
  const a = theme?.pages?.admin
  return {
    shellVariant: a?.shellVariant ?? 'default',
    overviewVariant: a?.overviewVariant ?? 'grid',
    headerBadge: a?.headerBadge,
    bannerTitle: a?.bannerTitle,
    bannerSubtitle: a?.bannerSubtitle,
    notice: a?.notice,
    showHero: a?.showHero ?? true,
    showBadges: a?.showBadges ?? true,
    sections: a?.sections ?? defaultAdminSections,
  }
}
