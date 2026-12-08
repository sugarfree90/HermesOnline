// SPDX-License-Identifier: GPL-2.0-or-later
// Alert toasts (top right) and the event-log bell for the status bar.
// Toasts go away by themselves (info 5 s, warning 8 s, critical 15 s; the
// interlock alert stays while the interlock is latched), pause under the
// pointer and fold repeats into ×N. Every event also lands in the log, so
// nothing is lost while the operator looks at another screen.

import { useEffect, useState } from 'react'
import { useRadio } from '../../store/radioStore.ts'
import { ALERT_TTL_MS, MAX_LOG, alertLabel, utcTime, type AlertLogEntry, type AlertSeverity, type UiAlert } from '../../store/alerts.ts'

const TONE: Record<AlertSeverity, { box: string; bar: string; close: string; text: string }> = {
  info: { box: 'border-sky-800 bg-sky-950/90 text-sky-100', bar: 'bg-sky-400/70', close: 'text-sky-400 hover:text-sky-200', text: 'text-sky-300' },
  warn: { box: 'border-amber-700 bg-amber-950/90 text-amber-100', bar: 'bg-amber-400/70', close: 'text-amber-400 hover:text-amber-200', text: 'text-amber-300' },
  crit: { box: 'border-rose-600 bg-rose-950/95 text-rose-50', bar: 'bg-rose-400/80', close: 'text-rose-300 hover:text-rose-100', text: 'text-rose-400' },
}

/**
 * Countdown bar. The (negative) delay is fixed when it mounts: re-rendering a
 * running CSS animation with a new delay would make it jump. A new deadline
 * (repeat, pointer left the toast) remounts it through its key.
 */
function TtlBar({ ttl, delayMs, cls }: { ttl: number; delayMs: number; cls: string }) {
  const [delay] = useState(delayMs)
  return <span className={`absolute bottom-0 left-0 h-0.5 w-full origin-left ${cls}`} style={{ animation: `hermes-alert-ttl ${ttl}ms linear ${delay}ms forwards` }} />
}

/** One toast; `now` and `pinned` are parameters so it renders statically in tests. */
export function AlertToast({ a, now, pinned, onDismiss, onHover }: { a: UiAlert; now: number; pinned: boolean; onDismiss: () => void; onHover: (on: boolean) => void }) {
  const tone = TONE[a.severity]
  const ttl = ALERT_TTL_MS[a.severity]
  const left = a.expiresAt === null ? a.leftMs : Math.max(0, a.expiresAt - now)
  return (
    <div
      role={a.severity === 'crit' ? 'alert' : 'status'}
      data-testid="alert"
      data-severity={a.severity}
      onMouseEnter={() => onHover(true)}
      onMouseLeave={() => onHover(false)}
      className={`pointer-events-auto relative flex items-start justify-between gap-2 overflow-hidden rounded border px-3 py-1.5 text-sm shadow-lg ${tone.box}`}
    >
      <span>
        <b className="uppercase">{alertLabel(a.kind)}</b> {a.text}
        {a.count > 1 && <span className="ml-1 rounded bg-black/30 px-1 font-mono text-xs" data-testid="alert-count">×{a.count}</span>}
        {pinned && <span className="block text-xs opacity-75">stays until the interlock clears</span>}
      </span>
      <button type="button" onClick={onDismiss} className={tone.close} aria-label="close">
        ×
      </button>
      {!pinned &&
        (a.expiresAt === null ? (
          <span className={`absolute bottom-0 left-0 h-0.5 w-full origin-left ${tone.bar}`} style={{ transform: `scaleX(${left / ttl})` }} />
        ) : (
          <TtlBar key={a.expiresAt} ttl={ttl} delayMs={left - ttl} cls={tone.bar} />
        ))}
    </div>
  )
}

