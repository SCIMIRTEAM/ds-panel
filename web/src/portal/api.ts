import { ref } from 'vue'

export type User = {
  id: string; email: string; name: string; mfa: boolean; roles: string[]
}
export type Account = User & { permissions: string[]; recent: boolean }
export type State = {
  account: Account; site: string; mode: string; registration: boolean; challenge: boolean; csrf: string
}
export const session = ref<State>()
export const roles: Record<string, string> = {
  user: '普通用户', support: '客服', operations: '运营', finance: '财务', admin: '管理员', owner: '站点所有者',
}

const messages: Record<string, string> = {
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
export async function api<T = void>(path: string, body?: object): Promise<T> {
  const response = await fetch('/api/v1/' + path, {
    method: body ? 'POST' : 'GET',
    cache: 'no-store', mode: 'same-origin', redirect: 'error',
    headers: body ? { 'Content-Type': 'application/json', 'X-CSRF-Token': session.value?.csrf ?? '' } : {},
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
