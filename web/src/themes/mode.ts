import { ref, watch } from 'vue'

export type Mode = 'system' | 'light' | 'dark'

const root = document.documentElement
const system = matchMedia('(prefers-color-scheme: dark)')
export const mode = ref(root.dataset.mode as Mode)

function apply() {
  root.dataset.mode = mode.value
  root.dataset.theme = mode.value === 'system' ? (system.matches ? 'dark' : 'light') : mode.value
}

system.addEventListener('change', apply)
watch(mode, () => {
  apply()
  if (root.dataset.accountMode) return
  try {
    localStorage.setItem('ds-panel.mode', mode.value)
  } catch {
    // Storage may be unavailable. The current page still follows the selected mode.
  }
})
