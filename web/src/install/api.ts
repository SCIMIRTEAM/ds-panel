export type Check = {
  id: string
  title: string
  status: 'pass' | 'warn' | 'block'
  reason: string
  fix?: string
}

export type Status =
  | { phase: 'closed' | 'ready' | 'expired' | 'consumed' }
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

export const claim = (code: string) => request<Status>('claim', {
  method: 'POST',
  body: new URLSearchParams({ code }),
})

export const inspect = (csrf: string) => request<{ checks: Check[] }>('checks', {
  method: 'POST',
  headers: { 'X-CSRF-Token': csrf },
})
