import { onMounted, onUnmounted, ref, type Ref } from 'vue'

const reduced = matchMedia('(prefers-reduced-motion: reduce)')
const springs = {
  press: [2500, 100, 1],
  release: [3600, 120, 1],
  spotlight: [260, 26, .9],
  icon: [380, 18, .7],
} as const
type Spring = keyof typeof springs

// Sample the damped oscillator analytically. Changing destination keeps both
// current position and velocity, independent of the display's refresh rate.
export function spring(initial: number, render: (value: number) => void) {
  let position = initial
  let target = initial
  let velocity = 0
  let frame = 0
  let previous = 0
  let kind: Spring

  function stop() {
    cancelAnimationFrame(frame)
    frame = 0
    reduced.removeEventListener('change', finish)
    document.removeEventListener('visibilitychange', finish)
  }
  function finish() { settle() }
  function settle(value = target) {
    stop()
    target = position = value
    velocity = 0
    render(position)
  }
  function tick(time: number) {
    const dt = Math.max(0, time - previous) / 1000
    previous = time
    const [k, c, m] = springs[kind]
    const decay = c / (2 * m)
    const omega = Math.sqrt(Math.max(0, k / m - decay ** 2))
    const x = position - target
    const y = velocity + decay * x
    const damp = Math.exp(-decay * dt)
    const cos = Math.cos(omega * dt)
    const sin = Math.sin(omega * dt)
    const next = damp * (x * cos + y * (omega ? sin / omega : dt))
    velocity = damp * (y * cos - x * omega * sin) - decay * next
    if ((kind !== 'icon' && x * next <= 0) || (Math.abs(next) < .001 && Math.abs(velocity) < .01)) {
      settle()
      return
    }
    position = target + next
    render(position)
    frame = requestAnimationFrame(tick)
  }
  function move(to: number, type: Spring) {
    kind = type
    target = to
    if (reduced.matches || document.hidden) return settle()
    if (frame) return
    previous = performance.now()
    reduced.addEventListener('change', finish)
    document.addEventListener('visibilitychange', finish)
    frame = requestAnimationFrame(tick)
  }
  return { move, jump: settle, stop }
}

export function installPressFeedback() {
  const active = new WeakMap<HTMLElement, ReturnType<typeof spring>>()
  let pressed: ReturnType<typeof spring> | undefined
  function release() {
    pressed?.move(0, 'release')
    pressed = undefined
  }
  document.addEventListener('pointerdown', event => {
    if (!event.isPrimary || event.button !== 0 || reduced.matches) return
    const target = event.target as Element
    const el = target.closest<HTMLElement>('[data-press=card]')
      ?? target.closest<HTMLElement>('button, [data-press]')
    if (!el || el.matches(':disabled, [aria-disabled="true"]')) return
    release()
    const depthScale = el.dataset.press === 'card' ? .015
      : el.classList.contains('pill') && el.dataset.press !== 'strong' ? .025 : .03
    pressed = active.get(el) ?? spring(0, depth => {
      el.style.scale = depth ? String(1 - depth * depthScale) : ''
      // Keep text fully opaque on solid fills. Only the feedback layer dims.
      if (el.classList.contains('pill')) {
        el.style.setProperty('--press-opacity', String(1 - depth * .12))
      } else {
        el.style.opacity = depth ? String(1 - depth * .12) : ''
      }
    })
    active.set(el, pressed)
    pressed.move(1, 'press')
  })
  reduced.addEventListener('change', release)
  document.addEventListener('visibilitychange', release)
  for (const event of ['pointerup', 'pointercancel', 'blur']) window.addEventListener(event, release)
}

export function useVisibleMotion(element: Ref<HTMLElement | null>) {
  const running = ref(false)
  let visible = false
  function update() {
    running.value = visible && !document.hidden && !reduced.matches
  }
  const observer = new IntersectionObserver(([entry]) => {
    visible = entry.isIntersecting
    update()
  })
  onMounted(() => {
    observer.observe(element.value!)
    reduced.addEventListener('change', update)
    document.addEventListener('visibilitychange', update)
  })
  onUnmounted(() => {
    observer.disconnect()
    reduced.removeEventListener('change', update)
    document.removeEventListener('visibilitychange', update)
  })
  return running
}
