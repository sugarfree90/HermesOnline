// SPDX-License-Identifier: GPL-2.0-or-later
import { useCallback, useEffect, useRef, useState } from 'react'
import { MODES, type ModeName } from '../../api/types.ts'
import { sendCommand, sendDebounced } from '../../net/session.ts'
import { useDisplay } from '../../store/displayStore.ts'
import { useRadio } from '../../store/radioStore.ts'
import { tuneBlocked } from '../../store/vfoLock.ts'
import VfoDisplay from './VfoDisplay.tsx'
import { Pill } from './ui.tsx'
import { AlertBell } from './Alerts.tsx'
import { OperatorBadge, useSecondTick } from './SessionUi.tsx'
import MemoryButtons from './MemoryButtons.tsx'
import RadioPowerButton from './RadioPower.tsx'
import { bandStackTitle, clampOffset, formatOffset, radioStatus } from './logic.ts'

const BANDS = ['160m', '80m', '60m', '40m', '30m', '20m', '17m', '15m', '12m', '10m', '6m']

function Dot({ ok, warn }: { ok: boolean; warn?: boolean }) {
  return <span className={`inline-block h-2 w-2 rounded-full ${ok ? 'bg-emerald-400' : warn ? 'bg-amber-400' : 'bg-rose-500'}`} />
}

/** A door with an arrow leaving it: sign out. (⏻ is the radio power
 *  button, RadioPower.tsx, on a station with a power switch.) */
function SignOutIcon() {
  return (
    <svg viewBox="0 0 20 20" className="h-[18px] w-[18px]" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M8 3H4.5A1.5 1.5 0 0 0 3 4.5v11A1.5 1.5 0 0 0 4.5 17H8" />
      <path d="M12.5 6l4 4-4 4M16.5 10h-9" />
    </svg>
  )
}

function StatusPill({ onSettings, onLogout }: { onSettings: () => void; onLogout?: () => void }) {
  const conn = useRadio((s) => s.conn)
  const radio = useRadio((s) => s.server?.radio)
  const temp = useRadio((s) => (s.meters?.hl2_temp_c != null ? Math.round(s.meters.hl2_temp_c) : null))
  const clip = useRadio((s) => s.meters?.adc_clip ?? false)
  const rtcOk = conn.rtcState === 'connected'
  const now = useSecondTick(radio?.power === 'waiting')
  const hl2 = radioStatus(radio, now)
  return (
    // two rows of four figures (links on top, stream below), the buttons in
    // a fifth column across both rows so they can be larger
    <div
      className="grid grid-cols-[auto_auto_auto_auto_auto] items-center gap-x-2.5 gap-y-0 rounded-lg border border-slate-800 bg-slate-950/70 px-2 py-0.5 font-mono tabular-nums text-[10px] leading-4 text-slate-400"
      data-testid="status-bar"
    >
      <span className="flex items-center gap-1" data-testid="ws-state" data-state={conn.wsConnected ? 'connected' : 'disconnected'}>
        <Dot ok={conn.wsConnected} /> WS
      </span>
      <span className="flex min-w-[66px] items-center gap-1" data-testid="rtc-state" data-state={conn.rtcState}>
        <Dot ok={rtcOk} warn={conn.rtcState === 'new' || conn.rtcState === 'connecting'} /> RTC {conn.rttMs != null ? `${conn.rttMs.toFixed(0)}ms` : conn.rtcState}
      </span>
      <span className="flex items-center gap-1" title={hl2.title} data-testid="hl2-state" data-state={radio?.stream ?? 'none'}>
        <Dot ok={hl2.tone === 'ok'} warn={hl2.tone === 'warn'} /> HL2 {hl2.label}
      </span>
      <span className="text-right" title="HL2 PA temperature">{temp != null ? `${temp}°C` : '—'}</span>
      <span title="audio stream">{conn.audioKbps.toFixed(0)} kbps</span>
      <span data-testid="spectrum-fps" title="spectrum frames per second">
        {conn.spectrumFps} fps
      </span>
      <span className={`flex items-center gap-1 ${clip ? 'text-rose-400' : ''}`} title="ADC overload" data-testid="adc-clip">
        <span className={`inline-block h-2 w-2 rounded-full ${clip ? 'bg-rose-500 shadow-[0_0_6px_2px_rgba(244,63,94,0.7)]' : 'bg-slate-700'}`} /> CLIP
      </span>
      <span className="col-start-5 row-span-2 row-start-1 flex items-center gap-0.5 border-l border-slate-800 pl-1.5">
        <OperatorBadge />
        <AlertBell />
        <RadioPowerButton />
        <button
          type="button"
          onClick={onSettings}
          className="flex h-8 w-8 items-center justify-center rounded-md font-sans text-[19px] leading-none text-slate-300 hover:bg-slate-800"
          title="settings"
          data-testid="open-settings"
        >
          ⚙
        </button>
        {onLogout && (
          <button
            type="button"
            onClick={onLogout}
            className="flex h-8 w-8 items-center justify-center rounded-md text-slate-300 hover:bg-slate-800"
            title="Sign out (the next visit asks for the password)"
            aria-label="Sign out"
            data-testid="sign-out"
          >
            <SignOutIcon />
          </button>
        )}
      </span>
    </div>
  )
}

