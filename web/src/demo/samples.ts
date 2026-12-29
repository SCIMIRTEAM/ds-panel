import type { Status } from '../ui/StatusBadge.vue'

// Local component fixtures. Counts on the overview reflect the rows in each preview.
export type Sample = { label: string; status: Status; expiring?: boolean }
export const samples: Record<'server' | 'order' | 'ticket', Sample[]> = {
  server: [
    { label: '示例实例 A', status: 'normal', expiring: true },
    { label: '示例实例 B', status: 'checking' },
    { label: '示例实例 C', status: 'suspended' },
  ],
  order: [
    { label: '示例订单 A', status: 'unpaid' },
    { label: '示例订单 B', status: 'checking' },
  ],
  ticket: [{ label: '示例工单 A', status: 'checking' }],
}
export const modules = [
  { key: 'server', label: '服务器', unit: '台', status: 'normal' },
  { key: 'order', label: '订单', unit: '笔', status: 'unpaid' },
  { key: 'ticket', label: '工单', unit: '条', status: 'checking' },
] as const
export const modes = [
  { value: 'system', label: '系统', icon: 'monitor' },
  { value: 'light', label: '浅色', icon: 'sun' },
  { value: 'dark', label: '深色', icon: 'moon' },
] as const
