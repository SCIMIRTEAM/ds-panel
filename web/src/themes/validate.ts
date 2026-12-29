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
