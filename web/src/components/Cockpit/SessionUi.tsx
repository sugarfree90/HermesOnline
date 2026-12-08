// SPDX-License-Identifier: GPL-2.0-or-later
// Several operators, one station: who this browser is (asked once), who
// holds the session when it is busy (with "take over now"), the owner's
// popup when somebody knocks (hand over / keep), and the call sign in the
// top bar.

import { useEffect, useState } from 'react'
import { getSession, sendCommand } from '../../net/session.ts'
import { IDENTITY_LIMITS, operatorLabel, useOperator, type OperatorInfo } from '../../store/operatorStore.ts'
import { useRadio } from '../../store/radioStore.ts'
import { powerOnInS } from './logic.ts'

/** A knock is shown this long after the last repeat (the knocker repeats every 3 s). */
export const KNOCK_SHOW_MS = 10_000

function fmtSince(ms?: number): string {
  if (!ms) return ''
  const d = new Date(ms)
  const mins = Math.max(0, Math.round((Date.now() - ms) / 60_000))
  const at = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  return mins < 1 ? `since ${at}` : mins < 120 ? `since ${at} (${mins} min)` : `since ${at} (${Math.round(mins / 60)} h)`
}

/** Call sign, computer, description and address of another operator. */
export function OperatorCard({ op, testId }: { op: OperatorInfo; testId?: string }) {
  return (
    <div className="rounded-lg border border-slate-700 bg-slate-950/70 px-3 py-2 text-left" data-testid={testId}>
      <div className="flex items-baseline gap-2">
        <span className="font-mono text-lg font-bold text-amber-200">{op.call || '—'}</span>
        <span className="truncate text-sm text-slate-200">{op.name || 'unnamed computer'}</span>
      </div>
      {op.desc && <div className="mt-0.5 text-xs text-slate-400">{op.desc}</div>}
      <div className="mt-1 flex flex-wrap gap-x-3 font-mono text-[11px] text-slate-500">
        {op.ip && <span>IP {op.ip}</span>}
        {op.since_ms ? <span>{fmtSince(op.since_ms)}</span> : null}
      </div>
    </div>
  )
}

