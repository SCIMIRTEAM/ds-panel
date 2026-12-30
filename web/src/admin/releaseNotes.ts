export type NoteSpan = {
  kind: 'text' | 'bold' | 'italic' | 'code' | 'link'
  text: string
  href?: string
}

export type NoteBlock = {
  kind: 'heading' | 'paragraph' | 'list' | 'code' | 'quote' | 'hr'
  level?: number
  spans?: NoteSpan[]
  items?: NoteSpan[][]
  code?: string
}

const maxMarkdownLength = 64 * 1024

export function safeReleaseLink(raw: string): string | undefined {
  const s = raw.trim()
  if (!s || s.length > 1024 || /[\r\n\t\x00\s]/.test(s)) return undefined
  let parsed: URL
  try {
    parsed = new URL(s)
  } catch {
    return undefined
  }
  if ((parsed.protocol !== 'https:' && parsed.protocol !== 'http:') || !parsed.hostname || parsed.username || parsed.password) {
    return undefined
  }
  return parsed.toString()
}

function parseHeading(line: string): { level: number; text: string } | undefined {
  const match = /^(#{1,6})\s+(.+)$/.exec(line)
  if (!match) return undefined
  const text = match[2].trim()
  if (!text) return undefined
  const level = Math.min(4, Math.max(2, match[1].length + 1))
  return { level, text }
}

function parseListItem(line: string): string | undefined {
  const bullet = /^[-*+]\s+(.+)$/.exec(line)
  if (bullet) return bullet[1].trim()
  const ordered = /^\d+[.)]\s+(.+)$/.exec(line)
  if (ordered) return ordered[1].trim()
  return undefined
}

function parseInlineSpans(input: string): NoteSpan[] {
  const spans: NoteSpan[] = []
  let textBuf = ''
  const flush = () => {
    if (textBuf) {
      spans.push({ kind: 'text', text: textBuf })
      textBuf = ''
    }
  }

  for (let i = 0; i < input.length;) {
    const ch = input[i]

    if (ch === '`') {
      const end = input.indexOf('`', i + 1)
      if (end > i + 1) {
        flush()
        spans.push({ kind: 'code', text: input.slice(i + 1, end) })
        i = end + 1
        continue
      }
    }

    if (ch === '*' && input[i + 1] === '*') {
      const end = input.indexOf('**', i + 2)
      if (end > i + 2) {
        flush()
        spans.push({ kind: 'bold', text: input.slice(i + 2, end) })
        i = end + 2
        continue
      }
    }

    if (ch === '[') {
      const closeBracket = input.indexOf(']', i + 1)
      if (closeBracket > i + 1 && input[closeBracket + 1] === '(') {
        const closeParen = input.indexOf(')', closeBracket + 2)
        if (closeParen >= closeBracket + 2) {
          const label = input.slice(i + 1, closeBracket)
          const rawUrl = input.slice(closeBracket + 2, closeParen)
          flush()
          const href = safeReleaseLink(rawUrl)
          if (href) {
            spans.push({ kind: 'link', text: label, href })
          } else {
            // Downgrade javascript:, data:, vbscript:, relative or malformed links to inert text.
            spans.push({ kind: 'text', text: label })
          }
          i = closeParen + 1
          continue
        }
      }
    }

    if (ch === '*') {
      const end = input.indexOf('*', i + 1)
      if (end > i + 1) {
        flush()
        spans.push({ kind: 'italic', text: input.slice(i + 1, end) })
        i = end + 1
        continue
      }
    }

    textBuf += ch
    i += 1
  }
  flush()
  return spans
}

/**
 * Parses untrusted Markdown release notes into restricted AST nodes for safe
 * Vue template rendering (no v-html, raw HTML kept as inert text, only
 * http/https links permitted).
 */
export function parseReleaseNotes(raw: string): NoteBlock[] {
  if (!raw) return []
  const source = (raw.length > maxMarkdownLength ? raw.slice(0, maxMarkdownLength) : raw)
    .replace(/\r\n/g, '\n')
    .replace(/\r/g, '\n')
  const lines = source.split('\n')

  const blocks: NoteBlock[] = []
  let para: string[] = []
  let listItems: NoteSpan[][] = []
  let quoteLines: string[] = []

  const flushPara = () => {
    if (!para.length) return
    const text = para.join(' ').trim()
    para = []
    if (text) blocks.push({ kind: 'paragraph', spans: parseInlineSpans(text) })
  }
  const flushList = () => {
    if (!listItems.length) return
    blocks.push({ kind: 'list', items: listItems })
    listItems = []
  }
  const flushQuote = () => {
    if (!quoteLines.length) return
    const text = quoteLines.join(' ').trim()
    quoteLines = []
    if (text) blocks.push({ kind: 'quote', spans: parseInlineSpans(text) })
  }
  const flushAll = () => {
    flushPara()
    flushList()
    flushQuote()
  }

  for (let i = 0; i < lines.length; i += 1) {
    const trimmed = lines[i].trim()
    if (trimmed.startsWith('```')) {
      flushAll()
      const codeLines: string[] = []
      for (i += 1; i < lines.length; i += 1) {
        if (lines[i].trim().startsWith('```')) break
        codeLines.push(lines[i])
      }
      blocks.push({ kind: 'code', code: codeLines.join('\n') })
      continue
    }
    if (!trimmed) {
      flushAll()
      continue
    }
    if (trimmed === '---' || trimmed === '***' || trimmed === '___') {
      flushAll()
      blocks.push({ kind: 'hr' })
      continue
    }
    const heading = parseHeading(trimmed)
    if (heading) {
      flushAll()
      blocks.push({ kind: 'heading', level: heading.level, spans: parseInlineSpans(heading.text) })
      continue
    }
    const listItem = parseListItem(trimmed)
    if (listItem !== undefined) {
      flushPara()
      flushQuote()
      listItems.push(parseInlineSpans(listItem))
      continue
    }
    if (trimmed.startsWith('>')) {
      flushPara()
      flushList()
      quoteLines.push(trimmed.slice(1).trim())
      continue
    }
    flushList()
    flushQuote()
    para.push(trimmed)
  }
  flushAll()
  return blocks
}
