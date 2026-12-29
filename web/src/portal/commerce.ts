import { session } from './api'

export const cycles = { month: '月付', quarter: '季付', year: '年付' }
export const states = { unpaid: '待支付', paid: '已付款', refunded: '已冲正', cancelled: '已取消', expired: '已过期' }
export const deliveryStates: Record<string, string> = {
  not_required: '无需交付', waiting: '待交付', processing: '交付处理中',
  succeeded: '已交付', failed: '交付失败', uncertain: '交付核对中',
}
export const serviceStatuses = {
  provisioning: '开通中', active: '运行中', suspended: '已暂停',
  terminating: '终止中', terminated: '已终止', unknown: '待核对',
} as const
export const suspendReasons: Record<string, string> = {
  overdue: '欠费暂停', risk_control: '风控暂停', admin_hold: '管理暂停', user_request: '自主暂停',
}
export const opActions: Record<string, string> = {
  provision: '开通', renew: '续费', suspend: '暂停', resume: '恢复', terminate: '终止',
}
export const opStates: Record<string, string> = {
  queued: '排队中', running: '执行中', pending: '异步处理中', checking: '对查核对中',
  uncertain: '结果不明', succeeded: '已完成', rejected: '已拒绝', manual: '待人工处置', refunded: '已退款',
}
export const mockModes: Record<string, string> = {
  immediate: '立即成功', delayed: '延迟完成', quota_exceeded: '额度不足',
  disconnect: '已受理但断连', out_of_order: '乱序同步',
}
export const publications = { draft: '草稿', published: '已上架', offline: '已下架', archived: '已归档' }

