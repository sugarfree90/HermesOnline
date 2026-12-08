// SPDX-License-Identifier: GPL-2.0-or-later
// TX keys row: the big MOX button with MON (monitor) on its right edge,
// TUNE and the tune power, all the height of MOX. The tune power opens a
// wide slider on click; the mouse wheel over it changes it directly.
// MOX shows the history of the microphone level: all the time with the live
// mic level on (the default), else while you talk.
import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { micLevelBus, useMicMeter } from '../../net/micLevel.ts'
import { getSession, sendCommand, sendDebounced } from '../../net/session.ts'
import { useRadio } from '../../store/radioStore.ts'
import {
  MIC_AIM_DB,
  MIC_HOT_DB,
  micBarFrac,
  micHistoryShown,
  micHistorySource,
  micZone,
  pushHistory,
  tuneLevelToPower,
  tunePowerToLevel,
  type MicZone,
} from './logic.ts'

/** Tune power: 1..100 % of the drive (carrier power, level squared). */
export function clampTunePct(p: number): number {
  return Math.max(1, Math.min(100, Math.round(p)))
}

/** Wheel over the tune power: ±1 % per notch, Shift ±5 %. */
export function wheelTunePct(cur: number, deltaY: number, shift: boolean): number {
  const step = shift ? 5 : 1
  return clampTunePct(cur + (deltaY < 0 ? step : -step))
}

/** A press of MOX longer than this talks until release; a shorter click latches TX. */
export const PTT_HOLD_MS = 400

/**
 * Was MOX held (talk until release) rather than clicked (latch)? Measured
 * between the pointer events' own times, so a busy page that handles the
 * release late does not turn a click into a hold (and drop TX on release).
 */
export function pttHeld(downAt: number, upAt: number): boolean {
  return downAt > 0 && upAt - downAt > PTT_HOLD_MS
}

/** Mic history bars (CSS px): width and pitch; readings kept (more than the widest MOX shows). */
const MIC_BAR_W = 3
const MIC_BAR_PITCH = 4
const MIC_HISTORY_MAX = 400
const MIC_ZONE_COLOR: Record<MicZone, string> = {
  low: 'rgba(255,255,255,0.5)',
  aim: '#6ee7b7',
  hot: '#fcd34d',
  clip: '#fb7185',
}

/**
 * The microphone level history inside MOX: one bar per reading (every 50 ms),
 * newest on the right; two faint lines mark the aim, −6…0 dBFS. During voice
 * TX a reading is the server's MIC meter (the mic peak after the mic gain:
 * what goes on the air), otherwise the peak measured in the browser plus the
 * mic gain (micHistorySource). Drawn imperatively, so the 20 Hz readings
 * never re-render React.
 */
function MicHistory() {
  const ref = useRef<HTMLCanvasElement>(null)
  useEffect(() => {
    const c = ref.current
    const ctx = c?.getContext('2d')
    if (!c || !ctx) return
    const hist: number[] = []
    const draw = () => {
      const dpr = window.devicePixelRatio || 1
      const w = c.clientWidth
      const h = c.clientHeight
      if (!w || !h) return
      const devW = Math.round(w * dpr)
      const devH = Math.round(h * dpr)
      if (c.width !== devW || c.height !== devH) {
        c.width = devW
        c.height = devH
      }
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
      ctx.clearRect(0, 0, w, h)
      ctx.fillStyle = 'rgba(255,255,255,0.22)'
      for (const db of [MIC_AIM_DB, MIC_HOT_DB]) ctx.fillRect(0, Math.round(h - micBarFrac(db) * h), w, 1)
      const n = Math.min(hist.length, Math.floor(w / MIC_BAR_PITCH))
      for (let i = 0; i < n; i++) {
        const db = hist[hist.length - 1 - i]
        const bh = Math.round(micBarFrac(db) * h)
        if (bh <= 0) continue
        ctx.fillStyle = MIC_ZONE_COLOR[micZone(db)]
        ctx.fillRect(w - (i + 1) * MIC_BAR_PITCH, h - bh, MIC_BAR_W, bh)
      }
    }
    const source = () => micHistorySource(micHistoryShown(useRadio.getState()), useMicMeter.getState().status)
    const add = (db: number) => {
      pushHistory(hist, db, MIC_HISTORY_MAX)
      draw()
    }
    let last = useRadio.getState().meters
    const unsubServer = useRadio.subscribe((s) => {
      if (s.meters === last) return
      last = s.meters
      if (s.meters?.mox && source() === 'server') add(s.meters.tx_mic_db)
    })
    const unsubLocal = micLevelBus.subscribe((db) => {
      if (source() === 'local') add(db + (useRadio.getState().txAudio?.MicGainDb ?? 0))
    })
    const ro = new ResizeObserver(draw)
    ro.observe(c)
    draw()
    return () => {
      unsubServer()
      unsubLocal()
      ro.disconnect()
    }
  }, [])
  return (
    <span aria-hidden="true" className="pointer-events-none absolute inset-y-1.5 left-1.5 right-14 overflow-hidden rounded-lg bg-black/35">
      <canvas ref={ref} data-testid="mox-mic-history" className="block h-full w-full" />
    </span>
  )
}

