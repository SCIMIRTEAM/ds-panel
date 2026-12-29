import contract from '../../theme/contract.json'

// Browser-side check for authored styles, SVG paints and declarative color overrides.
// Let the CSS engine evaluate units, calc(), aliases and color spaces, including HSL.
// Force opaque *before* sampling sRGB so even transparent forbidden paints are caught.
export function colorReader(overrides: Record<string, string> = {}) {
  const probe = document.createElement('span')
  probe.hidden = true
  for (const [key, value] of Object.entries(overrides)) {
    probe.style.setProperty(key.startsWith('--') ? key : '--' + key, value)
  }
  document.body.append(probe)
  const canvas = document.createElement('canvas')
  canvas.width = canvas.height = 1
  const ctx = canvas.getContext('2d', { willReadFrequently: true })!
  ctx.globalCompositeOperation = 'copy'

  function read(paint: string) {
    if (!CSS.supports('color', paint)) throw new Error('Invalid color: ' + paint)
    probe.style.color = paint
    const resolved = getComputedStyle(probe).color
    ctx.fillStyle = 'rgb(from ' + resolved + ' r g b / 1)'
    ctx.fillRect(0, 0, 1, 1)
    const [red, green, blue] = ctx.getImageData(0, 0, 1, 1).data
    ctx.fillStyle = resolved
    ctx.fillRect(0, 0, 1, 1)
    return { red, green, blue, alpha: ctx.getImageData(0, 0, 1, 1).data[3] / 255 }
  }

  return { read, dispose: () => probe.remove() }
}

// Inspect nested arguments as well, e.g. a gradient stop or an unused var() fallback.
function* expressions(source: string) {
  const text = source
    .replace(/%([a-f\d]{2})/gi, (_, pair: string) => String.fromCharCode(parseInt(pair, 16)))
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/&#(x[\da-f]+|\d+);/gi, (_, code: string) =>
      String.fromCodePoint(/^x/i.test(code) ? parseInt(code.slice(1), 16) : Number(code)))
  const pattern = /#[\da-f]{3,8}\b|\b(?:rgba?|hsla?|hwb|(?:ok)?l(?:ab|ch)|color(?:-mix)?|light-dark|var)\(/gi
  for (const match of text.matchAll(pattern)) {
    if (match[0][0] === '#') {
      yield match[0]
      continue
    }
    let depth = 1
    let end = match.index + match[0].length
    while (end < text.length && depth) {
      if (text[end] === '(') depth++
      if (text[end] === ')') depth--
      end++
    }
    if (!depth) yield text.slice(match.index, end)
  }
}

type ColorMap = { [key: string]: string | ColorMap }

function flatten(map: ColorMap, prefix = ''): Record<string, string> {
  return Object.fromEntries(Object.entries(map).flatMap(([name, value]) => {
    const key = prefix + name
    return typeof value === 'string' ? [[key, value]] : Object.entries(flatten(value, key + '-'))
  }))
}

export function forbiddenColors(source: string, overrides: ColorMap = {}) {
  const variables: Record<string, string> = {}
  for (const [, key, value] of source.matchAll(/(--[\w-]+)\s*:\s*([^;{}]+)/g)) {
    // Active theme aliases come from the document. Also resolve local channel lists.
    if (!getComputedStyle(document.documentElement).getPropertyValue(key)) variables[key] = value
  }
  const colors = flatten(overrides)
  const reader = colorReader({ ...variables, ...colors })
  try {
    const values = [source, ...Object.values(colors)].join('\n')
    return [...new Set(expressions(values))].filter(paint => {
      if (!CSS.supports('color', paint)) return false
      const { red, green, blue } = reader.read(paint)
      return red === 255 && green === 81 && blue === 75
    })
  } finally {
    reader.dispose()
  }
}

// Theme packages have a narrower grammar than authored application CSS.
// Return canonical paints so a browser never interprets plugin-supplied CSS.
type Palette = Record<string, string>
export type Theme = {
  light: Palette
  dark: Palette
  layout: Record<string, number>
  mark?: { path: string; fill: string; stroke: string }
}

function invalid(): never { throw new Error('invalid_theme') }
function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) invalid()
  return value as Record<string, unknown>
}