const OFFSET_HELP = {
  rit: 'RIT: moves only the receiver (VFO A); the transmitter stays on the VFO frequency',
  xit: 'XIT: moves only the transmitter (from VFO A, in split from VFO B); the receiver stays',
}

/** RIT / XIT: switch, offset (wheel ±10 Hz, Shift ±100 Hz, double click to type) and zero. */
export function OffsetControl({ kind }: { kind: 'rit' | 'xit' }) {
  const on = useRadio((s) => (kind === 'rit' ? s.ritOn : s.xitOn))
  const hz = useRadio((s) => (kind === 'rit' ? s.ritHz : s.xitHz))
  const cmd = kind === 'rit' ? 'set_rit' : 'set_xit'
  const [local, setLocal] = useState<number | null>(null)
  const [edit, setEdit] = useState<string | null>(null)
  const ref = useRef<HTMLSpanElement>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const shown = local ?? hz
  const shownRef = useRef(shown)
  shownRef.current = shown

  // like the sliders: the local value shows while it changes, the server's after
  const setHz = useCallback(
    (v: number) => {
      const n = clampOffset(v)
      setLocal(n)
      sendDebounced(cmd, cmd, { hz: n }, 60)
      if (timer.current) clearTimeout(timer.current)
      timer.current = setTimeout(() => setLocal(null), 800)
    },
    [cmd],
  )
  useEffect(
    () => () => {
      if (timer.current) clearTimeout(timer.current)
    },
    [],
  )
  const editing = edit != null
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const onWheel = (e: WheelEvent) => {
      e.preventDefault()
      const step = e.shiftKey ? 100 : 10
      setHz(shownRef.current + (e.deltaY < 0 ? step : -step))
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
  }, [setHz, editing])

  const tone = kind === 'rit' ? 'text-sky-300' : 'text-rose-300'
  return (
    <div className="flex items-center gap-1" data-testid={kind}>
      <Pill on={on} tone={kind === 'rit' ? 'sky' : 'rose'} onClick={() => sendCommand(cmd, { on: !on })} title={OFFSET_HELP[kind]} testId={`${kind}-toggle`} className="w-11 px-1">
        {kind.toUpperCase()}
      </Pill>
      {editing ? (
        <form
          onSubmit={(e) => {
            e.preventDefault()
            const n = Number(edit.replace(',', '.').replace('−', '-'))
            if (Number.isFinite(n)) setHz(n)
            setEdit(null)
          }}
        >
          <input
            autoFocus
            value={edit}
            onChange={(e) => setEdit(e.target.value)}
            onBlur={() => setEdit(null)}
            onKeyDown={(e) => e.key === 'Escape' && setEdit(null)}
            placeholder="Hz"
            className="w-16 rounded bg-slate-950 px-1 text-right font-mono text-xs text-slate-100 outline outline-sky-600"
          />
        </form>
      ) : (
        <span
          ref={ref}
          onDoubleClick={() => setEdit(String(shown))}
          title={`${OFFSET_HELP[kind]}\nwheel: ±10 Hz (Shift: ±100 Hz) · double click: type in Hz · range ±9999 Hz`}
          className={`w-16 cursor-ns-resize select-none rounded bg-slate-900 px-1 text-right font-mono text-xs tabular-nums ${on ? tone : 'text-slate-500'}`}
          data-testid={`${kind}-hz`}
        >
          {formatOffset(shown)} Hz
        </span>
      )}
      <button type="button" onClick={() => setHz(0)} className="rounded px-1 text-[11px] text-slate-400 hover:bg-slate-800" title={`${kind.toUpperCase()} to 0 Hz`}>
        0
      </button>
    </div>
  )
}