/** Big MOX button: a short click latches TX, holding it talks until release. */
function PttButton({ outOfBand, region, children }: { outOfBand: boolean; region: number; children?: ReactNode }) {
  const mox = useRadio((s) => s.mox)
  const tune = useRadio((s) => s.tune)
  const mine = useRadio((s) => s.txMine)
  const owner = useRadio((s) => s.txOwner)
  const interlock = useRadio((s) => s.interlock)
  const voiceTx = useRadio(micHistoryShown)
  const meter = useMicMeter((m) => m.status)
  const micError = useMicMeter((m) => m.error)
  const history = micHistorySource(voiceTx, meter) !== null
  const noMic = !voiceTx && meter === 'error'
  const pressedAt = useRef(0)
  const busy = (mox || tune) && !mine && owner !== ''
  const down = (e: React.PointerEvent<HTMLButtonElement>) => {
    const s = getSession()
    if (!s) return
    if (mox && mine) {
      pressedAt.current = 0
      void s.ptt(false).catch(() => undefined)
      return
    }
    if (outOfBand) return
    try {
      e.currentTarget.setPointerCapture(e.pointerId)
    } catch {
      /* ignore if synthetic event */
    }
    pressedAt.current = e.timeStamp || performance.now()
    void s.ptt(true).catch(() => undefined)
  }
  const up = (e?: React.PointerEvent<HTMLButtonElement>) => {
    if (e) {
      try {
        if (e.currentTarget.hasPointerCapture(e.pointerId)) e.currentTarget.releasePointerCapture(e.pointerId)
      } catch {
        /* ignore */
      }
    }
    if (pttHeld(pressedAt.current, e?.timeStamp || performance.now())) void getSession()?.ptt(false).catch(() => undefined)
    pressedAt.current = 0
  }
  const disabled = busy || !!interlock || (outOfBand && !(mox && mine))
  return (
    <div className="relative h-16 flex-1">
      <button
        type="button"
        data-testid="ptt"
        data-on={mox ? 'true' : 'false'}
        disabled={disabled}
        onPointerDown={down}
        onPointerUp={up}
        onPointerCancel={() => {
          if (pressedAt.current) void getSession()?.ptt(false).catch(() => undefined)
          pressedAt.current = 0
        }}
        onPointerLeave={(e) => pressedAt.current && up(e)}
        title={
          interlock
            ? `interlock: ${interlock}`
            : outOfBand
              ? `Outside the IARU R${region} band plan`
              : busy
                ? `TX in use by ${owner}`
                : `click: latch · hold: talk · Space · Esc = off${noMic ? ` · no microphone: ${micError}` : ''}`
        }
        className={`relative h-full w-full select-none rounded-xl pr-14 font-black tracking-widest transition-colors disabled:cursor-not-allowed disabled:opacity-40 ${
          mox
            ? 'bg-rose-600 text-xl text-white shadow-[0_0_24px_rgba(225,29,72,0.6)]'
            : outOfBand
              ? 'bg-slate-800 text-xs text-amber-300'
              : 'bg-slate-800 text-xl text-slate-200 hover:bg-slate-700'
        }`}
      >
        {history && <MicHistory />}
        {noMic && (
          <span className="pointer-events-none absolute bottom-1 left-2.5 text-[9px] font-bold uppercase tracking-wider text-rose-300" data-testid="mox-no-mic">
            no mic
          </span>
        )}
        <span className={history ? 'relative [text-shadow:0_1px_3px_rgba(0,0,0,0.8)]' : 'relative'}>{mox ? 'TX' : outOfBand ? 'OUT OF BAND' : 'MOX'}</span>
      </button>
      {children}
    </div>
  )
}

/** MON: hear the processed TX audio while transmitting (a sub-button on MOX). */
function MonButton() {
  const on = useRadio((s) => s.txAudio?.Monitor ?? false)
  return (
    <button
      type="button"
      data-testid="mon"
      data-on={on ? 'true' : 'false'}
      onClick={() => sendCommand('set_tx_audio', { Monitor: !on })}
      title="Monitor: hear your processed TX audio while transmitting (with a delay; use headphones)"
      className={`absolute bottom-1.5 right-1.5 top-1.5 z-10 w-12 rounded-lg border text-[11px] font-bold tracking-normal ${
        on ? 'border-sky-400 bg-sky-600 text-white' : 'border-slate-600 bg-slate-900/80 text-slate-300 hover:bg-slate-700'
      }`}
    >
      MON
    </button>
  )
}

