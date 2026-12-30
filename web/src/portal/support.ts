import type { Status } from '../ui/StatusBadge.vue'

export type Attachment = {
  id: string
  ticketId: string
  messageId: string
  filename: string
  mime: string
  bytes: number
  digest: string
  createdAt: string
}

export type TicketMessage = {
  id: string
  ticketId: string
  authorId: string
  authorName: string
  authorStaff: boolean
  visibility: 'public' | 'internal'
  body: string
  createdAt: string
  attachments?: Attachment[]
}

export type Ticket = {
  id: string
  ticketNo: string
  userId?: string
  userEmail?: string
  userName?: string
  orderId?: string
  orderNo?: string
  serviceId?: string
  serviceNo?: string
  serviceName?: string
  assigneeId?: string
  assigneeName?: string
  category: string
  priority: string
  subject: string
  state: string
  closedAt?: string
  lastMessageAt: string
  lastPublicMessageAt: string
  version: number
  createdAt: string
  updatedAt: string
  messages?: TicketMessage[]
}

export type StaffOption = {
  id: string
  name: string
  email: string
}

export type Announcement = {
  id: string
  title: string
  body: string
  audience: 'public' | 'authenticated'
  state: string
  pinned: boolean
  publishAt?: string
  expireAt?: string
  withdrawnAt?: string
  authorId?: string
  authorName?: string
  version: number
  createdAt: string
  updatedAt: string
}

export type AdminOverview = {
  mode: string
  currency: string
  version?: string
  upstreamConfigured: boolean
  paymentConfigured: boolean
  unpaidOrders: number
  pendingDeliveries: number
  ledgerFrozen: boolean
  suspenseBalanceMinor: string
  anomalyPayments: number
  manualRefunds: number
  backlogJobs: number
  reviewOutbox: number
  pendingOperations: number
  manualOperations: number
  activeServices: number
  unknownServices: number
  openTickets: number
  unassignedTickets: number
  totalOpenTickets: number
  activeAnnouncements: number
  scheduledAnnouncements: number
  publicAnnouncements: number
}

export const ticketStates: Record<string, string> = {
  open: '待受理',
  pending_support: '待客服处理',
  pending_user: '待用户回复',
  closed: '已关闭',
}

export const ticketCategories: Record<string, string> = {
  general: '常规咨询',
  billing: '账单与付款',
  technical: '技术与实例',
  abuse: '安全与合规',
}

export const ticketPriorities: Record<string, string> = {
  low: '低',
  normal: '普通',
  high: '高',
  urgent: '紧急',
}

export const announcementStates: Record<string, string> = {
  draft: '草稿',
  scheduled: '定时待发布',
  published: '生效中',
  withdrawn: '已撤回',
  expired: '已到期',
}

export const announcementAudiences: Record<string, string> = {
  public: '公开（含未登录访客）',
  authenticated: '仅已登录用户',
}

export function ticketBadge(state: string): Status {
  switch (state) {
    case 'open':
    case 'pending_support':
      return 'unpaid'
    case 'pending_user':
      return 'checking'
    case 'closed':
      return 'suspended'
    default:
      return 'checking'
  }
}

export function announcementBadge(state: string): Status {
  switch (state) {
    case 'published':
      return 'normal'
    case 'scheduled':
      return 'checking'
    case 'draft':
      return 'unpaid'
    case 'withdrawn':
      return 'terminated'
    default:
      return 'suspended'
  }
}

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`
  return `${(n / (1024 * 1024)).toFixed(2)} MiB`
}

export function toLocalDateTimeInput(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const pad = (v: number) => String(v).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

export function localInputToRFC3339(local: string): string {
  const trimmed = local.trim()
  if (!trimmed) return ''
  const d = new Date(trimmed)
  if (Number.isNaN(d.getTime())) return ''
  return d.toISOString()
}
