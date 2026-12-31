import { currencySymbol, formatDateTime, siteInfo } from '../site/settings'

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
  power: '电源操作', reinstall: '重装系统', password: '重置密码',
}
export const opStates: Record<string, string> = {
  queued: '排队中', running: '执行中', pending: '异步处理中', checking: '对查核对中',
  uncertain: '结果不明', succeeded: '已完成', rejected: '已拒绝', manual: '待人工处置', refunded: '已退款',
}
export const opEventKinds: Record<string, string> = {
  created: '创建', result: '执行结果', lookup: '对查', backoff: '延后对查', escalated: '转人工',
  manual_lookup: '人工对查', manual_link: '关联资源', manual_retry: '人工重试', manual_refund: '人工退款', manual_close: '人工结案',
}
const knownOpMessages: Record<string, string> = {
  'mock instance provisioned': '模拟实例已开通',
  'mock instance renewed': '模拟实例已续费',
  'mock instance suspended': '模拟实例已暂停',
  'mock instance resumed': '模拟实例已恢复',
  'mock instance terminated': '模拟实例已终止',
  'mock instance not found': '模拟实例不存在',
  'cannot renew terminated mock instance': '已终止的模拟实例无法续费',
  'cannot suspend terminated mock instance': '已终止的模拟实例无法暂停',
  'cannot resume terminated mock instance': '已终止的模拟实例无法恢复',
  'mock adapter does not support resume': '模拟适配器不支持恢复',
  'termination intent id required': '缺少终止意图 ID',
  'missing stable operation header': '缺少操作请求头',
  'mock upstream quota exceeded': '模拟上游额度不足',
  'simulated response loss after upstream acceptance': '模拟上游已受理后断连',
  'mock adapter lookup is disabled': '模拟适配器已关闭对查',
  'operation not found on mock upstream': '模拟上游未找到该操作',
  'upstream adapter does not support operation lookup': '上游适配器不支持操作对查',
  'upstream adapter does not support lookup': '上游适配器不支持操作对查',
  'termination lookup returned not_found; manual verification required': '终止对查未找到记录，需人工核实',
  'invalid frozen provision payload': '开通参数快照无效',
  'invalid frozen renew payload': '续费参数快照无效',
  'unknown action': '未知操作类型',
  'demo adapter is forbidden in non-demo environments': '非演示环境禁用模拟适配器',
  'upstream reported success without required evidence': '上游返回成功但缺少必要凭证',
  'pending response missing remote task reference': '异步受理响应缺少远端任务号',
  'rejected response missing error classification': '拒绝响应缺少错误分类',
  'billing cycle not allowed by upstream mapping': '上游映射不支持该计费周期',
  'renewal cycle not allowed by upstream mapping': '上游映射不支持该续费周期',
  'invalid remote instance id': '远端实例号无效',
  'upstream does not support resume': '上游不支持恢复操作',
  'invalid termination request': '终止请求无效',
  'upstream does not support operation lookup': '上游不支持操作对查',
  'invalid operation lookup key': '操作对查键无效',
  'outbound endpoint rejected by security policy': '出站端点未通过安全策略校验',
  'upstream account configuration unavailable': '上游账号配置不可用',
  'outbound request blocked by security policy': '出站请求被安全策略拦截',
  'upstream redirect blocked; lookup required': '上游重定向被拦截，需对查确认',
  'upstream response exceeded size limit': '上游响应超出大小限制',
  'upstream request interrupted or timed out; lookup required': '上游请求中断或超时，需对查确认',
  'invalid JSON in upstream success response': '上游成功响应 JSON 格式无效',
  'invalid timestamp in upstream response': '上游响应时间戳无效',
  '202 accepted response missing remoteTaskId': '异步受理响应缺少远端任务号',
  'upstream rate limited; retry after backoff': '上游触发限流，已延后重试',
  'upstream does not support this operation': '上游不支持该操作',
  'upstream rejected invalid request': '上游拒绝了无效请求',
  'upstream rejected credentials': '上游拒绝了认证凭据',
  'upstream account quota exceeded': '上游账号额度不足',
  'termination target returned not_found; manual verification required': '终止目标不存在，需人工核实',
  'upstream resource not found': '上游资源不存在',
  'upstream conflict': '上游状态冲突',
  'upstream returned server error; lookup required': '上游服务异常，需对查确认',
  'operation not found on upstream': '上游未找到该操作',
  'upstream lookup rate limited': '上游对查触发限流',
  'invalid JSON in upstream lookup response': '上游对查响应 JSON 格式无效',
  'invalid timestamp in upstream lookup response': '上游对查响应时间戳无效',
  'upstream lookup unavailable': '上游对查服务不可用',
}
export function opMessage(value?: string) {
  if (!value) return ''
  const trimmed = value.trim()
  if (trimmed in knownOpMessages) return knownOpMessages[trimmed]
  const delayed = /^mock operation accepted; completes in (\d+)s$/.exec(trimmed)
  if (delayed) return '模拟操作已受理，预计 ' + delayed[1] + ' 秒后完成'
  return value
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
  catalog?: boolean; power?: boolean; reinstall?: boolean; adapterVersion: string; cycles: string[]; provision: boolean; renew: boolean; suspend: boolean; resume: boolean
  terminate: boolean; terminationRequest?: boolean; syncStatus: boolean; idempotent: boolean; asyncQuery: boolean
  resetPassword?: boolean; vnc?: boolean; monitor?: boolean; osList?: boolean; hostDetail?: boolean; powerStatus?: boolean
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
export const adapterNames: Record<string, string> = {
  'generic-rest': '通用接口适配器', 'mofang-finance': '魔方财务', 'mofang-v10': '魔方 V10',
  mock: '模拟适配器', placeholder: '占位账号',
}
export type UpstreamSummary = {
  mofang?: {
    endpointId: string; endpointName: string; username: string; apiMode?: string; gateway?: string; timeoutSeconds: number; secretConfigured: boolean
  }
  id: string; name: string; pluginId: string; status: 'enabled' | 'disabled'; syncMinutes: number
  version: number; serviceCount: number; capabilities?: CapabilitySet; mock?: MockState; rest?: RestSummary
  lastCatalogError?: { code: string; stage?: string; status?: number; message: string; at?: string }
  lastSyncAt?: string; nextSyncAt?: string; lastSyncStatus?: string; lastSyncError?: string; stockSyncedAt?: string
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
  ip?: string; ips?: string[]; username?: string; password?: string; port?: number; os?: string
  cpu?: number; memoryMB?: number; diskGB?: number; dataDiskGB?: number; bandwidthMbps?: number; ipCount?: number
  power?: PowerInfo; daysLeft?: number; actions?: string[]; capabilities?: Record<string, boolean>
  lastSyncResult?: string; lastSyncError?: string; live?: boolean
}
export type PowerInfo = { status?: string; task?: string; des?: string; label?: string; busy?: boolean }
export type MetricPoint = { t: number; v: Record<string, number> }
export type MonitorResponse = { metric: string; unit: string; points: MetricPoint[]; cached?: boolean }
export type OsImage = { id: string; name: string; family?: string; version?: string }
export type InstanceLogItem = {
  id: string; kind: string; action: string; detail: string; outcome?: string; createdAt: string; source: string
}
export const powerLabels: Record<string, string> = {
  on: '运行中', off: '已关机', suspend: '已挂起', rescue: '救援模式', waiting: '处理中', process: '操作中', unknown: '待确认',
}
export function servicePowerLabel(s: Pick<Service, 'power'> & { status?: string }) {
  if (s.status === 'provisioning') return '开通中'
  return s.power?.label || powerLabels[s.power?.status || ''] || '待确认'
}
export const syncResultLabels: Record<string, string> = {
  ok: '同步成功', failed: '同步失败', stale: '已跳过旧数据', mismatch: '状态待核对',
}
export const syncErrorLabels: Record<string, string> = {
  sync_failed: '无法读取上游状态', adapter_unavailable: '上游适配器不可用', remote_not_found: '上游未找到该实例',
  unrecognized_status: '上游状态无法识别', catalog_failed: '商品与库存同步失败', catalog_unsupported: '该上游不支持目录同步',
  catalog_stale: '上游配置已变更，本次结果已忽略',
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
export type CatalogItem = {
  remoteSku: string; name: string; group: string; description?: string; region?: string
  cpu: number; memoryMB: number; diskGB: number; bandwidthMbps: number; ipCount: number
  stock: number; available: boolean; systems?: string[]; costs: Partial<Record<keyof typeof cycles, string>>
}
type PublicSpecs = Pick<CatalogItem, 'cpu' | 'memoryMB' | 'diskGB' | 'bandwidthMbps' | 'ipCount' | 'region'>
export function specs(item: PublicSpecs) {
  return [item.region, item.cpu && item.cpu + ' 核', item.memoryMB && '内存 ' + item.memoryMB + ' 兆字节',
    item.diskGB && '磁盘 ' + item.diskGB + ' 吉字节', item.bandwidthMbps && '带宽 ' + item.bandwidthMbps + ' 兆',
    item.ipCount && item.ipCount + ' 个地址'].filter(Boolean).join(' · ')
}
export function currencyUnit(currency: string) {
  return ({ CNY: '元', USD: '美元', EUR: '欧元', HKD: '港元', JPY: '日元', KRW: '韩元', SGD: '新元', GBP: '英镑', TWD: '新台币' } as Record<string, string>)[currency]
}
export function inventory(item: CatalogItem) {
  return !item.available || item.stock === 0 ? '售罄' : item.stock === -1 ? '库存不限' : '库存 ' + item.stock
}
export type Product = {
  group?: string; specs?: PublicSpecs; source?: CatalogItem; soldOut?: boolean; costChanged?: boolean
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
  const code = currency.trim().toUpperCase()
  const siteCurrency = siteInfo.value.currency.trim().toUpperCase()
  const prefix = code && code === siteCurrency ? currencySymbol(code) : currency
  return (prefix ? prefix + ' ' : '') + amountText(value, currency)
}
export function amountText(value: string, currency: string) {
  // Never pass minor units through a JS number, including for presentation.
  const sign = value.startsWith('-') ? '−' : ''
  if (sign) value = value.slice(1)
  const whole = zeroDecimals(currency)
  const digits = whole ? value : value.padStart(3, '0')
  const integer = whole ? digits : digits.slice(0, -2)
  const fraction = whole ? '' : '.' + digits.slice(-2)
  return sign + integer.replace(/\B(?=(\d{3})+(?!\d))/g, ',') + fraction
}
export function localDate(value: string) {
  return formatDateTime(value)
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
