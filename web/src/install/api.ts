export type Check = {
  id: string
  title: string
  status: 'pass' | 'warn' | 'block'
  reason: string
  fix?: string
}

export type Status =
  | { phase: 'closed' | 'expired' | 'consumed' }
  | { phase: 'ready'; claimCsrf: string }
  | { phase: 'checking'; csrf: string }

export class InstallError extends Error {}

async function request<T>(endpoint: string, options: RequestInit = {}): Promise<T> {
  const response = await fetch('/api/v1/install/' + endpoint, {
    ...options,
    credentials: 'same-origin',
    mode: 'same-origin',
    cache: 'no-store',
    redirect: 'error',
  })
  const body = await response.json()
  if (!response.ok) throw new InstallError(body.error)
  return body
}

export const status = () => request<Status>('status')

export const claim = (code: string, csrf: string) => request<Status>('claim', {
  method: 'POST',
  headers: { 'X-CSRF-Token': csrf },
  body: new URLSearchParams({ code }),
})

export const inspect = (csrf: string) => request<{ checks: Check[]; origin: string; external: boolean; defaultAdminPath?: string }>('checks', {
  method: 'POST',
  headers: { 'X-CSRF-Token': csrf },
})

export type Settings = {
  mode: string
  name: string
  origin: string
  timezone: string
  currency: string
  domain: string
  adminPath?: string
}
export type Review = { requestId: string; settings: Settings }
export function post<T>(endpoint: 'database' | 'domain' | 'admin-path' | 'site' | 'submit', csrf: string, data: object) {
  return request<T>(endpoint, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
    body: JSON.stringify(data),
  })
}
