// SPDX-License-Identifier: GPL-2.0-or-later
// Station access: one shared password or none, chosen on the first start
// (or set by AUTH_MODE / ADMIN_PASSWORD on the server); self-contained with
// no external account dependencies.

export interface AuthStatus {
  /** 'setup': first start, nobody has chosen the access mode yet */
  mode: 'none' | 'password' | 'setup'
  required: boolean
  authenticated: boolean
  setup: boolean
  /** "no password" may be chosen */
  allow_none: boolean
  /** set by the server environment: the web UI cannot change it */
  managed: boolean
}

/** Mirrors the server's limits (api.ValidatePassword); bcrypt reads at most 72 bytes. */
export const MIN_PASSWORD_LEN = 8
export const MAX_PASSWORD_BYTES = 72

/** Why a new password cannot be used (null: it can). */
export function passwordProblem(password: string, repeat: string): string | null {
  if ([...password].length < MIN_PASSWORD_LEN) return `Use at least ${MIN_PASSWORD_LEN} characters.`
  if (new TextEncoder().encode(password).length > MAX_PASSWORD_BYTES) return `Use at most ${MAX_PASSWORD_BYTES} bytes.`
  if (password !== repeat) return 'The two passwords do not match.'
  return null
}

export async function authStatus(): Promise<AuthStatus> {
  const res = await fetch('/api/auth/status', { credentials: 'same-origin' })
  if (!res.ok) throw new Error(`HTTP ${res.status}`)
  return (await res.json()) as AuthStatus
}

export async function login(password: string): Promise<boolean> {
  const res = await fetch('/api/auth/login', {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ password }),
  })
  return res.ok
}

export async function logout(): Promise<void> {
  await fetch('/api/auth/logout', { method: 'POST', credentials: 'same-origin' })
}

export interface AccessResult {
  ok: boolean
  status: number
  error?: string
}

async function postAccess(url: string, body: object): Promise<AccessResult> {
  try {
    const res = await fetch(url, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    })
    if (res.ok) return { ok: true, status: res.status }
    const j = (await res.json().catch(() => null)) as { error?: string } | null
    return { ok: false, status: res.status, error: j?.error ?? `HTTP ${res.status}` }
  } catch {
    return { ok: false, status: 0, error: 'Server unreachable' }
  }
}

/** First start: set the shared password, or run the station without one. */
export function setupAccess(choice: { password: string } | { no_password: true }): Promise<AccessResult> {
  return postAccess('/api/auth/setup', choice)
}

/** Settings → Access: a new password, or none (current only while one is set). */
export function changeAccess(change: { current?: string; password?: string; no_password?: boolean }): Promise<AccessResult> {
  return postAccess('/api/auth/password', change)
}
