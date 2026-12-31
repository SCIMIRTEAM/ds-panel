import type { IconName } from '../ui/icons'
import type { Tab } from '../ui/SpotlightNav.vue'
import { adminPath } from '../site/settings'

type Page = { label: string; title?: string; tab?: Tab }

type NavItem = Page & {
  path: string
  icon: IconName
  tab: Tab
  permissions?: string[]
}

export const groups: { label: string; items: NavItem[] }[] = [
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
  {
    label: '管理后台 · 运营',
    items: [
      { path: '/admin/overview', label: '运营总览', title: '管理概览', icon: 'chart', tab: 'overview', permissions: ['overview.read'] },
      { path: '/admin/orders', label: '订单管理', icon: 'receipt', tab: 'shop', permissions: ['order.summary'] },
      { path: '/admin/ledger', label: '账本与对账', icon: 'ledger', tab: 'user', permissions: ['ledger.reconcile'] },
      { path: '/admin/payments', label: '支付与退款', title: '支付与退款查账', icon: 'payment', tab: 'shop', permissions: ['refund.review'] },
      { path: '/admin/tickets', label: '客服工单', title: '客服工单队列', icon: 'ticket', tab: 'ticket', permissions: ['ticket.reply', 'ticket.manage'] },
      { path: '/admin/announcements', label: '公告管理', icon: 'megaphone', tab: 'user', permissions: ['content.manage'] },
    ],
  },
  {
    label: '管理后台 · 资源',
    items: [
      { path: '/admin/products', label: '商品管理', icon: 'package', tab: 'server', permissions: ['catalog.manage'] },
      { path: '/admin/upstreams', label: '上游账号', title: '上游账号管理', icon: 'cloud', tab: 'server', permissions: ['catalog.manage'] },
      { path: '/admin/services', label: '实例与处置', title: '实例与上游处置', icon: 'layers', tab: 'server', permissions: ['delivery.read', 'refund.review'] },
    ],
  },
  {
    label: '管理后台 · 系统',
    items: [
      { path: '/admin/plugins', label: '插件宿主', title: '插件宿主管理', icon: 'plug', tab: 'user', permissions: ['extensions.manage'] },
      { path: '/admin/domains', label: '域名与证书', title: '站点域名与 HTTPS', icon: 'globe', tab: 'user', permissions: ['site.manage'] },
      { path: adminPath('settings'), label: '站点设置', title: '站点设置', icon: 'sliders', tab: 'user', permissions: ['site.manage'] },
      { path: '/admin/upgrade', label: '系统升级', title: '系统升级与版本', icon: 'download', tab: 'user', permissions: ['site.manage'] },
      { path: '/admin', label: '管理后台', icon: 'users', tab: 'user', permissions: ['users.read'] },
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