/** First start in this browser (or the call sign clicked in the top bar). */
export function OperatorDialog() {
  const asked = useOperator((s) => s.asked)
  const editing = useOperator((s) => s.editing)
  const identity = useOperator((s) => s.identity)
  const save = useOperator((s) => s.save)
  const skip = useOperator((s) => s.skip)
  const setEditing = useOperator((s) => s.setEditing)
  const open = editing || !asked
  const [call, setCall] = useState(identity?.call ?? '')
  const [name, setName] = useState(identity?.name ?? '')
  const [desc, setDesc] = useState(identity?.desc ?? '')
  useEffect(() => {
    if (!open) return
    setCall(identity?.call ?? '')
    setName(identity?.name ?? '')
    setDesc(identity?.desc ?? '')
  }, [open, identity])
  if (!open) return null
  const input = 'w-full rounded border border-slate-700 bg-slate-950 px-2 py-1.5 text-sm text-slate-100 outline-none focus:border-sky-500'
  const ok = call.trim() !== '' || name.trim() !== ''
  return (
    // first start: under the station first-run question; edited: above Settings
    <div className={`fixed inset-0 ${editing ? 'z-[60]' : 'z-40'} flex items-center justify-center bg-slate-950/80 p-4 backdrop-blur-sm`} data-testid="operator-dialog">
      <form
        className="w-full max-w-md rounded-2xl border border-slate-700 bg-slate-900 p-5 shadow-2xl"
        onSubmit={(e) => {
          e.preventDefault()
          if (ok) save({ call, name, desc })
        }}
      >
        <h2 className="mb-1 text-lg font-bold text-slate-100">Who is operating?</h2>
        <p className="mb-4 text-xs leading-relaxed text-slate-400">
          Your call sign and a name for this computer. They stay in this browser and go only to this station's own server, never anywhere else. When
          several operators share the station, the others see who holds the session (with this computer's IP address) and can ask you to hand it over.
        </p>
        <label className="mb-2 block text-xs text-slate-400">
          Call sign
          <input className={`${input} font-mono uppercase`} value={call} maxLength={IDENTITY_LIMITS.call} autoFocus onChange={(e) => setCall(e.target.value)} placeholder="SP5ABC" data-testid="operator-call" />
        </label>
        <label className="mb-2 block text-xs text-slate-400">
          Computer / station
          <input className={input} value={name} maxLength={IDENTITY_LIMITS.name} onChange={(e) => setName(e.target.value)} placeholder="Shack PC, laptop, tablet…" data-testid="operator-name" />
        </label>
        <label className="mb-4 block text-xs text-slate-400">
          Description <span className="text-slate-600">(optional)</span>
          <input className={input} value={desc} maxLength={IDENTITY_LIMITS.desc} onChange={(e) => setDesc(e.target.value)} placeholder="e.g. remote from the cottage" data-testid="operator-desc" />
        </label>
        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={() => (editing ? setEditing(false) : skip())}
            className="rounded-lg px-4 py-1.5 text-sm text-slate-300 hover:bg-slate-800"
            data-testid="operator-skip"
          >
            {editing ? 'Cancel' : 'Later'}
          </button>
          <button type="submit" disabled={!ok} className="rounded-lg bg-sky-600 px-4 py-1.5 text-sm font-semibold text-white hover:bg-sky-500 disabled:opacity-40" data-testid="operator-save">
            Save
          </button>
        </div>
      </form>
    </div>
  )
}

/** The call sign at the top right; a click edits the identity. */
export function OperatorBadge() {
  const identity = useOperator((s) => s.identity)
  const setEditing = useOperator((s) => s.setEditing)
  return (
    <button
      type="button"
      onClick={() => setEditing(true)}
      className={`max-w-[9rem] truncate rounded-md px-1.5 font-mono text-[13px] font-bold leading-8 hover:bg-slate-800 ${identity?.call ? 'text-amber-200' : 'text-slate-500'}`}
      title={identity ? `${operatorLabel(identity)}${identity.desc ? ` — ${identity.desc}` : ''} (click to edit)` : 'Set your call sign and computer name'}
      data-testid="operator-badge"
    >
      {identity?.call || identity?.name || 'CALL?'}
    </button>
  )
}

/** The session is held elsewhere (busy) or was taken from this browser (kicked). */
export function SessionOverlay() {
  const status = useRadio((s) => s.sessionStatus)
  const reason = useRadio((s) => s.sessionReason)
  const owner = useRadio((s) => s.sessionOwner)
  const declined = useRadio((s) => s.sessionDeclined)
  const handingTo = useRadio((s) => s.sessionHandingTo)
  const takenBy = useRadio((s) => s.sessionTakenBy)
  if (status !== 'busy' && status !== 'kicked' && status !== 'unauthorized') return null
  const isAuth = status === 'unauthorized'
  const title = isAuth ? 'Session expired' : status === 'kicked' ? 'Session taken over' : 'The station is in use'
  const btn = 'rounded-lg px-4 py-2 text-sm font-semibold'
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/85 p-4 backdrop-blur-sm" data-testid="session-overlay" data-status={status}>
      <div className="w-full max-w-md rounded-2xl border border-slate-700 bg-slate-900 p-6 text-center shadow-2xl">
        <h2 className="mb-2 text-lg font-bold text-slate-100">{title}</h2>
        {isAuth ? (
          <>
            <p className="mb-5 text-sm text-slate-400">{reason || 'Log in again to control the radio.'}</p>
            <button type="button" onClick={() => window.location.reload()} className={`${btn} bg-sky-600 text-white hover:bg-sky-500`}>
              Reload
            </button>
          </>
        ) : status === 'busy' ? (
          <>
            {handingTo ? (
              <p className="mb-3 text-sm text-slate-400">The session is being handed over to another operator:</p>
            ) : (
              <p className="mb-3 text-sm text-slate-400">Only one operator controls the radio at a time. It is in use by:</p>
            )}
            {(handingTo ?? owner) ? <OperatorCard op={(handingTo ?? owner)!} testId="session-owner" /> : <p className="text-sm text-slate-500">{reason}</p>}
            {!handingTo && (
              <p className={`mt-3 text-xs ${declined ? 'text-amber-300' : 'text-sky-300'}`} data-testid="session-knock-status">
                {declined
                  ? `${operatorLabel(owner)} keeps the session for now.`
                  : `${operatorLabel(owner)} has been asked to hand it over. This window takes it as soon as they do.`}
                {!declined && <span className="ml-1 inline-block h-1.5 w-1.5 animate-pulse rounded-full bg-sky-400 align-middle" />}
              </p>
            )}
            <div className="mt-5 flex justify-center gap-2">
              {declined && (
                <button type="button" onClick={() => getSession()?.knock(true)} data-testid="session-ask-again" className={`${btn} bg-sky-600 text-white hover:bg-sky-500`}>
                  Ask again
                </button>
              )}
              <button type="button" onClick={() => getSession()?.takeOver()} data-testid="session-takeover" className={`${btn} bg-amber-500 text-slate-950 hover:bg-amber-400`}>
                Take over now
              </button>
            </div>
            <p className="mt-2 text-[11px] text-slate-500">Taking over disconnects the other operator at once and stops their transmission.</p>
          </>
        ) : (
          <>
            {takenBy ? (
              <>
                <p className="mb-3 text-sm text-slate-400">{/handed/.test(reason) ? 'You handed the session over to:' : 'The session was taken over by:'}</p>
                <OperatorCard op={takenBy} testId="session-taken-by" />
              </>
            ) : (
              <p className="mb-3 text-sm text-slate-400">{reason}</p>
            )}
            <div className="mt-5 flex justify-center gap-2">
              <button type="button" onClick={() => getSession()?.knock()} data-testid="session-knock" className={`${btn} bg-sky-600 text-white hover:bg-sky-500`}>
                Ask for it back
              </button>
              <button type="button" onClick={() => getSession()?.takeOver()} data-testid="session-takeover" className={`${btn} bg-amber-500 text-slate-950 hover:bg-amber-400`}>
                Take over now
              </button>
            </div>
          </>
        )}
      </div>
    </div>
  )
}

