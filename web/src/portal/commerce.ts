import { session } from './api'

export const cycles = { month: '月付', quarter: '季付', year: '年付' }
export const states = { unpaid: '待支付', paid: '已付款', refunded: '已冲正', cancelled: '已取消', expired: '已过期' }
export const publications = { draft: '草稿', published: '已上架', offline: '已下架', archived: '已归档' }

export type Price = {
  cycle: keyof typeof cycles; amountMinor: string; renewMinor: string
  currency: string; revision: number; validFrom: string
}
export type Snapshot = Price & {
  productId: string; name: string; sku: string; options: Record<string, string>
  productVersion: number; mappingRevision: number; expiresAt: string
}
export type Quote = { id: string; snapshot: Snapshot }
export type Order = {
  kind: 'purchase' | 'topup'; deliveryState: string; id: string; orderNo: string; name: string; version: number; userId?: string
  amountMinor: string; currency: string; payState: keyof typeof states
  createdAt: string; expiresAt: string; snapshot?: Snapshot
}
export type Upstream = { id: string; name: string; status: 'enabled' | 'disabled'; version: number }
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
  entries: { id: string; kind: 'topup' | 'purchase' | 'reversal'; deltaMinor: string; orderNo: string; postedAt: string }[]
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
