// Resolve before the blocking stylesheet and the first paint.
(() => {
  const root = document.documentElement
  let mode = root.dataset.accountMode
  if (!mode) try { mode = localStorage.getItem('ds-panel.mode') } catch {}
  root.dataset.mode = mode === 'light' || mode === 'dark' ? mode : 'system'
  root.dataset.theme = root.dataset.mode === 'system'
    ? (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light')
    : mode
})()
