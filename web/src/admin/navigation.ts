import type { NavGroup, Page } from '../portal/navigation'
import { adminHref, adminSubpath } from '../shared/adminPath'

export function adminGroups(prefix: string): NavGroup[] {
  return [
    {
      label: '管理后台 · 运营',
      items: [
        { path: adminHref('/overview', prefix), label: '运营总览', title: '管理概览', icon: 'chart', tab: 'overview', permissions: ['overview.read'] },
        { path: adminHref('/orders', prefix), label: '订单管理', icon: 'receipt', tab: 'shop', permissions: ['order.summary'] },
        { path: adminHref('/ledger', prefix), label: '账本与对账', icon: 'ledger', tab: 'user', permissions: ['ledger.reconcile'] },
        { path: adminHref('/payments', prefix), label: '支付与退款', title: '支付与退款查账', icon: 'payment', tab: 'shop', permissions: ['refund.review'] },
        { path: adminHref('/tickets', prefix), label: '客服工单', title: '客服工单队列', icon: 'ticket', tab: 'ticket', permissions: ['ticket.reply', 'ticket.manage'] },
        { path: adminHref('/announcements', prefix), label: '公告管理', icon: 'megaphone', tab: 'user', permissions: ['content.manage'] },
      ],
    },
    {
      label: '管理后台 · 资源',
      items: [
        { path: adminHref('/products', prefix), label: '商品管理', icon: 'package', tab: 'server', permissions: ['catalog.manage'] },
        { path: adminHref('/upstreams', prefix), label: '上游账号', title: '上游账号管理', icon: 'cloud', tab: 'server', permissions: ['catalog.manage'] },
        { path: adminHref('/services', prefix), label: '实例与处置', title: '实例与上游处置', icon: 'layers', tab: 'server', permissions: ['delivery.read', 'refund.review'] },
      ],
    },
    {
      label: '管理后台 · 系统',
      items: [
        { path: adminHref('/plugins', prefix), label: '插件宿主', title: '插件宿主管理', icon: 'plug', tab: 'user', permissions: ['extensions.manage'] },
        { path: adminHref('/domains', prefix), label: '域名与证书', title: '站点域名与 HTTPS', icon: 'globe', tab: 'user', permissions: ['site.manage'] },
        { path: adminHref('/settings', prefix), label: '站点设置', title: '站点设置', icon: 'sliders', tab: 'user', permissions: ['site.manage'] },
        { path: adminHref('/upgrade', prefix), label: '系统升级', title: '系统升级与版本', icon: 'download', tab: 'user', permissions: ['site.manage'] },
        { path: adminHref('/admin-path', prefix), label: '后台路径', title: '后台路径设置', icon: 'lock', tab: 'user', permissions: ['site.manage'] },
        { path: adminHref('', prefix), label: '管理后台', icon: 'users', tab: 'user', permissions: ['users.read'] },
      ],
    },
  ]
}

export function adminPage(pathname: string, prefix: string): Page | undefined {
  const sub = adminSubpath(pathname, prefix)
  if (sub === null) return undefined
  if (sub === '/login') return { label: '管理后台登录' }
  return adminGroups(prefix).flatMap(g => g.items).find(item => item.path === pathname)
}

export function firstAdminHref(permissions: string[], prefix: string): string | undefined {
  const has = (p: string) => permissions.includes(p)
  const items = adminGroups(prefix).flatMap(g => g.items)
  const preferred = [
    adminHref('/overview', prefix),
    adminHref('', prefix),
  ]
  for (const target of preferred) {
    const item = items.find(i => i.path === target)
    if (item && (!item.permissions || item.permissions.some(has))) return item.path
  }
  const fallback = items.find(i => !i.permissions || i.permissions.some(has))
  return fallback?.path
}

export function canAccessAdminSubpath(sub: string, permissions: string[]): boolean {
  const has = (p: string) => permissions.includes(p)
  switch (sub) {
    case '': return has('users.read')
    case '/overview': return has('overview.read')
    case '/orders': return has('order.summary')
    case '/ledger': return has('ledger.reconcile')
    case '/payments': return has('refund.review')
    case '/tickets': return has('ticket.reply') || has('ticket.manage')
    case '/announcements': return has('content.manage')
    case '/products':
    case '/upstreams': return has('catalog.manage')
    case '/services': return has('delivery.read') || has('refund.review')
    case '/plugins': return has('extensions.manage')
    case '/domains':
    case '/settings':
    case '/upgrade':
    case '/admin-path': return has('site.manage')
    default: return false
  }
}
