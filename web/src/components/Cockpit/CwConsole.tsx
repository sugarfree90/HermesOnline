// SPDX-License-Identifier: GPL-2.0-or-later
// CW console (opened from the top bar): the other station's call at the top,
// quick replies filled in with it (F1–F8), free text, and the server's CW
// decoder reading what RX1 hears. Sending goes through the HL2 keyer (CWX):
// the same bandplan, interlock and ownership rules as MOX, Esc stops at once.
import { useEffect, useRef, useState } from 'react'
import { getSession, sendCommand } from '../../net/session.ts'
import { useCwDecode } from '../../store/cwDecode.ts'
import { useDisplay } from '../../store/displayStore.ts'
import { useRadio } from '../../store/radioStore.ts'
import { inBandplan } from '../Panafall/bandplan.ts'
import { CW_MAX_WPM, CW_MIN_WPM, DEFAULT_CW_MACROS, clampWpm, type CwMacro } from './cw.ts'
import { prepareCw } from './CwxPanel.tsx'
import { Pill } from './ui.tsx'

const INPUT = 'rounded border border-slate-700 bg-slate-950 px-1.5 py-0.5 font-mono uppercase text-slate-100 outline-none focus:border-sky-500'

/** A quick reply as it will go out: {MY} / {CALL} filled in, a gap marked "?" while empty. */
export function previewMacro(text: string, my: string, call: string): string {
  return text
    .replace(/\{MY\}/gi, my.trim().toUpperCase() || '{MY}')
    .replace(/\{CALL\}/gi, call.trim().toUpperCase() || '{CALL}')
}

/** A call sign picked from decoded text (letters and digits with a digit, 3–10 long), or null. */
export function callFromWord(word: string): string | null {
  const w = word.toUpperCase().replace(/[^A-Z0-9/]/g, '')
  return w.length >= 3 && w.length <= 10 && /[0-9]/.test(w) && /[A-Z]/.test(w) ? w : null
}

function Decoder({ onCall }: { onCall: (c: string) => void }) {
  const text = useCwDecode((s) => s.text)
  const wpm = useCwDecode((s) => s.wpm)
  const snr = useCwDecode((s) => s.snrDb)
  const clear = useCwDecode((s) => s.clear)
  const cw = useRadio((s) => s.mode === 'CWU' || s.mode === 'CWL')
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const el = box.current
    if (el) el.scrollTop = el.scrollHeight
  }, [text])
  const words = text.split(/(\s+)/)
  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col" data-testid="cw-decoder">
      <div className="mb-1 flex items-center gap-2 text-xs text-slate-400">
        <span className="font-semibold text-slate-300">Decoder</span>
        <span className="font-mono" title="speed the decoder follows · tone over noise">
          {wpm ? `${wpm} WPM · ${snr} dB` : '—'}
        </span>
        <span className="ml-auto text-[11px] text-slate-500" title="click a call sign in the text to put it in the Call field">
          click a call to answer it
        </span>
        <Pill onClick={clear} testId="cw-decoder-clear">
          Clear
        </Pill>
      </div>
      <div ref={box} className="min-h-[72px] flex-1 overflow-y-auto whitespace-pre-wrap break-words rounded border border-slate-800 bg-slate-950 p-2 font-mono text-sm leading-relaxed text-emerald-300" data-testid="cw-decoded">
        {!cw && <span className="text-slate-500">The decoder reads RX1 in CWU / CWL, at the CW pitch.</span>}
        {words.map((w, i) => {
          const c = callFromWord(w)
          return c ? (
            <button key={i} type="button" onClick={() => onCall(c)} className="rounded text-amber-200 hover:bg-amber-500/20" title={`answer ${c}`}>
              {w}
            </button>
          ) : (
            <span key={i}>{w}</span>
          )
        })}
      </div>
    </div>
  )
}

