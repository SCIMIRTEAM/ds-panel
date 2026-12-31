import { formatNumber } from '../site/settings'

export function formatAmount(value: number | null | undefined) {
  return value == null || !Number.isFinite(value) ? '—' : formatNumber(value)
}