export default function TopBar({
  onSettings,
  onLogout,
  cwConsole = false,
  onCwConsole,
  antOpen = false,
  onAntennas,
}: {
  onSettings: () => void
  onLogout?: () => void
  cwConsole?: boolean
  onCwConsole?: () => void
  antOpen?: boolean
  onAntennas?: () => void
}) {
  const vfoA = useRadio((s) => s.vfoA)
  const vfoB = useRadio((s) => s.vfoB)
  const split = useRadio((s) => s.split)
  const active = useRadio((s) => s.activeVfo)
  const setActive = useRadio((s) => s.setActiveVfo)
  const mode = useRadio((s) => s.mode)
  const band = useRadio((s) => s.band)
  const stacks = useRadio((s) => s.server?.band_stack)
  const ctun = useRadio((s) => s.ctun)
  const wide = useRadio((s) => s.server?.wideband ?? false)
  const io = useRadio((s) => s.server?.ioboard)
  const mox = useRadio((s) => s.mox || s.tune)
  const lock = useDisplay((s) => s.vfoLock)
  const setPrefs = useDisplay((s) => s.set)

  const setA = useCallback((hz: number) => {
    if (!tuneBlocked()) sendCommand('set_freq', { vfo: 'a', hz })
  }, [])
  const setB = useCallback((hz: number) => {
    if (!tuneBlocked()) sendCommand('set_freq', { vfo: 'b', hz })
  }, [])

  return (
    <div className="flex flex-wrap items-center gap-x-5 gap-y-2 px-1">
      <div className="flex items-center gap-4">
        <div onClick={() => setActive('A')} className={`rounded-lg px-2 py-1 ${mox ? 'bg-rose-950/70 ring-1 ring-rose-600' : active === 'A' ? 'bg-slate-900' : ''}`}>
          <VfoDisplay hz={vfoA} onChange={setA} label="A" active={active === 'A'} testId="vfo-a" locked={lock} />
        </div>
        <div className="flex flex-col gap-1">
          <div onClick={() => setActive('B')} className={`rounded px-1 ${active === 'B' ? 'bg-slate-900' : ''}`}>
            <VfoDisplay hz={vfoB} onChange={setB} size="sm" label="B" active={active === 'B'} testId="vfo-b" locked={lock} />
          </div>
          <div className="flex gap-1">
            <Pill
              disabled={lock}
              onClick={() => {
                sendCommand('set_freq', { vfo: 'a', hz: vfoB })
                sendCommand('set_freq', { vfo: 'b', hz: vfoA })
              }}
              title="swap A and B"
            >
              A↔B
            </Pill>
            <Pill disabled={lock} onClick={() => sendCommand('set_freq', { vfo: 'b', hz: vfoA })} title="copy A to B">
              A→B
            </Pill>
            <Pill on={split} tone="amber" onClick={() => sendCommand('set_split', { on: !split })} testId="split">
              Split
            </Pill>
            <Pill
              on={lock}
              tone="amber"
              onClick={() => setPrefs({ vfoLock: !lock })}
              title={lock ? 'VFO locked: click to unlock' : 'Lock the VFO: knobs, panorama, bands and arrows will not retune the radio (RIT / XIT still work)'}
              testId="vfo-lock"
            >
              {lock ? '🔒' : '🔓'}
            </Pill>
          </div>
        </div>
      </div>

      <div className="flex flex-col gap-1" data-testid="rit-xit">
        <OffsetControl kind="rit" />
        <OffsetControl kind="xit" />
      </div>

      <div className="flex flex-col gap-1">
        <div className="flex flex-wrap gap-1" data-testid="bands">
          {BANDS.map((b) => {
            const st = stacks?.[b]
            const cur = band === b && st && st.entries.length > 1 ? `${st.cur + 1}/${st.entries.length}` : null
            return (
              <Pill
                key={b}
                on={band === b}
                disabled={lock}
                onClick={() => {
                  if (!tuneBlocked()) sendCommand('set_band', { band: b })
                }}
                title={bandStackTitle(b, st, band === b)}
                testId={`band-${b}`}
              >
                {b.replace('m', '')}
                {cur && <sup className="ml-0.5 text-[9px] opacity-75">{cur}</sup>}
              </Pill>
            )
          })}
          <span className="mx-1 w-px self-stretch bg-slate-700" />
          <MemoryButtons />
        </div>
        <div className="flex flex-wrap items-center gap-1" data-testid="modes">
          {MODES.map((m: ModeName) => (
            <Pill key={m} on={mode === m} onClick={() => sendCommand('set_mode', { mode: m })} testId={`mode-${m}`}>
              {m}
            </Pill>
          ))}
          <Pill on={ctun} onClick={() => sendCommand('set_ctun', { on: !ctun })} title="click-tune inside the span without moving the NCO" testId="ctun">
            CTUN
          </Pill>
          <Pill on={wide} onClick={() => sendCommand('set_wideband', { on: !wide })} title="HL2 wideband bandscope 0–30 MHz (raw ADC); click it to tune VFO A" testId="wideband-toggle">
            WB
          </Pill>
          <Pill on={cwConsole} onClick={onCwConsole} title="CW console: send CW with quick replies and read the CW decoder" testId="cw-console-toggle">
            CW Console
          </Pill>
          <Pill
            on={antOpen || (!!io?.present && io.rx_ant !== io.tx_ant)}
            tone={io?.present && io.rx_ant !== io.tx_ant ? 'amber' : 'sky'}
            onClick={onAntennas}
            title="HL2 antennas (RX / TX, the per-band matrix as in Thetis, RF1 / AltRX / PureSignal input, ATU)"
            testId="antennas-toggle"
          >
            {io?.present ? `ANT ${io.rx_ant === io.tx_ant ? io.rx_ant + 1 : `${io.rx_ant + 1}/${io.tx_ant + 1}`}` : 'ANT'}
          </Pill>
        </div>
      </div>

      <div className="ml-auto">
        <StatusPill onSettings={onSettings} onLogout={onLogout} />
      </div>
    </div>
  )
}
