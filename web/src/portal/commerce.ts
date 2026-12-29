import { session } from './api'

export const cycles = { month: '月付', quarter: '季付', year: '年付' }
export const states = { unpaid: '待支付', cancelled: '已取消', expired: '已过期' }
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
  id: string; orderNo: string; name: string; version: number; userId?: string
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
  const whole = currency === 'JPY' || currency === 'KRW'
  const digits = whole ? value : value.padStart(3, '0')
  const integer = whole ? digits : digits.slice(0, -2)
  const fraction = whole ? '' : '.' + digits.slice(-2)
  return currency + ' ' + integer.replace(/\B(?=(\d{3})+(?!\d))/g, ',') + fraction
}
export function localDate(value: string) {
  return new Date(value).toLocaleString('zh-CN', { hour12: false, timeZone: session.value?.timezone })
}
