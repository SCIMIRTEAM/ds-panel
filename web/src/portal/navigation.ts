import type { IconName } from '../ui/icons'
import type { Tab } from '../ui/SpotlightNav.vue'

export type Page = { label: string; title?: string; tab?: Tab }

export type NavItem = Page & {
  path: string
  icon: IconName
  tab: Tab
  permissions?: string[]
}

export type NavGroup = { label: string; items: NavItem[] }

export const groups: NavGroup[] = [
  {
    label: '用户中心',
    items: [
      { path: '/home', label: '概览', title: '站点概览', icon: 'overview', tab: 'overview' },
      { path: '/services', label: '我的服务器', icon: 'server', tab: 'server' },
      { path: '/shop', label: '商城', icon: 'shop', tab: 'shop' },
      { path: '/wallet', label: '我的钱包', icon: 'wallet', tab: 'user' },
      { path: '/orders', label: '我的订单', icon: 'order', tab: 'shop' },
      { path: '/tickets', label: '我的工单', icon: 'ticket', tab: 'ticket' },
      { path: '/account', label: '个人中心', icon: 'user', tab: 'user' },
    ],
  },
]

const accessPages = [
  { path: '/login', label: '登录' },
  { path: '/register', label: '注册' },
  { path: '/recover', label: '找回密码' },
] as const
const pages = groups.flatMap(group => group.items)
const checkout = { label: '演示收银台', tab: 'shop', icon: 'payment' } as const

export function accountPage(path: string): Page | undefined {
  if (/^\/services\/[a-f0-9-]{36}$/.test(path)) return { label: '实例详情', title: '实例详情', tab: 'server' }
  if (path.startsWith('/checkout/demo/')) return checkout
  return pages.find(item => item.path === path) ?? accessPages.find(item => item.path === path)
}
