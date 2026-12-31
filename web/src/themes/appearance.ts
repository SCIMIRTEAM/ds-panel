import { shallowRef, watchEffect } from 'vue'
import { api } from '../portal/api'
import { isAdminEntry } from '../shared/adminPath'
import { scheme } from './mode'
import { validateTheme, type Theme } from './validate'

export type SlotName = 'portal.dashboard.cards' | 'portal.service.summary' | 'admin.order.sidebar' | 'admin.plugin.settings'
export type Slot = {
  pluginId: string; slot: SlotName; label: string; view: 'card' | 'metric' | 'badge' | 'link' | 'action'
  href?: string; action?: string; value?: string
}
export const slots = shallowRef<Slot[]>([])
export const siteTheme = shallowRef<Theme>()

export function themeStyle(theme: Theme, mode: 'light' | 'dark') {
  const entries = Object.entries(theme[mode]).map(([k, v]) => ['--' + k, v])
  for (const [k, v] of Object.entries(theme.layout)) entries.push(['--' + k, v + 'px'])
  return Object.fromEntries(entries) as Record<string, string>
}

watchEffect(cleanup => {
  if (!siteTheme.value) return
  const style = document.documentElement.style
  const properties = themeStyle(siteTheme.value, scheme.value)
  for (const [k, v] of Object.entries(properties)) style.setProperty(k, v)
  cleanup(() => { for (const k of Object.keys(properties)) style.removeProperty(k) })
})

let serial = 0
export async function refreshAppearance() {
  const id = ++serial
  try {
    const path = isAdminEntry() ? 'admin/appearance' : 'appearance'
    const result = await api<{ theme: unknown; slots: Slot[] }>(path)
    if (id !== serial) return
    siteTheme.value = result.theme ? validateTheme(result.theme) : undefined
    slots.value = Array.isArray(result.slots) ? result.slots.filter(s => s && typeof s.label === 'string') : []
  } catch {
    if (id !== serial) return
    siteTheme.value = undefined
    slots.value = []
  }
}

// Notify other pages without transferring a theme or trusting message data.
let changes: BroadcastChannel | undefined
export function announceAppearance() {
  changes?.postMessage('changed')
  return refreshAppearance()
}
export function observeAppearance() {
  try {
    changes = new BroadcastChannel('ds-panel.appearance')
    changes.addEventListener('message', refreshAppearance)
  } catch {
    // Private browsing can block cross-tab storage. Focus and periodic checks still work.
  }
  window.addEventListener('focus', refreshAppearance)
  const timer = window.setInterval(() => {
    if (document.visibilityState === 'visible') void refreshAppearance()
  }, 60_000)
  return () => {
    window.clearInterval(timer)
    window.removeEventListener('focus', refreshAppearance)
    changes?.close()
    changes = undefined
  }
}
