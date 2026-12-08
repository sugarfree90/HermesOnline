// SPDX-License-Identifier: GPL-2.0-or-later
import { useState, type ReactNode } from 'react'
import { PAN_AVG_MS, WF_SPEEDS, useDisplay } from '../../store/displayStore.ts'
import { useRadio } from '../../store/radioStore.ts'
import { sendCommand } from '../../net/session.ts'
import { PALETTES, type PaletteName } from './palettes.ts'
import type { PacerStats } from './pacer.ts'
import { MAX_ZOOM, ZOOM_PRESETS, formatSpanKhz, spanKhzForZoom, spanKhzPresets, zoomForSpanKhz } from './scale.ts'

const STEPS = [1, 10, 50, 100, 250, 500, 1000, 2500, 5000, 10000]

function Toggle({ on, onClick, children, title }: { on: boolean; onClick: () => void; children: ReactNode; title?: string }) {
  return (
    <button
      type="button"
      title={title}
      onClick={onClick}
      className={`rounded px-2 py-0.5 text-xs ${on ? 'bg-sky-600 text-white' : 'bg-slate-800 text-slate-300 hover:bg-slate-700'}`}
    >
      {children}
    </button>
  )
}

function Slider(p: { label: string; value: number; min: number; max: number; onChange: (v: number) => void; unit?: string }) {
  return (
    <label className="flex items-center gap-1 text-xs text-slate-400" title={p.label}>
      <span>{p.label}</span>
      <input type="range" min={p.min} max={p.max} step={1} value={p.value} onChange={(e) => p.onChange(Number(e.target.value))} className="h-1 w-20 accent-sky-500" />
      <span className="w-12 font-mono text-slate-300">
        {Math.round(p.value)}
        {p.unit ?? ''}
      </span>
    </label>
  )
}

/** Render statistics of the last second (shown in the toolbar). */
export interface PanafallFps {
  draw: number
  data: number
  /** longest gap between animation ticks (ms) */
  gapMs: number
  /** gaps over 50 ms (visible stutter) */
  janks: number
  /** average draw cost (ms) */
  drawMs: number
  /** ticks driven by the stand-by timer (browser paused rAF) */
  timer: number
  /** the window had focus */
  focused: boolean
  pacer: PacerStats | null
}

/** True when the last second had a visible stall. */
export function stuttered(f: PanafallFps): boolean {
  return f.janks > 0 || f.timer > 0
}

/** Tooltip of the fps readout (Polish, for the operator). */
export function fpsDetails(f: PanafallFps): string {
  const lines = [
    `Drawing ${f.draw} fps, data ${f.data} fps, cost ${f.drawMs.toFixed(1)} ms/frame`,
    `Longest gap ${f.gapMs} ms, gaps > 50 ms: ${f.janks}`,
  ]
  if (f.timer > 0) lines.push(`Backup timer: ${f.timer} frames (the browser paused the animation)`)
  if (f.pacer) {
    const p = f.pacer
    lines.push(`Frame buffer: target ${p.target}, queued ${p.depth}, jitter ${p.jitterMs.toFixed(0)} ms, every ${p.intervalMs.toFixed(0)} ms, underruns ${p.underruns}`)
  }
  lines.push(f.focused ? 'Window focused' : 'Window in the background')
  return lines.join('\n')
}

/** Label of a panadapter averaging time constant. */
export function avgLabel(ms: number): string {
  return ms <= 0 ? 'off' : ms >= 1000 ? `${ms / 1000} s` : `${ms} ms`
}

const SELECT = 'rounded bg-slate-800 px-1 py-0.5 text-xs text-slate-200'

