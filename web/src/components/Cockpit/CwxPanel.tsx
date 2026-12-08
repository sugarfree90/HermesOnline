// SPDX-License-Identifier: GPL-2.0-or-later
// CWX panel (T10E): typed text and macros sent as Morse by the HL2 keyer,
// shown in the TX card in CWU / CWL. Sending keys the transmitter: the same
// bandplan, interlock and ownership rules as MOX apply, Esc stops at once.
import { useState } from 'react'
import { getSession } from '../../net/session.ts'
import { useDisplay } from '../../store/displayStore.ts'
import { useRadio } from '../../store/radioStore.ts'
import { inBandplan } from '../Panafall/bandplan.ts'
import { CW_MAX_WPM, CW_MIN_WPM, DEFAULT_CW_MACROS, clampWpm, cwTextError, expandCwMacro, type CwMacro } from './cw.ts'
import { Pill, Slider } from './ui.tsx'

/** What goes on the air for a macro / typed text, or why it cannot. */
export function prepareCw(text: string, my: string, call: string): { text: string } | { error: string } {
  let t: string
  try {
    t = expandCwMacro(text, { my, call }).toUpperCase().replace(/\s+/g, ' ').trim()
  } catch (e) {
    return { error: (e as Error).message }
  }
  const err = cwTextError(t)
  return err ? { error: err } : { text: t }
}

const INPUT = 'rounded border border-slate-700 bg-slate-950 px-1.5 py-0.5 font-mono text-xs uppercase text-slate-100 outline-none focus:border-sky-500'

export default function CwxPanel() {
  const active = useRadio((s) => s.cwxActive)
  const mine = useRadio((s) => s.txMine)
  const interlock = useRadio((s) => s.interlock)
  const region = useRadio((s) => s.bandplan.region)
  const outOfBand = useRadio((s) => s.bandplan.block_tx_outside && !inBandplan(s.bandplan.region, s.txHz))
  // the transmitter is in use for something else (MOX / TUNE, or another operator)
  const busy = useRadio((s) => (s.mox || s.tune) && !(s.cwxActive && s.txMine))
  const sendingWpm = useRadio((s) => s.server?.cwx?.wpm ?? 0)
  const wpm = useDisplay((s) => s.cwWpm)
  const my = useDisplay((s) => s.cwMyCall)
  const call = useDisplay((s) => s.cwHisCall)
  const macros = useDisplay((s) => s.cwMacros)
  const set = useDisplay((s) => s.set)
  const [text, setText] = useState('')
  const [editing, setEditing] = useState(false)
  const [last, setLast] = useState('')

  const blocked = interlock
    ? `TX interlock: ${interlock}`
    : outOfBand
      ? `Outside the IARU R${region} band plan: CW will not be sent`
      : busy
        ? 'Transmitter busy (MOX / TUNE or another operator): release it first'
        : null

  const send = (raw: string): boolean => {
    if (blocked) {
      useRadio.getState().pushAlert('cw', blocked)
      return false
    }
    const p = prepareCw(raw, my, call)
    if ('error' in p) {
      useRadio.getState().pushAlert('cw', p.error)
      return false
    }
    setLast(p.text)
    void getSession()?.cwSend(p.text, clampWpm(wpm)).catch(() => undefined)
    return true
  }
  const setMacro = (i: number, patch: Partial<CwMacro>) => set({ cwMacros: macros.map((m, j) => (j === i ? { ...m, ...patch } : m)) })

  return (
    <div className="mb-3 rounded-lg border border-slate-800 p-2" data-testid="cwx">
      <div className="mb-1 flex items-center justify-between text-xs">
        <span className="font-semibold text-slate-300">CW (HL2 keyer)</span>
        <span className={active ? 'font-semibold text-rose-400' : blocked ? 'text-amber-300' : 'text-slate-500'} data-testid="cwx-status">
          {active ? `SENDING ${sendingWpm} WPM` : blocked ? 'blocked' : 'ready'}
        </span>
      </div>
      <Slider label="Speed" value={wpm} min={CW_MIN_WPM} max={CW_MAX_WPM} unit=" WPM" testId="cw-wpm" onChange={(v) => set({ cwWpm: clampWpm(v) })} />
      <form
        className="mb-2 flex gap-1"
        onSubmit={(e) => {
          e.preventDefault()
          if (send(text)) setText('')
        }}
      >
        <input
          value={text}
          onChange={(e) => setText(e.target.value.toUpperCase())}
          placeholder="text · Enter sends / appends · Esc stops"
          maxLength={400}
          className={`min-w-0 flex-1 ${INPUT} placeholder:normal-case`}
          data-testid="cw-text"
        />
        <button type="submit" className="rounded-md border border-sky-600 bg-sky-700 px-2 text-xs font-semibold text-white hover:bg-sky-600" data-testid="cw-send">
          Send
        </button>
        <Pill on={active} tone="rose" disabled={!(active && mine)} onClick={() => getSession()?.cwStop()} title="stop the message (also Esc)" testId="cw-stop">
          STOP
        </Pill>
      </form>
      <div className="mb-2 flex flex-wrap items-center gap-1" data-testid="cw-macros">
        {macros.map((m, i) => (
          <Pill key={i} onClick={() => send(m.text)} title={m.text} testId={`cw-macro-${i}`}>
            {m.label || `M${i + 1}`}
          </Pill>
        ))}
        <Pill on={editing} onClick={() => setEditing(!editing)} title="edit the macros and your call">
          ✎
        </Pill>
      </div>
      <div className="flex flex-wrap items-center gap-2 text-xs text-slate-400">
        <label className="flex items-center gap-1">
          His call
          <input value={call} onChange={(e) => set({ cwHisCall: e.target.value.toUpperCase().trim() })} className={`w-24 ${INPUT}`} data-testid="cw-call" />
        </label>
        <span>
          My call: <span className="font-mono text-slate-200">{my || '—'}</span>
        </span>
      </div>
      {last && (
        <div className="mt-1 truncate font-mono text-[11px] text-slate-500" title={last}>
          ostatnio: {last}
        </div>
      )}
      {editing && (
        <div className="mt-2 rounded border border-slate-800 p-2 text-xs text-slate-400" data-testid="cw-editor">
          <label className="mb-1 flex items-center gap-1">
            My call
            <input value={my} onChange={(e) => set({ cwMyCall: e.target.value.toUpperCase().trim() })} className={`w-28 ${INPUT}`} data-testid="cw-my" />
          </label>
          {macros.map((m, i) => (
            <div key={i} className="mt-1 flex gap-1">
              <input value={m.label} onChange={(e) => setMacro(i, { label: e.target.value })} className={`w-20 ${INPUT} normal-case`} />
              <input value={m.text} onChange={(e) => setMacro(i, { text: e.target.value.toUpperCase() })} className={`min-w-0 flex-1 ${INPUT}`} />
            </div>
          ))}
          <div className="mt-1 flex items-center justify-between gap-2">
            <span className="text-[11px]">{'{MY}'} my call · {'{CALL}'} the other station · {'<SK>'} prosign</span>
            <Pill onClick={() => set({ cwMacros: DEFAULT_CW_MACROS })}>Defaults</Pill>
          </div>
        </div>
      )}
    </div>
  )
}