/** The owner's popup: another operator asks for the session. */
export function KnockPopup() {
  const knocks = useRadio((s) => s.knocks)
  const status = useRadio((s) => s.sessionStatus)
  const transmitting = useRadio((s) => s.txMine)
  const [, tick] = useState(0)
  useEffect(() => {
    if (knocks.length === 0) return
    const t = setInterval(() => tick((n) => n + 1), 1000)
    return () => clearInterval(t)
  }, [knocks.length])
  const now = Date.now()
  const live = status === 'active' ? knocks.filter((k) => now - k.at < KNOCK_SHOW_MS) : []
  if (live.length === 0) return null
  return (
    <div className="fixed left-1/2 top-16 z-50 w-full max-w-md -translate-x-1/2 space-y-2 px-3" data-testid="knock-popup">
      {live.map(({ op }) => (
        <div key={op.client_id} className="rounded-xl border border-sky-500/60 bg-slate-900/95 p-3 shadow-2xl shadow-sky-950" role="alertdialog" data-testid={`knock-${op.client_id}`}>
          <div className="mb-2 text-sm font-semibold text-sky-200">Another operator asks for the station</div>
          <OperatorCard op={op} />
          {transmitting && <div className="mt-2 text-xs text-amber-300">Handing over stops your transmission.</div>}
          <div className="mt-3 flex justify-end gap-2">
            <button
              type="button"
              onClick={() => void getSession()?.decline(op.client_id).catch(() => {})}
              className="rounded-lg px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800"
              data-testid="knock-keep"
            >
              Keep it
            </button>
            <button
              type="button"
              onClick={() => void getSession()?.handOver(op.client_id).catch(() => {})}
              className="rounded-lg bg-sky-600 px-3 py-1.5 text-sm font-semibold text-white hover:bg-sky-500"
              data-testid="knock-handover"
            >
              Hand over
            </button>
          </div>
        </div>
      ))}
    </div>
  )
}

/** Ticks once a second while on (a countdown nobody else re-renders). */
export function useSecondTick(on: boolean): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!on) return
    const t = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(t)
  }, [on])
  return now
}

/** The radio power switch: the radio is off and comes on after the minimum
 * off time, or it has just been switched on and is booting, or an operator
 * switched it off (then it stays off: the banner offers to switch it on). */
export function PowerBanner() {
  const radio = useRadio((s) => s.server?.radio)
  const active = useRadio((s) => s.sessionStatus === 'active')
  const waiting = radio?.power === 'waiting'
  const booting = radio?.power === 'on' && !radio.connected
  const off = radio?.power === 'off'
  const now = useSecondTick(waiting)
  if (!active || !(waiting || booting || off)) return null
  if (off && radio.power_manual) {
    return (
      <div className="pointer-events-none fixed inset-x-0 top-24 z-30 flex justify-center" data-testid="power-banner">
        <div className="pointer-events-auto flex items-center gap-4 rounded-xl border border-rose-500/60 bg-slate-950/95 px-5 py-3 shadow-2xl">
          <div>
            <div className="text-sm font-semibold text-rose-200">Radio switched off</div>
            <div className="mt-0.5 text-xs text-slate-400">It stays off until it is switched on, here or with ⏻ at the top right.</div>
          </div>
          <button
            type="button"
            onClick={() => sendCommand('set_radio_power', { on: true })}
            className="shrink-0 rounded-md border border-emerald-500 bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500"
            data-testid="power-banner-on"
          >
            Switch on
          </button>
        </div>
      </div>
    )
  }
  const left = powerOnInS(radio, now)
  return (
    <div className="pointer-events-none fixed inset-x-0 top-24 z-30 flex justify-center" data-testid="power-banner">
      <div className="rounded-xl border border-amber-500/60 bg-slate-950/95 px-5 py-3 text-center shadow-2xl">
        <div className="text-sm font-semibold text-amber-200">
          {waiting ? `Radio is off — switching it on in ${left} s` : booting ? 'Radio switched on — waiting for the HL2…' : 'Radio is off — switching it on…'}
        </div>
        <div className="mt-0.5 text-xs text-slate-400">
          {waiting
            ? 'The power switch turned it off a moment ago and keeps it off for the minimum off time, so the relay does not flap.'
            : 'The power switch (MQTT relay) controls the radio supply.'}
        </div>
      </div>
    </div>
  )
}
