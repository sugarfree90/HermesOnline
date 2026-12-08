// SPDX-License-Identifier: GPL-2.0-or-later

/** Response of GET /api/health (docs/ARCHITECTURE.md §5.1). */
export interface Health {
  status: 'ok' | 'degraded' | 'error'
  version: string
  wdsp_version?: string
  mode: 'sim' | 'real'
  radio: {
    connected: boolean
    sim?: boolean
    addr?: string
    firmware?: string
    sample_rate?: number
    stream?: string
  }
  rss_mib: number
  goroutines: number
  auth_mode?: string
  mox?: boolean
  sessions?: { webrtc: number; ws: number }
}

function isHealth(value: unknown): value is Health {
  if (typeof value !== 'object' || value === null) return false
  const v = value as Record<string, unknown>
  return typeof v.status === 'string' && typeof v.radio === 'object' && v.radio !== null
}

/** Fetches /api/health (always public, no secrets). */
export async function fetchHealth(signal?: AbortSignal): Promise<Health> {
  const res = await fetch('/api/health', { signal, headers: { Accept: 'application/json' } })
  if (!res.ok) throw new Error(`HTTP ${res.status}`)
  const body: unknown = await res.json()
  if (!isHealth(body)) throw new Error('unexpected /api/health response')
  return body
}