/** Tune power: shows the %, wheel changes it, click opens a wide slider. */
function TunePower() {
  const level = useRadio((s) => s.txAudio?.TuneLevel ?? 0.5)
  const [local, setLocal] = useState<number | null>(null)
  const [open, setOpen] = useState(false)
  const btn = useRef<HTMLButtonElement>(null)
  const pop = useRef<HTMLDivElement>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const pct = local ?? tuneLevelToPower(level)
  const pctRef = useRef(pct)
  pctRef.current = pct

  // like the other sliders: the local value shows while it changes, the server's after
  const set = useCallback((p: number) => {
    const v = clampTunePct(p)
    setLocal(v)
    sendDebounced('tunelvl', 'set_tx_audio', { TuneLevel: tunePowerToLevel(v) }, 60)
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(() => setLocal(null), 800)
  }, [])
  useEffect(
    () => () => {
      if (timer.current) clearTimeout(timer.current)
    },
    [],
  )

  useEffect(() => {
    const el = btn.current
    if (!el) return
    const onWheel = (e: WheelEvent) => {
      e.preventDefault()
      set(wheelTunePct(pctRef.current, e.deltaY, e.shiftKey))
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
  }, [set])

  useEffect(() => {
    if (!open) return
    const away = (e: PointerEvent) => {
      const t = e.target as Node
      if (!pop.current?.contains(t) && !btn.current?.contains(t)) setOpen(false)
    }
    const esc = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false)
    document.addEventListener('pointerdown', away)
    document.addEventListener('keydown', esc)
    return () => {
      document.removeEventListener('pointerdown', away)
      document.removeEventListener('keydown', esc)
    }
  }, [open])

  return (
    <div className="relative">
      <button
        ref={btn}
        type="button"
        data-testid="tune-power"
        onClick={() => setOpen(!open)}
        title="TUNE power (% of the drive). Click: slider · wheel: ±1 % (Shift ±5 %)"
        className={`flex h-16 w-16 cursor-ns-resize select-none flex-col items-center justify-center rounded-xl border font-mono ${
          open ? 'border-amber-400 bg-slate-800 text-amber-200' : 'border-slate-700 bg-slate-800 text-slate-200 hover:bg-slate-700'
        }`}
      >
        <span className="text-base font-bold tabular-nums">{pct}%</span>
        <span className="text-[9px] uppercase tracking-wider text-slate-400">tune pwr</span>
      </button>
      {open && (
        <div ref={pop} className="absolute right-0 top-full z-30 mt-1 w-80 rounded-xl border border-slate-700 bg-slate-900 p-3 shadow-2xl" data-testid="tune-power-popup">
          <div className="mb-2 flex items-center justify-between text-xs text-slate-400">
            <span>TUNE power</span>
            <span className="font-mono text-base font-bold text-amber-200 tabular-nums">{pct}%</span>
          </div>
          <input
            type="range"
            min={1}
            max={100}
            step={1}
            value={pct}
            autoFocus
            onChange={(e) => set(Number(e.target.value))}
            className="h-3 w-full cursor-pointer accent-amber-400"
            data-testid="tune-power-slider"
          />
          <div className="mt-2 flex gap-1">
            {[10, 25, 50, 100].map((p) => (
              <button
                key={p}
                type="button"
                onClick={() => set(p)}
                className={`flex-1 rounded border px-1 py-0.5 text-xs ${pct === p ? 'border-amber-400 bg-amber-500 text-slate-950' : 'border-slate-700 bg-slate-800 text-slate-300 hover:bg-slate-700'}`}
              >
                {p}%
              </button>
            ))}
          </div>
          <p className="mt-2 text-[11px] text-slate-500">Carrier power as a share of the drive: 25 % gives a quarter of the full output.</p>
        </div>
      )}
    </div>
  )
}

/** The TX keys row of the Transmit card. */
export default function TxKeys({ outOfBand, region }: { outOfBand: boolean; region: number }) {
  const tune = useRadio((s) => s.tune)
  const mine = useRadio((s) => s.txMine)
  const io = useRadio((s) => s.server?.ioboard)
  const atuTuning = Boolean(io?.present && io?.control && io?.atu === 'tuning')
  const autoAtu = Boolean(io?.present && io?.control && io?.atu_auto)
  const tuneOn = (tune && mine) || atuTuning
  return (
    <div className="mb-3 flex gap-2" data-testid="tx-keys">
      <PttButton outOfBand={outOfBand} region={region}>
        <MonButton />
      </PttButton>
      <button
        type="button"
        data-testid="tune"
        data-on={tuneOn ? 'true' : 'false'}
        disabled={outOfBand && !tuneOn}
        onClick={() => void getSession()?.ptt(!tuneOn, true).catch(() => undefined)}
        title={
          outOfBand
            ? `Outside the IARU R${region} band plan`
            : autoAtu
              ? 'TUNE + ATU Auto: starts the ATU tuning on the HL2 IO board and drops the carrier once tuned'
              : 'Tune carrier'
        }
        className={`flex h-16 w-16 select-none flex-col items-center justify-center rounded-xl border text-sm font-bold tracking-wider disabled:cursor-not-allowed disabled:opacity-40 ${
          tuneOn ? 'border-amber-400 bg-amber-500 text-slate-950 shadow-[0_0_18px_rgba(245,158,11,0.5)]' : 'border-slate-700 bg-slate-800 text-slate-200 hover:bg-slate-700'
        }`}
      >
        <span>{atuTuning ? 'ATU…' : 'TUNE'}</span>
        {autoAtu && !atuTuning && <span className="text-[9px] font-mono uppercase tracking-normal text-amber-300">ATU Auto</span>}
      </button>
      <TunePower />
    </div>
  )
}