export type Price = {
  cycle: keyof typeof cycles; amountMinor: string; renewMinor: string
  currency: string; revision: number; validFrom: string
}
export type Snapshot = Price & {
  productId: string; name: string; sku: string; options: Record<string, string>
  productVersion: number; mappingRevision: number; expiresAt: string
  serviceId?: string; serviceNo?: string; previousExpiresAt?: string; targetPeriodEnd?: string
}
export type Quote = { id: string; snapshot: Snapshot }
export type Order = {
  kind: 'purchase' | 'renew' | 'topup'; deliveryState: string; id: string; orderNo: string; name: string; version: number; userId?: string
  amountMinor: string; currency: string; payState: keyof typeof states
  createdAt: string; expiresAt: string; snapshot?: Snapshot
}
export type Upstream = { id: string; name: string; pluginId?: string; status: 'enabled' | 'disabled'; syncMinutes?: number; version: number }
export type MockState = {
  mode: keyof typeof mockModes; delaySeconds: number; supportsResume: boolean; supportsLookup: boolean; unknownStatus: boolean
  virtualNow: string; clockOffsetSeconds: number; instanceCount: number; operationCount: number
}
export type CapabilitySet = {
  adapterVersion: string; cycles: string[]; provision: boolean; renew: boolean; suspend: boolean; resume: boolean
  terminate: boolean; syncStatus: boolean; idempotent: boolean; asyncQuery: boolean
}
export type UpstreamSummary = {
  id: string; name: string; pluginId: string; status: 'enabled' | 'disabled'; syncMinutes: number
  version: number; serviceCount: number; capabilities?: CapabilitySet; mock?: MockState
}
export type OperationSummary = {
  id: string; action: string; state: string; errorCode?: string; safeMessage?: string; attempts: number
}
export type OperationEvent = {
  id: string; kind: string; outcome?: string; errorCode?: string; message: string; actor?: string
  evidence?: Record<string, unknown>; occurredAt: string
}
export type Intervention = {
  id: string; actor: string; action: string; reason: string; evidence: string; remoteId?: string
  requestId: string; createdAt: string
}
export type Operation = {
  id: string; serviceId: string; serviceNo: string; serviceName: string; serviceStatus: string
  accountId: string; accountName: string; pluginId: string; orderId?: string; orderNo?: string
  orderPayState?: string; orderDeliveryState?: string; action: string; requestKey: string
  adapterVersion: string; remoteId?: string; remoteTaskId?: string; state: string; expectedVersion: number
  reasonCode?: string; intentId?: string; resultOutcome?: string; errorCode?: string; safeMessage?: string
  attempts: number; lookupAttempts: number; firstSentAt?: string; nextCheckAt: string
  completedAt?: string; createdAt: string; events?: OperationEvent[]; interventions?: Intervention[]
}
export type Service = {
  id: string; serviceNo: string; userId?: string; originOrderId: string; productId: string
  accountId?: string; accountName?: string; pluginId?: string; remoteId?: string; name: string
  cycle: keyof typeof cycles; options: Record<string, string>; status: keyof typeof serviceStatuses
  lastTrustedStatus: keyof typeof serviceStatuses; rawRemoteStatus?: string; suspendReason?: string
  expiresAt?: string; remoteRevision: number; observedAt?: string; lastChangeAt?: string; lastSyncAt?: string
  terminationIntentId?: string; terminationReason?: string; terminationRequestedAt?: string
  version: number; createdAt: string; activeOperation?: OperationSummary; operations?: Operation[]
}
export function serviceBadge(status: string): 'normal' | 'unpaid' | 'checking' | 'suspended' | 'terminated' {
  switch (status) {
    case 'active': return 'normal'
    case 'provisioning': return 'checking'
    case 'suspended': return 'suspended'
    case 'terminated': return 'terminated'
    default: return 'unpaid'
  }
}
export function opBadge(state: string): 'normal' | 'unpaid' | 'checking' | 'suspended' | 'terminated' {
  switch (state) {
    case 'succeeded': return 'normal'
    case 'queued': case 'running': case 'pending': case 'checking': return 'checking'
    case 'manual': case 'uncertain': return 'unpaid'
    case 'rejected': return 'terminated'
    default: return 'suspended'
  }
}
export type Product = {
  id: string; sku: string; name: string; version: number; status: keyof typeof publications
  optionsSchema: Record<string, string[]>; purchaseLimit: number; prices: Price[]
  mappings?: { accountId: string; remoteSku: string; optionMap: Record<string, string>; revision: number }[]
}
export type Catalog = { products: Product[]; accounts?: Upstream[] }

export function money(value: string, currency: string) {
  // Never pass minor units through a JS number, including for presentation.
  const sign = value.startsWith('-') ? '−' : ''
  if (sign) value = value.slice(1)
  const whole = zeroDecimals(currency)
  const digits = whole ? value : value.padStart(3, '0')
  const integer = whole ? digits : digits.slice(0, -2)
  const fraction = whole ? '' : '.' + digits.slice(-2)
  return currency + ' ' + sign + integer.replace(/\B(?=(\d{3})+(?!\d))/g, ',') + fraction
}
export function localDate(value: string) {
  return new Date(value).toLocaleString('zh-CN', { hour12: false, timeZone: session.value?.timezone })
}

export type Wallet = {
  currency: string; balanceMinor: string; heldMinor: string; availableMinor: string; frozen: boolean
  entries: { id: string; kind: 'topup' | 'purchase' | 'renew' | 'reversal'; deltaMinor: string; orderNo: string; postedAt: string }[]
}
export function zeroDecimals(currency: string) {
  return currency === 'JPY' || currency === 'KRW'
}
export function parseAmount(value: string, currency: string) {
  const whole = zeroDecimals(currency)
  if (!(whole ? /^[0-9]+$/ : /^[0-9]+(?:\.[0-9]{1,2})?$/).test(value)) return ''
  const [integer, fraction = ''] = value.split('.')
  const digits = (whole ? integer : integer + fraction.padEnd(2, '0')).replace(/^0+/, '')
  if (digits.length > 19 || (digits.length === 19 && digits > '9223372036854775807')) return ''
  return digits
}