export function AlertToasts() {
  const alerts = useRadio((s) => s.alerts)
  const interlock = useRadio((s) => s.interlock !== '')
  const dismiss = useRadio((s) => s.dismissAlert)
  const hover = useRadio((s) => s.hoverAlert)
  const expire = useRadio((s) => s.expireAlerts)
  const any = alerts.length > 0
  useEffect(() => {
    if (!any) return
    const t = window.setInterval(() => expire(), 250)
    return () => window.clearInterval(t)
  }, [any, expire])
  if (!any) return null
  const now = Date.now()
  return (
    <div className="pointer-events-none fixed right-3 top-16 z-40 w-80 space-y-1">
      {alerts.slice(-3).map((a) => (
        <AlertToast key={a.id} a={a} now={now} pinned={interlock && a.kind === 'interlock'} onDismiss={() => dismiss(a.id)} onHover={(on) => hover(a.id, on)} />
      ))}
    </div>
  )
}

export function AlertLogList({ log }: { log: AlertLogEntry[] }) {
  if (log.length === 0) return <p className="py-3 text-center text-slate-500">No events</p>
  return (
    <ul className="max-h-80 overflow-y-auto" data-testid="alert-log-list">
      {[...log].reverse().map((e) => (
        <li key={e.id} className="flex gap-2 border-t border-slate-800 py-1">
          <span className="font-mono text-slate-500">{utcTime(e.at)}</span>
          <span className={`shrink-0 font-semibold uppercase ${TONE[e.severity].text}`}>{alertLabel(e.kind)}</span>
          <span className="min-w-0 flex-1 break-words text-slate-300">
            {e.text}
            {e.count > 1 && <span className="ml-1 font-mono text-slate-500">×{e.count}</span>}
          </span>
        </li>
      ))}
    </ul>
  )
}

function BellIcon() {
  return (
    <svg viewBox="0 0 16 16" className="h-[18px] w-[18px]" fill="currentColor" aria-hidden="true">
      <path d="M8 1.5a1 1 0 0 1 1 1v.6a4.5 4.5 0 0 1 3.5 4.4v2.8l1.2 1.5a.6.6 0 0 1-.5 1H2.8a.6.6 0 0 1-.5-1l1.2-1.5V7.5A4.5 4.5 0 0 1 7 3.1v-.6a1 1 0 0 1 1-1ZM6.3 13.8h3.4a1.7 1.7 0 0 1-3.4 0Z" />
    </svg>
  )
}

/** Status-bar button with the unread count; opens the event log. */
export function AlertBell() {
  const log = useRadio((s) => s.alertLog)
  const unread = useRadio((s) => s.alertUnread)
  const markRead = useRadio((s) => s.markAlertsRead)
  const clear = useRadio((s) => s.clearAlertLog)
  const [open, setOpen] = useState(false)
  return (
    <span className="relative flex items-center">
      <button
        type="button"
        onClick={() => {
          setOpen(!open)
          markRead()
        }}
        className={`relative flex h-8 w-8 items-center justify-center rounded-md hover:bg-slate-800 ${unread > 0 ? 'text-amber-300' : 'text-slate-300'}`}
        title="event history"
        data-testid="alert-bell"
      >
        <BellIcon />
        {unread > 0 && (
          <span className="absolute -right-1.5 -top-1.5 min-w-[14px] rounded-full bg-amber-500 px-0.5 text-center text-[9px] font-bold leading-[14px] text-slate-950" data-testid="alert-unread">
            {unread > 99 ? '99+' : unread}
          </span>
        )}
      </button>
      {open && (
        <>
          <div className="fixed inset-0 z-40" onClick={() => setOpen(false)} />
          <div className="absolute right-0 top-full z-50 mt-1 w-96 max-w-[90vw] rounded-lg border border-slate-700 bg-slate-900 p-2 font-sans text-xs shadow-2xl" data-testid="alert-log">
            <div className="mb-1 flex items-center justify-between gap-2">
              <b className="text-slate-200">Events (last {MAX_LOG}, UTC)</b>
              <span className="flex gap-1">
                <button type="button" onClick={clear} className="rounded bg-slate-800 px-2 py-0.5 text-slate-300 hover:bg-slate-700" disabled={log.length === 0}>
                  Clear
                </button>
                <button type="button" onClick={() => setOpen(false)} className="rounded px-1.5 text-slate-400 hover:bg-slate-800" aria-label="close">
                  ×
                </button>
              </span>
            </div>
            <AlertLogList log={log} />
          </div>
        </>
      )}
    </span>
  )
}