export default function CwConsole({ onClose }: { onClose: () => void }) {
  const mode = useRadio((s) => s.mode)
  const active = useRadio((s) => s.cwxActive)
  const mine = useRadio((s) => s.txMine)
  const interlock = useRadio((s) => s.interlock)
  const region = useRadio((s) => s.bandplan.region)
  const outOfBand = useRadio((s) => s.bandplan.block_tx_outside && !inBandplan(s.bandplan.region, s.txHz))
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
  const callRef = useRef<HTMLInputElement>(null)
  const cw = mode === 'CWU' || mode === 'CWL'

  const blocked = !cw
    ? 'Switch to CWU or CWL to send CW'
    : interlock
      ? `TX locked: ${interlock}`
      : outOfBand
        ? `Outside the IARU R${region} band plan: no CW will be sent`
        : busy
          ? 'The transmitter is busy (MOX / TUNE or another operator): release it first'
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
  const sendRef = useRef(send)
  sendRef.current = send
  const macrosRef = useRef(macros)
  macrosRef.current = macros

  // F1–F8 send the quick replies while the console is open
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const m = /^F([1-8])$/.exec(e.key)
      if (!m || e.altKey || e.ctrlKey || e.metaKey) return
      const mac = macrosRef.current[Number(m[1]) - 1]
      if (!mac) return
      e.preventDefault()
      sendRef.current(mac.text)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  const setMacro = (i: number, patch: Partial<CwMacro>) => set({ cwMacros: macros.map((m, j) => (j === i ? { ...m, ...patch } : m)) })
  const status = active ? `SENDING ${sendingWpm} WPM` : blocked ? (cw ? 'blocked' : 'not in CW') : 'ready'

  return (
    <section className="flex max-h-[42vh] min-h-[180px] gap-3 rounded-xl border border-slate-800 bg-slate-900/80 p-2" data-testid="cw-console">
      <div className="flex w-[min(560px,55%)] shrink-0 flex-col gap-2 overflow-y-auto">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-xs font-semibold text-slate-300">CW Console</span>
          <span className={`text-xs ${active ? 'font-semibold text-rose-400' : blocked ? 'text-amber-300' : 'text-slate-500'}`} data-testid="cw-console-status">
            {status}
          </span>
          {!cw && (
            <>
              <Pill onClick={() => sendCommand('set_mode', { mode: 'CWU' })} testId="cw-console-cwu">
                CWU
              </Pill>
              <Pill onClick={() => sendCommand('set_mode', { mode: 'CWL' })}>CWL</Pill>
            </>
          )}
          <button type="button" onClick={onClose} className="ml-auto rounded px-1.5 text-slate-400 hover:bg-slate-800 hover:text-slate-200" title="close the CW console" data-testid="cw-console-close">
            ×
          </button>
        </div>

        <div className="flex flex-wrap items-end gap-3">
          <label className="flex flex-col text-[11px] text-slate-400">
            Call
            <input
              ref={callRef}
              autoFocus
              value={call}
              onChange={(e) => set({ cwHisCall: e.target.value.toUpperCase().replace(/\s/g, '') })}
              placeholder="their call"
              className={`w-40 text-lg font-bold placeholder:text-sm placeholder:font-normal placeholder:normal-case ${INPUT}`}
              data-testid="cw-console-call"
            />
          </label>
          <button type="button" onClick={() => set({ cwHisCall: '' })} className="mb-1 rounded px-1 text-xs text-slate-500 hover:bg-slate-800 hover:text-slate-300" title="clear the call">
            clear
          </button>
          <label className="flex flex-col text-[11px] text-slate-400">
            My call
            <input value={my} onChange={(e) => set({ cwMyCall: e.target.value.toUpperCase().trim() })} className={`w-28 text-sm ${INPUT}`} data-testid="cw-console-my" />
          </label>
          <label className="flex flex-col text-[11px] text-slate-400">
            Speed
            <span className="flex items-center gap-1">
              <input
                type="range"
                min={CW_MIN_WPM}
                max={CW_MAX_WPM}
                value={wpm}
                onChange={(e) => set({ cwWpm: clampWpm(Number(e.target.value)) })}
                className="w-28 accent-sky-500"
                data-testid="cw-console-wpm"
              />
              <span className="w-14 font-mono text-xs text-slate-200">{wpm} WPM</span>
            </span>
          </label>
        </div>

        <div className="grid grid-cols-2 gap-1 sm:grid-cols-4" data-testid="cw-console-macros">
          {macros.slice(0, 8).map((m, i) => (
            <button
              key={i}
              type="button"
              onClick={() => send(m.text)}
              className="flex min-w-0 flex-col items-start rounded-md border border-slate-700 bg-slate-800 px-2 py-1 text-left hover:border-sky-600 hover:bg-slate-700"
              title={previewMacro(m.text, my, call)}
              data-testid={`cw-console-macro-${i}`}
            >
              <span className="text-xs font-semibold text-slate-200">
                <span className="mr-1 font-mono text-[10px] text-slate-500">F{i + 1}</span>
                {m.label || `M${i + 1}`}
              </span>
              <span className="w-full truncate font-mono text-[10px] text-slate-400">{previewMacro(m.text, my, call)}</span>
            </button>
          ))}
        </div>

        <form
          className="flex gap-1"
          onSubmit={(e) => {
            e.preventDefault()
            if (send(text)) setText('')
          }}
        >
          <input
            value={text}
            onChange={(e) => setText(e.target.value.toUpperCase())}
            placeholder="free text · Enter sends · Esc stops"
            maxLength={400}
            className={`min-w-0 flex-1 text-xs placeholder:normal-case ${INPUT}`}
            data-testid="cw-console-text"
          />
          <button type="submit" className="rounded-md border border-sky-600 bg-sky-700 px-3 text-xs font-semibold text-white hover:bg-sky-600" data-testid="cw-console-send">
            Send
          </button>
          <Pill on={active} tone="rose" disabled={!(active && mine)} onClick={() => getSession()?.cwStop()} title="stop the message (also Esc)" testId="cw-console-stop">
            STOP
          </Pill>
          <Pill on={editing} onClick={() => setEditing(!editing)} title="edit the quick replies">
            ✎
          </Pill>
        </form>
        {last && (
          <div className="truncate font-mono text-[11px] text-slate-500" title={last}>
            last sent: {last}
          </div>
        )}
        {editing && (
          <div className="rounded border border-slate-800 p-2 text-xs text-slate-400" data-testid="cw-console-editor">
            {macros.map((m, i) => (
              <div key={i} className="mt-1 flex items-center gap-1">
                <span className="w-6 font-mono text-[10px] text-slate-500">F{i + 1}</span>
                <input value={m.label} onChange={(e) => setMacro(i, { label: e.target.value })} className={`w-20 text-xs normal-case ${INPUT}`} />
                <input value={m.text} onChange={(e) => setMacro(i, { text: e.target.value.toUpperCase() })} className={`min-w-0 flex-1 text-xs ${INPUT}`} />
              </div>
            ))}
            <div className="mt-1 flex items-center justify-between gap-2">
              <span className="text-[11px]">{'{MY}'} my call · {'{CALL}'} the Call field · {'<SK>'} prosign</span>
              <Pill onClick={() => set({ cwMacros: DEFAULT_CW_MACROS })}>Defaults</Pill>
            </div>
          </div>
        )}
      </div>
      <Decoder
        onCall={(c) => {
          set({ cwHisCall: c })
          callRef.current?.focus()
        }}
      />
    </section>
  )
}