export default function PanafallToolbar({
  fps,
  onZoom,
  onSetZoom,
  onZoomReset,
}: {
  fps: PanafallFps
  onZoom: (f: number) => void
  onSetZoom?: (z: number) => void
  onZoomReset: () => void
}) {
  const d = useDisplay()
  const zoom = useRadio((s) => s.server?.spectrum?.zoom ?? 1)
  const fullSpanHz = useRadio((s) => s.server?.full_span_hz || 192000 * 0.92)
  const ctun = useRadio((s) => s.ctun)
  const [editingKhz, setEditingKhz] = useState(false)
  const [draftKhz, setDraftKhz] = useState('')

  const curKhz = spanKhzForZoom(fullSpanHz, zoom)
  const khzPresets = spanKhzPresets(fullSpanHz)
  const minKhz = Math.round((fullSpanHz / MAX_ZOOM / 1000) * 10) / 10
  const maxKhz = Math.round((fullSpanHz / 1000) * 10) / 10

  const applyZoom = (z: number) => {
    if (z <= 1.001) onZoomReset()
    else if (onSetZoom) onSetZoom(z)
    else onZoom(z / zoom)
  }

  const commitCustomKhz = () => {
    const val = Number(draftKhz.replace(',', '.'))
    setEditingKhz(false)
    if (Number.isFinite(val) && val > 0) {
      applyZoom(zoomForSpanKhz(fullSpanHz, val))
    }
  }

  const nearestZoomVal = ZOOM_PRESETS.find((p) => Math.abs(p - zoom) < 0.05)
  const nearestKhzVal = khzPresets.find((k) => Math.abs(k - curKhz) < Math.max(0.15, curKhz * 0.015))
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-slate-800 bg-slate-900/80 px-2 py-1">
      <select
        value={d.palette}
        onChange={(e) => d.set({ palette: e.target.value as PaletteName })}
        className="rounded bg-slate-800 px-1 py-0.5 text-xs text-slate-200"
        title="waterfall palette"
      >
        {PALETTES.map((p) => (
          <option key={p}>{p}</option>
        ))}
      </select>
      <Toggle on={d.wfAuto} onClick={() => d.set({ wfAuto: !d.wfAuto })} title="waterfall Auto-AGC (follows the noise floor)">
        WF Auto
      </Toggle>
      {d.wfAuto ? (
        <>
          <Slider label="offset" value={d.wfOffsetDb} min={0} max={20} unit=" dB" onChange={(v) => d.set({ wfOffsetDb: v })} />
          <Slider label="range" value={d.wfRangeDb} min={30} max={100} unit=" dB" onChange={(v) => d.set({ wfRangeDb: v })} />
        </>
      ) : (
        <>
          <Slider label="low" value={d.wfLowDb} min={-160} max={-20} onChange={(v) => d.set({ wfLowDb: Math.min(v, d.wfHighDb - 10) })} />
          <Slider label="high" value={d.wfHighDb} min={-140} max={0} onChange={(v) => d.set({ wfHighDb: Math.max(v, d.wfLowDb + 10) })} />
        </>
      )}
      <Toggle on={d.peakHold} onClick={() => d.set({ peakHold: !d.peakHold })} title="peak hold">
        Peak
      </Toggle>
      <Toggle on={d.showNoiseFloor} onClick={() => d.set({ showNoiseFloor: !d.showNoiseFloor })} title="noise floor line">
        NF
      </Toggle>
      <label className="flex items-center gap-1 text-xs text-slate-400" title="Waterfall speed: one row from N spectrum frames (1/1 = every frame). Slower = longer history on screen.">
        speed
        <select value={d.wfSpeed} onChange={(e) => d.set({ wfSpeed: Number(e.target.value) })} className={SELECT} data-testid="wf-speed">
          {WF_SPEEDS.map((n) => (
            <option key={n} value={n}>
              1/{n}
            </option>
          ))}
        </select>
      </label>
      {d.wfSpeed > 1 && (
        <Toggle
          on={d.wfAvg === 'mean'}
          onClick={() => d.set({ wfAvg: d.wfAvg === 'mean' ? 'peak' : 'mean' })}
          title={`Waterfall row from ${d.wfSpeed} frames: ${d.wfAvg === 'mean' ? 'mean (smoother noise, weak signals stand out)' : 'maximum (short signals are not lost)'}. Click to switch.`}
        >
          {d.wfAvg === 'mean' ? 'WF avg' : 'WF max'}
        </Toggle>
      )}
      <label className="flex items-center gap-1 text-xs text-slate-400" title="Spectrum averaging (time constant). The noise gets calmer, signals react more slowly. The noise line and Peak use the raw data.">
        avg
        <select value={d.panAvgMs} onChange={(e) => d.set({ panAvgMs: Number(e.target.value) })} className={SELECT} data-testid="pan-avg">
          {PAN_AVG_MS.map((ms) => (
            <option key={ms} value={ms}>
              {avgLabel(ms)}
            </option>
          ))}
        </select>
      </label>
      <label className="flex items-center gap-1 text-xs text-slate-400">
        step
        <select value={d.stepHz} onChange={(e) => d.set({ stepHz: Number(e.target.value) })} className="rounded bg-slate-800 px-1 py-0.5 text-xs text-slate-200">
          {STEPS.map((s) => (
            <option key={s} value={s}>
              {s >= 1000 ? `${s / 1000} k` : s}
            </option>
          ))}
        </select>
      </label>
      <Toggle on={d.snap} onClick={() => d.set({ snap: !d.snap })} title="click-to-tune snaps to the step">
        Snap
      </Toggle>
      <div className="flex items-center gap-1" data-testid="wf-span-controls">
        <button type="button" onClick={() => onZoom(0.5)} className="rounded bg-slate-800 px-1.5 py-0.5 text-xs text-slate-200 hover:bg-slate-700" title="wider / zoom out (Shift+wheel)">
          −
        </button>
        {d.spanMode === 'x' ? (
          <select
            value={nearestZoomVal ?? 'custom'}
            onChange={(e) => {
              const v = Number(e.target.value)
              if (Number.isFinite(v)) applyZoom(v)
            }}
            className={`${SELECT} font-mono`}
            title={`Waterfall width: ${formatSpanKhz(curKhz)} (${zoom.toFixed(1)}×)`}
            data-testid="wf-span-select"
          >
            {nearestZoomVal === undefined && (
              <option value="custom">
                {zoom.toFixed(zoom < 10 ? 1 : 0)}× ({formatSpanKhz(curKhz)})
              </option>
            )}
            {ZOOM_PRESETS.map((z) => (
              <option key={z} value={z}>
                {z}× ({formatSpanKhz(spanKhzForZoom(fullSpanHz, z))})
              </option>
            ))}
          </select>
        ) : editingKhz ? (
          <input
            type="text"
            value={draftKhz}
            autoFocus
            placeholder={`${minKhz}..${maxKhz}`}
            onChange={(e) => setDraftKhz(e.target.value)}
            onBlur={commitCustomKhz}
            onKeyDown={(e) => {
              if (e.key === 'Enter') commitCustomKhz()
              if (e.key === 'Escape') setEditingKhz(false)
            }}
            className="w-20 rounded border border-sky-500 bg-slate-950 px-1.5 py-0.5 font-mono text-xs text-slate-100 outline-none"
            data-testid="wf-span-khz-input"
          />
        ) : (
          <select
            value={nearestKhzVal !== undefined ? String(nearestKhzVal) : 'current'}
            onChange={(e) => {
              if (e.target.value === 'edit') {
                setDraftKhz(curKhz.toFixed(curKhz < 20 ? 1 : 0))
                setEditingKhz(true)
                return
              }
              const v = Number(e.target.value)
              if (Number.isFinite(v) && v > 0) applyZoom(zoomForSpanKhz(fullSpanHz, v))
            }}
            className={`${SELECT} font-mono`}
            title={`Waterfall width: ${formatSpanKhz(curKhz)} (${zoom.toFixed(1)}×)`}
            data-testid="wf-span-select"
          >
            {nearestKhzVal === undefined && <option value="current">{formatSpanKhz(curKhz)}</option>}
            {khzPresets.map((k, idx) => (
              <option key={k} value={String(k)}>
                {idx === 0 ? `Full (${formatSpanKhz(k)})` : formatSpanKhz(k)}
              </option>
            ))}
            <option value="edit">Enter kHz…</option>
          </select>
        )}
        <button type="button" onClick={() => onZoom(2)} className="rounded bg-slate-800 px-1.5 py-0.5 text-xs text-slate-200 hover:bg-slate-700" title="narrower / zoom in (Shift+wheel)">
          +
        </button>
        <button
          type="button"
          onClick={() => d.set({ spanMode: d.spanMode === 'x' ? 'khz' : 'x' })}
          className="rounded border border-slate-700 bg-slate-800 px-1.5 py-0.5 font-mono text-[11px] text-sky-300 hover:bg-slate-700"
          title="Waterfall width as a zoom factor (×) or in kHz"
          data-testid="wf-span-unit"
        >
          {d.spanMode === 'x' ? '×' : 'kHz'}
        </button>
        {zoom > 1.01 && (
          <button type="button" onClick={onZoomReset} className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[11px] text-slate-400 hover:bg-slate-700 hover:text-slate-200" title="Back to the full span (1×)" data-testid="zoom">
            1×
          </button>
        )}
      </div>
      <Toggle on={ctun} onClick={() => sendCommand('set_ctun', { on: !ctun })} title="click-tune inside the span without moving the NCO">
        CTUN
      </Toggle>
      <span
        className={`ml-auto min-w-[116px] whitespace-nowrap text-right font-mono tabular-nums text-[11px] ${stuttered(fps) ? 'text-amber-400' : 'text-slate-500'}`}
        data-testid="panafall-fps"
        title={fpsDetails(fps)}
      >
        {fps.draw} fps · data {fps.data}
        {stuttered(fps) && ` · ${fps.janks}× ${fps.gapMs} ms${fps.timer ? ' T' : ''}`}
      </span>
    </div>
  )
}
