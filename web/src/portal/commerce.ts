import { session } from './api'

export const cycles = { month: '月付', quarter: '季付', year: '年付' }
export const states = {
  unpaid: '待支付', paid: '已付款', refund_pending: '退款处理中', refunded: '已退款', cancelled: '已取消', expired: '已过期',
}
export const paymentStates: Record<string, string> = {
  pending: '待回调确认', succeeded: '已核验入账', failed: '支付失败',
  expired: '已过期', suspense: '异常款待核对', mismatch: '金额/币种不符',
}
export const anomalyReasons: Record<string, string> = {
  amount_mismatch: '金额不符', currency_mismatch: '币种不符',
  late_cancelled: '取消后晚到款', late_expired: '过期后晚到款', duplicate_payment: '同单第二笔真实来款',
}
export const refundStates: Record<string, string> = {
  pending: '退款处理中', succeeded: '已退款', failed: '退款失败', manual: '待人工核实',
}
export const refundReasons: Record<string, string> = {
  undelivered: '确认未交付', duplicate: '重复交易', customer_request: '用户申请',
  reconciliation: '对账核实', late_payment: '取消/过期后晚到款', amount_mismatch: '金额或币种不符',
}
export const eventResults: Record<string, string> = {
  settled: '已核验入账', suspense: '记入异常款账户', mismatch: '金额/币种不符拦截',
  failed: '支付失败', ignored_duplicate: '重复回调已幂等忽略',
  refund_succeeded: '退款确认成功', refund_pending: '退款处理中', refund_failed: '退款失败',
  refund_ignored_stale: '乱序旧退款状态已忽略', rejected_conflict: '事件载荷冲突拒绝',
  rejected_account: '商户账号不符拒绝', rejected_not_found: '未找到对应记录',
}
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
export type AuthorizedEndpoint = {
  id: string; name: string; baseUrl: string; status: 'enabled' | 'disabled'; allowLocal: boolean; createdAt: string
}
export type RestConfig = {
  timeoutSeconds: number; authScheme: 'bearer' | 'header'; authHeader?: string
  supportsResume: boolean; supportsLookup: boolean; regionMode: 'mapped' | 'fixed'; regionCode?: string
  allowedOptionFields?: string[]; cycleMap?: Record<string, string>; statusMap?: Record<string, string>
}
export type RestSummary = {
  endpointId?: string; endpointName?: string; endpointBaseUrl?: string; endpointAllowLocal?: boolean
  secretConfigured: boolean; secretRotatedAt?: string; config: RestConfig
}
export type UpstreamSummary = {
  id: string; name: string; pluginId: string; status: 'enabled' | 'disabled'; syncMinutes: number
  version: number; serviceCount: number; capabilities?: CapabilitySet; mock?: MockState; rest?: RestSummary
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
export type PublicPaymentChannel = { id: string; pluginId: string; name: string }
export type PaymentChannel = {
  id: string; pluginId: string; accountRef: string; name: string; status: 'enabled' | 'disabled'
  secretConfigured: boolean; secretRotatedAt?: string; config?: Record<string, string>
  version: number; createdAt: string; updatedAt: string
}
export type PaymentAttempt = {
  id: string; orderId: string; orderNo: string; orderKind: string; orderPayState: string; userId?: string
  channelId: string; channelName: string; pluginId: string; accountRef?: string; attemptNo: number
  attemptRef: string; providerTxn?: string; amountMinor: string; currency: string
  expectedAmountMinor?: string; expectedCurrency?: string; state: string; anomalyReason?: string
  anomalyDetail?: Record<string, unknown>; checkoutUrl?: string; remoteRef?: string; lastError?: string
  verifiedAt?: string; expiresAt?: string; createdAt: string; refundState?: string; refundNo?: string
  refundable: boolean
}
export type PaymentEvent = {
  id: string; channelId: string; channelName: string; eventKey: string; eventKind: string
  providerTxn?: string; attemptRef?: string; orderId?: string; paymentId?: string; refundId?: string
  noticeStatus: string; amountMinor?: string; currency?: string; result: string
  detail?: Record<string, unknown>; receivedAt: string
}
export type PaymentRefund = {
  id: string; refundNo: string; paymentId: string; orderId: string; orderNo: string; channelId: string
  channelName: string; providerTxn?: string; requestKey: string; actor: string; reason: string; note?: string
  amountMinor: string; currency: string; state: string; remoteRef?: string; heldMinor: string
  lastError?: string; createdAt: string; completedAt?: string; replay?: boolean
}
export function paymentBadge(state: string): 'normal' | 'unpaid' | 'checking' | 'suspended' | 'terminated' {
  switch (state) {
    case 'succeeded': return 'normal'
    case 'pending': return 'checking'
    case 'suspense': case 'mismatch': return 'unpaid'
    case 'failed': return 'terminated'
    default: return 'suspended'
  }
}
export function refundBadge(state: string): 'normal' | 'unpaid' | 'checking' | 'suspended' | 'terminated' {
  switch (state) {
    case 'succeeded': return 'normal'
    case 'pending': return 'checking'
    case 'manual': return 'unpaid'
    case 'failed': return 'terminated'
    default: return 'suspended'
  }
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
