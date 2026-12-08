// SPDX-License-Identifier: GPL-2.0-or-later
// On-screen alerts: severity, time to live, folding of repeats and a short
// event log. Pure functions over plain arrays with an explicit `now`; the
// radio store wires them in and the toasts only render the result.

export type AlertSeverity = 'info' | 'warn' | 'crit'

export interface UiAlert {
  id: number
  /** last occurrence (ms since the epoch) */
  at: number
  kind: string
  text: string
  severity: AlertSeverity
  /** occurrences folded into this alert */
  count: number
  /** when it goes away; null while paused (pointer over it) or pinned */
  expiresAt: number | null
  /** time left while paused / pinned (ms) */
  leftMs: number
  /** pointer over the toast: countdown paused */
  hover: boolean
}

export interface AlertLogEntry {
  id: number
  at: number
  kind: string
  text: string
  severity: AlertSeverity
  count: number
}

const CRIT = new Set(['swr', 'temperature', 'interlock'])
const INFO = new Set(['bandplan', 'cmd', 'lock'])

export function alertSeverity(kind: string): AlertSeverity {
  return CRIT.has(kind) ? 'crit' : INFO.has(kind) ? 'info' : 'warn'
}

export const ALERT_TTL_MS: Record<AlertSeverity, number> = { info: 5000, warn: 8000, crit: 15000 }

const LABELS: Record<string, string> = {
  swr: 'SWR',
  temperature: 'Temp PA',
  interlock: 'TX interlock',
  timeout: 'TOT',
  deadman: 'PTT lost',
  bandplan: 'Bandplan',
  mic: 'Mic',
  tx: 'TX',
  cmd: 'Command',
  error: 'Error',
  lock: 'VFO lock',
  cw: 'CW',
}

export function alertLabel(kind: string): string {
  return LABELS[kind] ?? kind
}

export const MAX_ON_SCREEN = 6
export const MAX_LOG = 30

/** The interlock alert stays up for as long as the interlock is latched. */
const pinned = (a: UiAlert, interlock: boolean) => interlock && a.kind === 'interlock'

/** Adds an alert, or refreshes an identical one still on screen (×count). */
export function addAlert(list: UiAlert[], id: number, kind: string, text: string, now: number): UiAlert[] {
  const severity = alertSeverity(kind)
  const ttl = ALERT_TTL_MS[severity]
  const i = list.findIndex((a) => a.kind === kind && a.text === text)
  if (i >= 0) {
    const a = list[i]
    // to the end, so a repeat of an older alert comes back into view
    const again: UiAlert = { ...a, at: now, count: a.count + 1, leftMs: ttl, expiresAt: a.expiresAt === null ? null : now + ttl }
    return [...list.slice(0, i), ...list.slice(i + 1), again]
  }
  const a: UiAlert = { id, at: now, kind, text, severity, count: 1, expiresAt: now + ttl, leftMs: ttl, hover: false }
  return [...list, a].slice(-MAX_ON_SCREEN)
}

/** Appends to the event log, folding a repeat of the newest entry. */
export function logAlert(log: AlertLogEntry[], id: number, kind: string, text: string, now: number): AlertLogEntry[] {
  const last = log[log.length - 1]
  if (last && last.kind === kind && last.text === text) {
    return [...log.slice(0, -1), { ...last, at: now, count: last.count + 1 }]
  }
  return [...log, { id, at: now, kind, text, severity: alertSeverity(kind), count: 1 }].slice(-MAX_LOG)
}

/** Pointer over a toast pauses its countdown; leaving resumes it. */
export function hoverAlert(list: UiAlert[], id: number, on: boolean, now: number, interlock: boolean): UiAlert[] {
  return list.map((a) => {
    if (a.id !== id || a.hover === on) return a
    if (on) {
      return { ...a, hover: true, leftMs: a.expiresAt === null ? a.leftMs : Math.max(0, a.expiresAt - now), expiresAt: null }
    }
    return { ...a, hover: false, expiresAt: pinned(a, interlock) ? null : now + a.leftMs }
  })
}

/**
 * Drops the alerts whose time is up, pins the interlock alert while the
 * interlock is latched and starts the countdown once it is released.
 * Returns the same array when nothing changed.
 */
export function expireAlerts(list: UiAlert[], now: number, interlock: boolean): UiAlert[] {
  let changed = false
  const out: UiAlert[] = []
  for (const a of list) {
    if (pinned(a, interlock)) {
      if (a.expiresAt !== null || a.leftMs !== ALERT_TTL_MS[a.severity]) {
        out.push({ ...a, expiresAt: null, leftMs: ALERT_TTL_MS[a.severity] })
        changed = true
      } else out.push(a)
      continue
    }
    if (a.expiresAt === null) {
      if (a.hover) out.push(a)
      else {
        out.push({ ...a, expiresAt: now + a.leftMs })
        changed = true
      }
      continue
    }
    if (a.expiresAt <= now) {
      changed = true
      continue
    }
    out.push(a)
  }
  return changed ? out : list
}

const pad = (n: number) => String(n).padStart(2, '0')

/** HH:MM:SSZ (UTC, as in a log book). */
export function utcTime(ms: number): string {
  const d = new Date(ms)
  return `${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}:${pad(d.getUTCSeconds())}Z`
}
