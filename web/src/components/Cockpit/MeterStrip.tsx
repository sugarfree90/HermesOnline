// SPDX-License-Identifier: GPL-2.0-or-later
// RX: analogue-style S-meter with dBm; TX: forward / reflected power, SWR,
// PA current and TX FIFO fill. TX meters live in their own component so
// RX never subscribes to 20 Hz TX fields.
import { useRef } from 'react'
import { useRadio } from '../../store/radioStore.ts'
import { LEVEL_TEXT, ampMeterMax, holdPeak, sMeterFrac, sUnits, swrLevel } from './logic.ts'

const S_TICKS: [string, number][] = [
  ['1', -121],
  ['3', -109],
  ['5', -97],
  ['7', -85],
  ['9', -73],
  ['+20', -53],
  ['+40', -33],
  ['+60', -13],
]

function SMeter() {
  const dbm = useRadio((s) => s.meters?.s_dbm ?? -200)
  const units = useRadio((s) => s.meters?.s_units)
  const peak = useRef({ v: -200, t: 0 })
  const now = Date.now()
  if (dbm > peak.current.v || now - peak.current.t > 1200) peak.current = { v: dbm, t: now }
  const f = sMeterFrac(dbm)
  const baseFrac = Math.min(1, f / 0.6)
  const overFrac = Math.max(0, Math.min(1, (f - 0.6) / 0.4))
  return (
    <div className="flex min-w-[320px] flex-1 items-center gap-3" data-testid="s-meter" data-dbm={dbm.toFixed(1)}>
      <div className="w-16 text-right font-mono tabular-nums text-lg font-semibold text-emerald-300">
        {dbm > -190 ? (units && units !== '—' ? units : sUnits(dbm)) : '—'}
      </div>
      <div className="relative flex-1">
        <div className="relative h-3 overflow-hidden rounded bg-slate-800">
          <div
            className="absolute inset-y-0 left-0 w-[60%] bg-gradient-to-r from-emerald-600 via-emerald-400 to-emerald-300"
            style={{ transform: `scaleX(${baseFrac})`, transformOrigin: 'left center' }}
          />
          {overFrac > 0 && (
            <div
              className="absolute inset-y-0 left-[60%] w-[40%] bg-gradient-to-r from-amber-400 to-rose-500"
              style={{ transform: `scaleX(${overFrac})`, transformOrigin: 'left center' }}
            />
          )}
          <div className="absolute inset-y-0 w-0.5 bg-white/80" style={{ left: `${sMeterFrac(peak.current.v) * 100}%` }} />
        </div>
        <div className="relative mt-0.5 h-3 font-mono text-[10px] text-slate-500">
          {S_TICKS.map(([l, d], idx) => (
            <span
              key={l}
              className={`absolute ${idx === S_TICKS.length - 1 ? 'right-0' : '-translate-x-1/2'} ${d > -73 ? 'text-rose-400/80' : ''}`}
              style={idx === S_TICKS.length - 1 ? undefined : { left: `${sMeterFrac(d) * 100}%` }}
            >
              {l}
            </span>
          ))}
        </div>
      </div>
      <div className="w-24 font-mono tabular-nums text-sm text-slate-300">{dbm > -190 ? `${dbm.toFixed(1)} dBm` : '—'}</div>
    </div>
  )
}

function TxBar({ label, value, max, unit, digits = 1, cls = '', peak }: { label: string; value: number; max: number; unit: string; digits?: number; cls?: string; peak?: boolean }) {
  const norm = Math.max(0, Math.min(1, value / max))
  const held = useRef({ v: 0, t: 0 })
  if (peak) held.current = holdPeak(held.current, value, Date.now())
  return (
    <div className="flex min-w-[130px] flex-1 items-center gap-2">
      <span className="w-10 text-[11px] text-slate-400">{label}</span>
      <div className="relative h-2.5 flex-1 overflow-hidden rounded bg-slate-800">
        <div className="h-full w-full bg-rose-500" style={{ transform: `scaleX(${norm})`, transformOrigin: 'left center' }} />
        {peak && <div className="absolute inset-y-0 w-0.5 bg-white/80" style={{ left: `${Math.min(1, held.current.v / max) * 100}%` }} />}
      </div>
      <span className={`w-16 text-right font-mono tabular-nums text-xs ${cls || 'text-slate-200'}`}>
        {value.toFixed(digits)}
        {unit}
      </span>
    </div>
  )
}

