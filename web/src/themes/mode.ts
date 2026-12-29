import { ref, watch } from 'vue'

export type Mode = 'system' | 'light' | 'dark'

const root = document.documentElement
const system = matchMedia('(prefers-color-scheme: dark)')
export const mode = ref(root.dataset.mode as Mode)

export const scheme = ref<'light' | 'dark'>(root.dataset.theme === 'dark' ? 'dark' : 'light')

function apply() {
  root.dataset.mode = mode.value
  scheme.value = mode.value === 'system' ? (system.matches ? 'dark' : 'light') : mode.value
  root.dataset.theme = scheme.value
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
