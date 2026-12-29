import { ref } from 'vue'

export type User = {
  id: string; email: string; name: string; mfa: boolean; roles: string[]
}
export type Account = User & { permissions: string[]; recent: boolean }
export type State = {
  account: Account; site: string; mode: string; demoTopUp: boolean; currency: string; timezone: string; registration: boolean; challenge: boolean; csrf: string
}
export const session = ref<State>()
export const roles: Record<string, string> = {
  user: '普通用户', support: '客服', operations: '运营', finance: '财务', admin: '管理员', owner: '站点所有者',
}

const messages: Record<string, string> = {
  insufficient_balance: '可用余额不足，请核对钱包流水与冻结金额。',
  ledger_frozen: '对账发现差异，资金操作已暂停。请联系站点管理员。',
  demo_disabled: '本站未开放演示充值。',
  balance_limit: '金额超出账户范围，请核对后重试。',
  invalid_amount: '请输入有效的正数金额。',
  reason_required: '请选择冲正原因。',
  idempotency_required: '缺少有效请求编号，请重新操作。',
  invalid_catalog: '请检查商品编码、配置选项、限购数和价格格式。',
  catalog_conflict: '名称或编码重复，或数据已变更。请刷新后核对。',
  price_required: '请先为商品添加已生效的价格。',
  mapping_required: '请先启用上游账号，核对并添加有效映射。',
  product_unavailable: '该商品已下架或上游账号不可用，请返回商城刷新。',
  invalid_options: '可选配置或周期已变更，请刷新后重新选择。',
  quote_expired: '报价已过期，请获取新报价并重新确认。',
  quote_changed: '价格、配置或上游映射已变更，请获取新报价并重新确认。',
  quote_used: '该报价已生成订单，请查看我的订单。',
  idempotency_conflict: '该请求已用于另一笔订单，请核对订单记录。',
  purchase_limit: '已达到该商品的限购数量，请先核对未付订单。',
  invalid_order: '请核对订单号、用户编号或状态。',
  order_conflict: '订单状态已变更或已过期，请刷新后核对。',
  payment_unconfigured: '正式站尚未启用支付渠道，请联系站点管理员配置收款。',
  payment_unavailable: '当前站点尚未开放支付，订单仍为待支付。',
  registration_closed: '站点已关闭注册。',
  invalid_input: '请检查填写的内容、密码强度及两次输入是否一致。',
  invalid_credentials: '验证失败，请核对凭据和动态码。',
  reauth_required: '请先重新验证身份，然后再执行此操作。',
  session_required: '会话已失效，请重新登录。',
  forbidden: '当前账号无权执行此操作。',
  last_owner: '站点必须保留至少一位有效的所有者。',
  backoff: '尝试次数过多，请稍后再试。',
}
export const passwordHint = '至少 12 位，含大写、小写、数字、符号中的三类，至少 6 个不同字符。'
export function message(err: unknown) {
  return err instanceof Error && messages[err.message] || '请求未完成，请检查连接后重试。'
}
export function date(value: string) {
  return new Date(value).toLocaleString('zh-CN', { hour12: false })
}
export async function api<T = void>(path: string, body?: object, key?: string): Promise<T> {
  const response = await fetch('/api/v1/' + path, {
    method: body ? 'POST' : 'GET',
    cache: 'no-store', mode: 'same-origin', redirect: 'error',
    headers: body ? { ...(key ? { 'Idempotency-Key': key } : {}), 'Content-Type': 'application/json', 'X-CSRF-Token': session.value?.csrf ?? '' } : {},
    body: body && JSON.stringify(body),
  })
  if (response.status === 204) return undefined as T
  const value = await response.json()
  if (!response.ok) {
    if (value.error === 'reauth_required' && session.value) session.value.account.recent = false
    if (value.error === 'session_required') location.replace('/login')
    throw new Error(value.error)
  }
  if (value.csrf && session.value) session.value.csrf = value.csrf
  return value
}

export async function refresh() {
  session.value = await api<State>('auth/session')
}