/** The amplifier's forward power in place of the S-meter (amp settings:
 *  power_in_meter), with a 1 s peak hold like the S-meter's. */
function AmpPowerMeter() {
  const amp = useRadio((s) => s.amp)
  const w = amp?.fwd_w ?? null
  const held = useRef({ v: 0, t: 0 })
  const top = useRef(0) // the scale only grows during a transmission
  if (!amp?.enabled || !amp.power_in_meter || w == null) return null
  const now = Date.now()
  held.current = holdPeak(held.current, w, now)
  top.current = Math.max(top.current, held.current.v)
  const max = ampMeterMax(amp.power_meter_max_w, top.current)
  const frac = (v: number) => Math.max(0, Math.min(1, v / max))
  return (
    <div className="flex min-w-[320px] flex-[2] items-center gap-3" data-testid="amp-power-meter" data-w={w.toFixed(1)}>
      <div className={`w-20 text-right font-mono tabular-nums text-lg font-semibold ${amp.stale ? 'text-slate-500' : 'text-amber-200'}`} title={amp.stale ? 'amplifier telemetry stale' : 'amplifier forward power'}>
        {w.toFixed(w < 10 ? 1 : 0)} W
      </div>
      <div className="relative flex-1">
        <div className="relative h-3 overflow-hidden rounded bg-slate-800">
          <div className="absolute inset-y-0 left-0 w-full bg-gradient-to-r from-amber-600 via-amber-400 to-rose-500" style={{ transform: `scaleX(${frac(w)})`, transformOrigin: 'left center' }} />
          <div className="absolute inset-y-0 w-0.5 bg-white/90" style={{ left: `${frac(held.current.v) * 100}%` }} />
        </div>
        <div className="relative mt-0.5 flex h-3 justify-between font-mono text-[10px] text-slate-500">
          <span>AMP</span>
          <span>{max / 2}</span>
          <span>{max} W</span>
        </div>
      </div>
      <div className="w-24 font-mono tabular-nums text-sm text-slate-300" title="peak over the last second">
        pk {held.current.v.toFixed(held.current.v < 10 ? 1 : 0)} W
      </div>
    </div>
  )
}

function TxMeters() {
  const m = useRadio((s) => s.meters)
  const swr = m?.hl2_swr ?? 1
  return (
    <>
      <span className="rounded bg-rose-600 px-2 py-0.5 text-xs font-bold text-white">TX</span>
      <AmpPowerMeter />
      <TxBar label="FWD" value={m?.hl2_fwd_w ?? 0} max={6} unit=" W" peak />
      <TxBar label="REV" value={m?.hl2_rev_w ?? 0} max={2} unit=" W" />
      <div className="flex items-center gap-2" data-testid="swr">
        <span className="text-[11px] text-slate-400">SWR</span>
        <span className={`font-mono tabular-nums text-lg font-semibold ${LEVEL_TEXT[swrLevel(swr)]}`}>{swr.toFixed(2)}</span>
        {m?.swr_foldback && (
          <span className="rounded bg-amber-900/80 px-1.5 py-0.5 text-[10px] font-semibold text-amber-200" data-testid="swr-foldback" title="SWR protection lowered the drive">
            FOLDBACK
          </span>
        )}
      </div>
      <TxBar label="PA" value={m?.hl2_pa_a ?? 0} max={2} unit=" A" digits={2} />
      <TxBar label="FIFO" value={m?.tx_fifo_ms ?? 0} max={60} unit=" ms" digits={0} />
    </>
  )
}

export default function MeterStrip() {
  const tx = useRadio((s) => s.mox || s.tune)
  return (
    <div className="flex flex-wrap items-center gap-x-6 gap-y-2 rounded-xl border border-slate-800 bg-slate-900/70 px-3 py-2" data-testid="meter-strip" data-tx={tx ? 'true' : 'false'}>
      {!tx ? <SMeter /> : <TxMeters />}
    </div>
  )
}
