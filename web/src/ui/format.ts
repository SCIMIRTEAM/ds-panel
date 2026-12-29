const amount = new Intl.NumberFormat('zh-CN', {
  minimumFractionDigits: 2,
  maximumFractionDigits: 2,
})

export function formatAmount(value: number | null | undefined) {
  return value == null || !Number.isFinite(value) ? '—' : amount.format(value)
}
