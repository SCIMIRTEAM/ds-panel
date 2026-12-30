import type { Page, Request, TestInfo } from '@playwright/test'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

type StepRecord = { name: string; status: 'running' | 'ok' | 'failed'; durationMs: number }
type RequestRecord = { method: string; path: string; status?: number; failure?: string; durationMs: number }
type PageErrorRecord = { name: string; message: string }
type DomSummary = {
  path: string
  title: string
  viewport: { width: number; height: number } | null
  openDialogs: string[]
  headings: string[]
  alerts: string[]
  statuses: string[]
  busyButtons: number
}
type TrackedPage = {
  label: string
  page: Page
  lastPath: string
  pending: Map<Request, { started: number; method: string; path: string }>
  requests: RequestRecord[]
  pageErrors: PageErrorRecord[]
}

function safePath(rawUrl: string): string {
  try {
    return new URL(rawUrl).pathname
  } catch {
    return ''
  }
}

function sanitizeSlug(value: string): string {
  return value.toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 96) || 'test'
}

// Collects strictly allowlisted, secret-free failure diagnostics for public CI:
// only URL pathnames, HTTP status codes, step timings, and sanitized UI headings/alerts.
// Never records inputs, <code> tokens, query strings, cookies, headers, bodies, or screenshots.
export function createDiagnostics(testInfo: TestInfo) {
  const startedAt = Date.now()
  const steps: StepRecord[] = []
  let activeStart = startedAt
  let flushed = false
  const tracked: TrackedPage[] = []

  function track(page: Page, label: string) {
    const pending = new Map<Request, { started: number; method: string; path: string }>()
    const entry: TrackedPage = { label, page, lastPath: '', pending, requests: [], pageErrors: [] }
    tracked.push(entry)

    page.on('framenavigated', frame => {
      if (frame === page.mainFrame()) entry.lastPath = safePath(frame.url())
    })
    page.on('request', req => {
      const path = safePath(req.url())
      if (!path.startsWith('/api/')) return
      pending.set(req, { started: Date.now(), method: req.method(), path })
    })
    const recordReq = (req: Request, status?: number, failure?: string) => {
      const meta = pending.get(req)
      if (!meta) return
      pending.delete(req)
      entry.requests.push({
        method: meta.method,
        path: meta.path,
        ...(status !== undefined ? { status } : {}),
        ...(failure ? { failure: failure.slice(0, 120) } : {}),
        durationMs: Date.now() - meta.started,
      })
      if (entry.requests.length > 40) entry.requests.shift()
    }
    page.on('response', res => recordReq(res.request(), res.status()))
    page.on('requestfailed', req => recordReq(req, undefined, req.failure()?.errorText ?? 'failed'))
    page.on('pageerror', err => {
      entry.pageErrors.push({
        name: String(err.name || 'Error').slice(0, 64),
        message: String(err.message || '').replace(/\s+/g, ' ').slice(0, 160),
      })
      if (entry.pageErrors.length > 10) entry.pageErrors.shift()
    })
  }

  function finishActive(status: 'ok' | 'failed', now = Date.now()) {
    const prev = steps.at(-1)
    if (prev && prev.status === 'running') {
      prev.status = status
      prev.durationMs = now - activeStart
    }
  }

  function phase(name: string) {
    const now = Date.now()
    finishActive('ok', now)
    activeStart = now
    steps.push({ name, status: 'running', durationMs: 0 })
  }

  async function captureDom(page: Page): Promise<DomSummary | null> {
    if (page.isClosed()) return null
    try {
      const summary = await Promise.race([
        page.evaluate(() => {
          const clean = (el: Element) => {
            const clone = el.cloneNode(true) as Element
            clone.querySelectorAll('code, input, textarea, [data-seed], [data-recovery], [data-grant]').forEach(n => n.remove())
            return (clone.textContent ?? '').replace(/\s+/g, ' ').trim().slice(0, 120)
          }
          const texts = (selector: string) => [...document.querySelectorAll(selector)]
            .map(clean).filter(Boolean).slice(0, 8)
          return {
            path: location.pathname,
            title: document.title.slice(0, 120),
            openDialogs: texts('dialog[open] header h2'),
            headings: texts('main h1, main h2'),
            alerts: texts('[role="alert"]'),
            statuses: texts('[role="status"]'),
            busyButtons: document.querySelectorAll('button[aria-busy="true"]').length,
          }
        }),
        new Promise<null>(resolve => setTimeout(() => resolve(null), 1000)),
      ])
      if (!summary) return null
      return { ...summary, viewport: page.viewportSize() }
    } catch {
      return null
    }
  }

  async function flushOnFailure(failed: boolean) {
    if (flushed || (!failed && testInfo.status === testInfo.expectedStatus)) return
    flushed = true
    const now = Date.now()
    finishActive('failed', now)
    const pages = await Promise.all(tracked.map(async entry => ({
      label: entry.label,
      lastPath: entry.lastPath,
      inFlightRequests: [...entry.pending.values()].map(r => ({
        method: r.method,
        path: r.path,
        elapsedMs: now - r.started,
      })),
      recentRequests: entry.requests,
      pageErrors: entry.pageErrors,
      dom: await captureDom(entry.page),
    })))
    const payload = {
      title: testInfo.title,
      file: testInfo.file.split(/[\\/]/).slice(-2).join('/'),
      line: testInfo.line,
      status: failed ? 'failed' : testInfo.status,
      durationMs: now - startedAt,
      steps,
      pages,
    }
    const dir = join(testInfo.config.rootDir, '..', 'test-results', 'safe-diagnostics')
    mkdirSync(dir, { recursive: true })
    const name = `${sanitizeSlug(testInfo.title)}-r${testInfo.repeatEachIndex}-a${testInfo.retry}.json`
    writeFileSync(join(dir, name), JSON.stringify(payload, null, 2))
    const active = [...steps].reverse().find(s => s.status !== 'ok') ?? steps.at(-1)
    const pageSummary = pages.map(p => `${p.label}:${p.lastPath || '?'}`).join(', ')
    const inFlight = pages.flatMap(p => p.inFlightRequests).at(-1)
    const lastReq = pages.flatMap(p => p.recentRequests).at(-1)
    const reqSummary = inFlight
      ? `in-flight ${inFlight.method} ${inFlight.path} (${inFlight.elapsedMs}ms)`
      : lastReq ? `${lastReq.method} ${lastReq.path} ${lastReq.status ?? lastReq.failure ?? ''}`.trim() : 'none'
    console.error(`[safe-diag] ${testInfo.title} | step=${active?.name ?? 'none'}(${active?.status ?? '?'}) | pages=[${pageSummary}] | lastApi=[${reqSummary}]`)
  }

  return { track, phase, flushOnFailure }
}