function paint(value: unknown) {
  if (typeof value !== 'string' || value.length > 128) invalid()
  const s = value.toLowerCase().replace(/[\t\r\n\f]/g, ' ').replace(/^ +| +$/g, '')
  let channels: number[]
  if (/^#(?:[0-9a-f]{3,4}|[0-9a-f]{6}|[0-9a-f]{8})$/.test(s)) {
    let hex = s.slice(1)
    if (hex.length <= 4) hex = [...hex].map(c => c + c).join('')
    channels = hex.padEnd(8, 'f').match(/../g)!.map(pair => parseInt(pair, 16))
  } else {
    const match = /^(rgba?|hsla?)\(([0-9.,% /deg-]+)\)$/.exec(s)
    if (!match) invalid()
    const hsl = match[1][0] === 'h'
    let parts: string[]
    if (match[2].includes(',')) parts = match[2].split(',')
    else {
      const fields = match[2].split('/')
      parts = fields[0].trim().split(/ +/)
      if (parts.length !== 3 || fields.length > 2) invalid()
      if (fields.length === 2) parts.push(fields[1])
    }
    if (parts.length === 3) parts.push('1')
    if (parts.length !== 4) invalid()
    let values = parts.map((part, i) => {
      const field = hsl && i === 0 ? part.trim().replace(/deg$/, '') : part.trim()
      if (!/^-?(?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+)%?$/.test(field)) invalid()
      const percentage = field.endsWith('%')
      let n = parseFloat(field)
      if (hsl && i === 0) {
        if (percentage || Math.abs(n) > 3600) invalid()
        return ((n % 360) + 360) % 360 / 60
      }
      if (percentage) n /= 100
      else if (i < 3) {
        if (hsl) invalid()
        n /= 255
      }
      if (n < 0 || n > 1) invalid()
      return n
    })
    if (hsl) {
      const [h, saturation, light, alpha] = values
      const a = saturation * Math.min(light, 1 - light)
      values = [0, 8, 4].map(offset => {
        const k = (offset + 2 * h) % 12
        return light - a * Math.max(-1, Math.min(1, k - 3, 9 - k))
      })
      values.push(alpha)
    }
    channels = values.map(n => Math.round(n * 255))
  }
  if (channels[0] === 255 && channels[1] === 81 && channels[2] === 75) invalid()
  return { hex: '#' + channels.map(n => n.toString(16).padStart(2, '0')).join(''), rgba: channels.map(n => n / 255) }
}

function over(ink: number[], bg: number[]) {
  return ink.slice(0, 3).map((v, i) => v * ink[3] + bg[i] * (1 - ink[3]))
}
function luminance(rgb: number[]) {
  const [r, g, b] = rgb.map(c => c <= .04045 ? c / 12.92 : ((c + .055) / 1.055) ** 2.4)
  return .2126 * r + .7152 * g + .0722 * b
}
function palette(mode: 'light' | 'dark', value: unknown): Palette {
  const fields = object(value)
  if (Object.keys(fields).length !== contract.tokens.length) invalid()
  const colors = Object.fromEntries(contract.tokens.map(k => [k, paint(fields[k])]))
  for (const [k, v] of Object.entries(contract.fixed[mode])) if (colors[k].hex !== v) invalid()
  for (const k of contract.opaque) if (colors[k].rgba[3] !== 1) invalid()
  for (const { ink, base, layer, min } of contract.contrast) {
    const bg = layer ? over(colors[layer].rgba, colors[base].rgba) : colors[base].rgba
    const a = luminance(over(colors[ink].rgba, bg))
    const b = luminance(bg)
    if ((Math.max(a, b) + .05) / (Math.min(a, b) + .05) < min) invalid()
  }
  return Object.fromEntries(contract.tokens.map(k => [k, colors[k].hex]))
}

export function validateTheme(value: unknown): Theme {
  const input = object(value)
  if (Object.keys(input).some(k => !['light', 'dark', 'layout', 'mark'].includes(k))) invalid()
  const theme: Theme = { light: palette('light', input.light), dark: palette('dark', input.dark), layout: {} }
  if ('layout' in input) {
    for (const [k, n] of Object.entries(object(input.layout))) {
      if (!Object.hasOwn(contract.layout, k)) invalid()
      const [min, max] = contract.layout[k as keyof typeof contract.layout]
      if (typeof n !== 'number' || !Number.isInteger(n) || n < min || n > max) invalid()
      theme.layout[k] = n
    }
  }
  if ('mark' in input) {
    const mark = object(input.mark)
    if (Object.keys(mark).length !== 3 || typeof mark.path !== 'string' || !/^M[0-9MLHVQCZ., -]{2,511}$/.test(mark.path)) invalid()
    const fields = mark.path.replaceAll(',', ' ').trim().split(/ +/)
    const arity: Record<string, number> = { M: 2, L: 2, Q: 4, C: 6, H: 1, V: 1, Z: 0 }
    for (let i = 0; i < fields.length;) {
      const count = arity[fields[i++]]
      if (count === undefined || i + count > fields.length) invalid()
      for (let j = 0; j < count; j++) {
        const s = fields[i++]
        if (!/^-?(?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+)$/.test(s) || Number(s) < 0 || Number(s) > 24) invalid()
      }
    }
    theme.mark = { path: mark.path, fill: paint(mark.fill).hex, stroke: paint(mark.stroke).hex }
  }
  return theme
}
