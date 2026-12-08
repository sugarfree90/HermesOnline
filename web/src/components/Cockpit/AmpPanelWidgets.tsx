// SPDX-License-Identifier: GPL-2.0-or-later
// Widget renderers for the editable Amplifier & ATU panel:
// - Big digital readout ("big")
// - Analog needle gauge ("gauge")
// - Mini sparkline chart + big value ("spark")
// - Multi-value table ("table")
// - Illuminated alarm annunciators ("alarms")
// - Embedded web page or cropped web page region ("web")
// - PA / ExtCAT / HL2 IO operational controls ("controls")

import { useEffect, useRef, useState } from 'react'
import type { AmpTelemetry, ExtCATState } from '../../api/types.ts'
import { sendCommand } from '../../net/session.ts'
import IOBoardSection from './IOBoardSection.tsx'
import { VALUE_PCT_MAX, VALUE_PCT_MIN, type PanelWidget, type ResolvedValue, type WebSliceConfig } from './ampPanelModel.ts'
import { LEVEL_TEXT, statusClass } from './logic.ts'
import { NumericInput, Pill } from './ui.tsx'

export const SOURCE_LABEL: Record<string, string> = { mqtt: 'MQTT', http_push: 'HTTP push', http_poll: 'HTTP poll' }
export const STATE_CLASS: Record<string, string> = {
  STANDBY: 'bg-slate-700 text-slate-100',
  OPERATE: 'bg-emerald-600 text-white',
  TX: 'bg-rose-600 text-white',
  FAULT: 'bg-rose-700 text-white animate-pulse',
  RX: 'bg-slate-700 text-slate-100',
  WARMUP: 'bg-amber-500 text-slate-950',
}

function clamp01(v: number): number {
  return Math.max(0, Math.min(1, v))
}

/** 1. Big Digital Readout ("big display") */
export function BigDisplayWidget({ widget, val }: { widget: PanelWidget; val: ResolvedValue }) {
  const min = widget.min ?? val.min
  const max = (widget.max ?? val.max) > min ? (widget.max ?? val.max) : min + 1
  const frac = val.numeric != null ? clamp01((val.numeric - min) / (max - min)) : 0
  const warnFrac = val.warn_above != null ? clamp01((val.warn_above - min) / (max - min)) : null
  const critFrac = val.crit_above != null ? clamp01((val.crit_above - min) / (max - min)) : null
  // the number fills the widget: as tall as the space allows, as wide as
  // its characters (monospace, ~0.62 em each; the unit at 0.4 em) fit
  const unitLen = val.unit.length
  const em = 0.62 * Math.max(1, val.text.length) + (unitLen ? 0.2 + 0.62 * 0.4 * unitLen : 0)
  const fontSize = `max(1.25rem, min(80cqh, ${(94 / em).toFixed(1)}cqw))`
  const barTone =
    val.status === 'crit' ? 'bg-rose-500' : val.status === 'warn' ? 'bg-amber-400' : 'bg-emerald-400'

  return (
    <div className="flex h-full flex-col justify-between p-2.5" data-testid={`widget-big-${widget.id}`}>
      <div className="flex items-center justify-between gap-1 text-[11px] text-slate-400">
        <span className="truncate font-semibold uppercase tracking-wider">{widget.title || val.label}</span>
        <span className={`h-2 w-2 shrink-0 rounded-full ${val.status === 'crit' ? 'bg-rose-500 animate-ping' : val.status === 'warn' ? 'bg-amber-400' : val.status === 'ok' ? 'bg-emerald-400' : 'bg-slate-600'}`} />
      </div>
      <div className="relative my-1 min-h-0 flex-1 [container-type:size]">
        <div className="absolute inset-0 flex items-center justify-end overflow-hidden whitespace-nowrap" style={{ fontSize }} data-testid="big-value">
          <span className="flex items-baseline gap-[0.15em]">
            <span className={`font-mono font-black tabular-nums leading-none ${val.numeric == null && val.text === '—' ? LEVEL_TEXT.missing : statusClass(val.status)}`}>
              {val.text}
            </span>
            {val.unit && <span className="font-mono text-[0.4em] font-semibold leading-none text-slate-400">{val.unit}</span>}
          </span>
        </div>
      </div>
      {val.numeric != null && (
        <div className="relative h-2 w-full overflow-hidden rounded-full bg-slate-800/90">
          <div className={`h-full transition-all duration-150 ${barTone}`} style={{ width: `${frac * 100}%` }} />
          {warnFrac != null && <div className="absolute inset-y-0 w-0.5 bg-amber-300/70" style={{ left: `${warnFrac * 100}%` }} />}
          {critFrac != null && <div className="absolute inset-y-0 w-0.5 bg-rose-400/80" style={{ left: `${critFrac * 100}%` }} />}
        </div>
      )}
    </div>
  )
}

/** Polar-to-Cartesian SVG arc helper (0 deg = straight up). */
function polar(cx: number, cy: number, r: number, degFromTop: number): { x: number; y: number } {
  const rad = ((degFromTop - 90) * Math.PI) / 180
  return { x: cx + r * Math.cos(rad), y: cy + r * Math.sin(rad) }
}

function arcPath(cx: number, cy: number, r: number, startDeg: number, endDeg: number): string {
  if (endDeg - startDeg <= 0.2) return ''
  const s = polar(cx, cy, r, startDeg)
  const e = polar(cx, cy, r, endDeg)
  const large = endDeg - startDeg > 180 ? 1 : 0
  return `M ${s.x.toFixed(2)} ${s.y.toFixed(2)} A ${r} ${r} 0 ${large} 1 ${e.x.toFixed(2)} ${e.y.toFixed(2)}`
}

/** 2. Analog Needle Gauge ("needle") */
export function AnalogGaugeWidget({ widget, val }: { widget: PanelWidget; val: ResolvedValue }) {
  const min = widget.min ?? val.min
  const max = (widget.max ?? val.max) > min ? (widget.max ?? val.max) : min + 1
  const span = max - min
  const frac = val.numeric != null ? clamp01((val.numeric - min) / span) : 0
  const START = -110
  const END = 110
  const TOTAL = END - START
  const angle = START + frac * TOTAL

  const warnDeg = val.warn_above != null ? START + clamp01((val.warn_above - min) / span) * TOTAL : END
  const critDeg = val.crit_above != null ? START + clamp01((val.crit_above - min) / span) * TOTAL : END
  const okEnd = Math.min(warnDeg, critDeg, END)
  const warnEnd = Math.min(Math.max(okEnd, critDeg), END)

  const cx = 100
  const cy = 92
  const r = 68

  return (
    <div className="flex h-full flex-col justify-between p-2" data-testid={`widget-gauge-${widget.id}`}>
      <div className="flex items-center justify-between text-[11px] text-slate-400">
        <span className="truncate font-semibold uppercase tracking-wider">{widget.title || val.label}</span>
        <span className={`font-mono text-xs font-bold ${statusClass(val.status)}`}>
          {val.text}
          {val.unit ? ` ${val.unit}` : ''}
        </span>
      </div>
      <svg viewBox="0 0 200 112" className="mx-auto min-h-0 w-full flex-1 select-none">
        {/* Background track */}
        <path d={arcPath(cx, cy, r, START, END)} fill="none" stroke="#1e293b" strokeWidth="10" strokeLinecap="round" />
        {/* Colored zones */}
        {okEnd > START && <path d={arcPath(cx, cy, r, START, okEnd)} fill="none" stroke="#10b981" strokeWidth="8" opacity="0.75" />}
        {warnEnd > okEnd && <path d={arcPath(cx, cy, r, okEnd, warnEnd)} fill="none" stroke="#f59e0b" strokeWidth="8" opacity="0.85" />}
        {END > warnEnd && <path d={arcPath(cx, cy, r, warnEnd, END)} fill="none" stroke="#f43f5e" strokeWidth="8" opacity="0.9" />}

        {/* Ticks */}
        {Array.from({ length: 11 }, (_, i) => {
          const f = i / 10
          const deg = START + f * TOTAL
          const p1 = polar(cx, cy, r - 7, deg)
          const p2 = polar(cx, cy, r + (i % 5 === 0 ? 7 : 3), deg)
          return (
            <line
              key={i}
              x1={p1.x}
              y1={p1.y}
              x2={p2.x}
              y2={p2.y}
              stroke={i % 5 === 0 ? '#94a3b8' : '#475569'}
              strokeWidth={i % 5 === 0 ? 1.8 : 1}
            />
          )
        })}

        {/* Scale numbers */}
        <text x="24" y="106" fill="#64748b" fontSize="10" fontFamily="monospace" textAnchor="start">
          {Number.isInteger(min) ? min : min.toFixed(1)}
        </text>
        <text x="100" y="14" fill="#64748b" fontSize="10" fontFamily="monospace" textAnchor="middle">
          {((min + max) / 2).toFixed(span <= 5 ? 1 : 0)}
        </text>
        <text x="176" y="106" fill="#64748b" fontSize="10" fontFamily="monospace" textAnchor="end">
          {Number.isInteger(max) ? max : max.toFixed(1)}
        </text>

        {/* Needle pointer */}
        <g transform={`rotate(${angle.toFixed(1)} ${cx} ${cy})`} style={{ transition: 'transform 110ms ease-out' }}>
          <line x1={cx} y1={cy + 8} x2={cx} y2={cy - r + 4} stroke={val.status === 'crit' ? '#fb7185' : '#f8fafc'} strokeWidth="2.6" strokeLinecap="round" />
          <circle cx={cx} cy={cy - r + 8} r="2.2" fill={val.status === 'crit' ? '#f43f5e' : '#38bdf8'} />
        </g>
        <circle cx={cx} cy={cy} r="6.5" fill="#0f172a" stroke="#94a3b8" strokeWidth="2" />
      </svg>
    </div>
  )
}

/** 3. Mini Sparkline Chart + Big Value ("small chart with a big value") */
/** The chart + value widget's value size: automatic (fits the widget), times value_pct. */
export function sparkValueSize(pct: number | undefined): string {
  const auto = 'clamp(1.5rem, min(26cqh, 13cqw), 4.5rem)'
  const k = pct == null ? 1 : Math.max(VALUE_PCT_MIN, Math.min(VALUE_PCT_MAX, pct)) / 100
  return k === 1 ? auto : `calc(${auto} * ${k})`
}

export function SparklineWidget({ widget, val }: { widget: PanelWidget; val: ResolvedValue }) {
  const [hist, setHist] = useState<number[]>([])
  const latestRef = useRef<number | null>(val.numeric)
  latestRef.current = val.numeric

  useEffect(() => {
    const push = () => {
      const v = latestRef.current
      if (v == null || !Number.isFinite(v)) return
      setHist((prev) => {
        const next = prev.length >= 60 ? [...prev.slice(prev.length - 59), v] : [...prev, v]
        return next
      })
    }
    push()
    const id = setInterval(push, 450)
    return () => clearInterval(id)
  }, [widget.source_id])

  const samples = hist.length > 0 ? hist : val.numeric != null ? [val.numeric] : []
  const lo = widget.min ?? Math.min(val.min, ...(samples.length ? samples : [0]))
  const hiRaw = widget.max ?? Math.max(val.max, ...(samples.length ? samples : [1]))
  const hi = hiRaw > lo ? hiRaw : lo + 1
  const peak = samples.length ? Math.max(...samples) : null

  const W = 220
  const H = 64
  const pts = samples.map((v, i) => {
    const x = samples.length <= 1 ? W : (i / (samples.length - 1)) * W
    const y = H - clamp01((v - lo) / (hi - lo)) * (H - 6) - 3
    return `${x.toFixed(1)},${y.toFixed(1)}`
  })
  const lineStr = pts.length === 1 ? `0,${pts[0].split(',')[1]} ${W},${pts[0].split(',')[1]}` : pts.join(' ')
  const areaStr = pts.length > 0 ? `0,${H} ${lineStr} ${W},${H}` : ''
  const stroke = val.status === 'crit' ? '#f43f5e' : val.status === 'warn' ? '#fbbf24' : '#38bdf8'

  return (
    <div className="flex h-full flex-col justify-between p-2.5 [container-type:size]" data-testid={`widget-spark-${widget.id}`}>
      <div className="flex items-start justify-between gap-2">
        <div>
          <div className="truncate text-[11px] font-semibold uppercase tracking-wider text-slate-400">{widget.title || val.label}</div>
          {peak != null && (
            <div className="font-mono text-[10px] text-slate-500">
              pk {peak.toFixed(Math.abs(peak) < 10 ? 2 : 0)}
              {val.unit ? ` ${val.unit}` : ''}
            </div>
          )}
        </div>
        <div className="flex items-baseline gap-[0.15em]" style={{ fontSize: sparkValueSize(widget.value_pct) }} data-testid="spark-value">
          <span className={`font-mono font-black tabular-nums leading-none ${statusClass(val.status)}`}>{val.text}</span>
          {val.unit && <span className="font-mono text-[0.4em] font-semibold leading-none text-slate-400">{val.unit}</span>}
        </div>
      </div>
      <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" className="mt-1.5 h-12 w-full flex-1 overflow-visible rounded bg-slate-950/70">
        {areaStr && <polygon points={areaStr} fill={stroke} opacity="0.16" />}
        {lineStr && <polyline points={lineStr} fill="none" stroke={stroke} strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" />}
      </svg>
    </div>
  )
}

/** 4. Multi-Value Table ("value table") */
export function ValueTableWidget({ widget, rows }: { widget: PanelWidget; rows: ResolvedValue[] }) {
  return (
    <div className="flex h-full flex-col p-2" data-testid={`widget-table-${widget.id}`}>
      <div className="mb-1 truncate text-[11px] font-semibold uppercase tracking-wider text-slate-400">{widget.title || 'Values'}</div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <table className="w-full text-xs">
          <tbody className="divide-y divide-slate-800/70">
            {rows.map((r) => (
              <tr key={r.id} className="hover:bg-slate-900/50">
                <td className="py-1 pr-2 text-slate-400 truncate max-w-[130px]">{r.label}</td>
                <td className={`py-1 text-right font-mono font-semibold tabular-nums ${r.text === '—' ? LEVEL_TEXT.missing : statusClass(r.status)}`}>
                  {r.text}
                  {r.unit ? <span className="ml-0.5 text-[10px] text-slate-500">{r.unit}</span> : null}
                </td>
              </tr>
            ))}
            {rows.length === 0 && (
              <tr>
                <td className="py-2 text-slate-500">Choose the data sources in ⚙</td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </div>
  )
}

/** 5. Illuminated Alarm Annunciators ("lit alarms") */
export function AlarmsWidget({ widget, items }: { widget: PanelWidget; items: ResolvedValue[] }) {
  // one row high: compact lamps (the label only, the value in the tooltip), no title
  const compact = widget.row_span <= 1
  return (
    <div className={`flex h-full flex-col justify-center ${compact ? 'p-1.5' : 'p-2'}`} data-testid={`widget-alarms-${widget.id}`}>
      {widget.title && !compact && <div className="mb-1 truncate text-[10px] font-semibold uppercase tracking-wider text-slate-500">{widget.title}</div>}
      <div className={`grid flex-1 grid-cols-[repeat(auto-fill,minmax(5.5rem,1fr))] ${compact ? 'gap-1' : 'gap-1.5'}`}>
        {items.map((it) => {
          const active = it.alarmActive
          const lampCls = !active
            ? 'border-slate-800 bg-slate-950/80 text-slate-500'
            : it.status === 'crit'
              ? 'border-rose-400 bg-rose-600 text-white shadow-[0_0_16px_rgba(244,63,94,0.65)] animate-pulse'
              : it.status === 'warn'
                ? 'border-amber-300 bg-amber-500 text-slate-950 shadow-[0_0_14px_rgba(245,158,11,0.5)]'
                : 'border-emerald-400 bg-emerald-600 text-white shadow-[0_0_12px_rgba(16,185,129,0.45)]'
          return (
            <div
              key={it.id}
              data-testid={`alarm-lamp-${it.id}`}
              data-active={active ? 'true' : 'false'}
              title={`${it.label}: ${it.text}${it.unit ? ` ${it.unit}` : ''}`}
              className={`flex flex-col items-center justify-center rounded-lg border px-1.5 ${compact ? 'py-0.5' : 'py-1'} text-center transition-all ${lampCls}`}
            >
              <span className="w-full truncate text-[10px] font-extrabold uppercase tracking-wider">{it.label}</span>
              {!compact && (
                <span className="w-full truncate font-mono text-[10px] opacity-90">
                  {it.text}
                  {it.unit ? ` ${it.unit}` : ''}
                </span>
              )}
            </div>
          )
        })}
      </div>
    </div>
  )
}

/** 6. Web Page or Cropped Web Slice ("web page or a cropped part of it") */
export function WebSliceView({
  slice,
  editing,
  onChange,
  testId = 'web-slice-view',
}: {
  slice: WebSliceConfig
  editing: boolean
  onChange: (next: WebSliceConfig) => void
  testId?: string
}) {
  const dragRef = useRef<{ startX: number; startY: number; ox: number; oy: number } | null>(null)
  const isHttpsPage = typeof window !== 'undefined' && window.location.protocol === 'https:'
  const isHttpTarget = slice.url.trim().toLowerCase().startsWith('http://')
  const mixedBlocked = isHttpsPage && isHttpTarget

  return (
    <div className="flex h-full min-h-[140px] flex-col overflow-hidden" data-testid={testId}>
      {editing && (
        <div className="space-y-1.5 border-b border-slate-800 bg-slate-900/95 p-2 text-xs">
          <div className="flex flex-wrap items-center gap-1.5">
            <input
              type="url"
              value={slice.url}
              onChange={(e) => onChange({ ...slice, url: e.target.value })}
              placeholder="https://amplifier-or-atu.local/status"
              className="min-w-[180px] flex-1 rounded border border-slate-700 bg-slate-950 px-2 py-1 font-mono text-xs text-slate-100 outline-none focus:border-sky-500"
              data-testid="web-slice-url"
            />
            <Pill on={slice.crop} tone="sky" onClick={() => onChange({ ...slice, crop: !slice.crop })} testId="web-slice-crop-toggle">
              {slice.crop ? 'Cropped' : 'Whole page'}
            </Pill>
            {slice.url && (
              <a href={slice.url} target="_blank" rel="noreferrer" className="rounded bg-slate-800 px-2 py-1 text-slate-200 hover:bg-slate-700" title="Open in a new tab">
                ↗
              </a>
            )}
          </div>
          {slice.crop && (
            <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-slate-400">
              <label className="flex items-center gap-1">
                X
                <NumericInput className="w-14 rounded border border-slate-700 bg-slate-950 px-1 py-0.5 text-slate-100" step={10} value={slice.offset_x} onCommit={(v) => onChange({ ...slice, offset_x: Math.round(v ?? 0) })} />
              </label>
              <label className="flex items-center gap-1">
                Y
                <NumericInput className="w-14 rounded border border-slate-700 bg-slate-950 px-1 py-0.5 text-slate-100" step={10} value={slice.offset_y} onCommit={(v) => onChange({ ...slice, offset_y: Math.round(v ?? 0) })} />
              </label>
              <label className="flex items-center gap-1">
                Zoom %
                <NumericInput className="w-14 rounded border border-slate-700 bg-slate-950 px-1 py-0.5 text-slate-100" min={20} max={400} step={5} value={Math.round(slice.scale * 100)} onCommit={(v) => onChange({ ...slice, scale: Math.max(0.2, Math.min(4, (v ?? 100) / 100)) })} />
              </label>
              <label className="flex items-center gap-1">
                Page W×H
                <NumericInput className="w-16 rounded border border-slate-700 bg-slate-950 px-1 py-0.5 text-slate-100" min={200} max={3840} step={50} value={slice.page_w} onCommit={(v) => onChange({ ...slice, page_w: Math.round(v ?? 1024) })} />
                ×
                <NumericInput className="w-16 rounded border border-slate-700 bg-slate-950 px-1 py-0.5 text-slate-100" min={150} max={2400} step={50} value={slice.page_h} onCommit={(v) => onChange({ ...slice, page_h: Math.round(v ?? 768) })} />
              </label>
              <span className="text-[10px] text-sky-300">Drag the preview = crop · wheel = zoom</span>
            </div>
          )}
        </div>
      )}

      {mixedBlocked && (
        <div className="flex items-center justify-between gap-2 bg-amber-950/80 px-2 py-1 text-[11px] text-amber-200">
          <span>The browser may block an <code>http://</code> address inside a secure <code>https://</code> page (mixed content).</span>
          <a href={slice.url} target="_blank" rel="noreferrer" className="shrink-0 underline font-semibold">
            Open ↗
          </a>
        </div>
      )}

      {!slice.url.trim() ? (
        <div className="flex flex-1 flex-col items-center justify-center gap-2 p-4 text-center text-xs text-slate-500">
          <span>No URL for the amplifier / ATU page.</span>
          {!editing && <span className="text-[11px] text-slate-400">Click <b>✎ Edit</b> to enter the page address and crop a part of it.</span>}
        </div>
      ) : (
        <div className="relative min-h-0 flex-1 overflow-hidden bg-slate-950">
          {slice.crop ? (
            <iframe
              src={slice.url}
              title={slice.title || 'Web slice'}
              style={{
                width: `${slice.page_w}px`,
                height: `${slice.page_h}px`,
                transform: `scale(${slice.scale}) translate(${-slice.offset_x}px, ${-slice.offset_y}px)`,
                transformOrigin: '0 0',
                border: '0',
              }}
              className="pointer-events-auto"
            />
          ) : (
            <iframe src={slice.url} title={slice.title || 'Web panel'} className="h-full w-full border-0" />
          )}

          {editing && slice.crop && (
            <div
              className="absolute inset-0 cursor-move bg-sky-500/5 ring-1 ring-inset ring-sky-400/40"
              title="Drag to crop the part of the page · the mouse wheel zooms"
              onPointerDown={(e) => {
                e.currentTarget.setPointerCapture(e.pointerId)
                dragRef.current = { startX: e.clientX, startY: e.clientY, ox: slice.offset_x, oy: slice.offset_y }
              }}
              onPointerMove={(e) => {
                if (!dragRef.current) return
                const dx = (e.clientX - dragRef.current.startX) / slice.scale
                const dy = (e.clientY - dragRef.current.startY) / slice.scale
                onChange({
                  ...slice,
                  offset_x: Math.round(dragRef.current.ox - dx),
                  offset_y: Math.round(dragRef.current.oy - dy),
                })
              }}
              onPointerUp={() => (dragRef.current = null)}
              onPointerCancel={() => (dragRef.current = null)}
              onWheel={(e) => {
                e.preventDefault()
                const factor = e.deltaY < 0 ? 1.08 : 1 / 1.08
                const nextScale = Math.round(Math.max(0.2, Math.min(4, slice.scale * factor)) * 100) / 100
                onChange({ ...slice, scale: nextScale })
              }}
            />
          )}
        </div>
      )}
    </div>
  )
}

function hasAmpCmd(amp: AmpTelemetry, name: string): boolean {
  return !amp.commands || amp.commands.includes(name)
}

/** 7. Operational Controls ("PA · ATU · HL2 IO controls") */
export function ControlsWidget({
  amp,
  extCat,
  onOpenAntennas,
}: {
  amp: AmpTelemetry | null
  extCat?: ExtCATState
  onOpenAntennas?: () => void
}) {
  const online = !!amp?.enabled && amp.connected && !amp.stale
  const state = amp?.state ?? null

  return (
    <div className="flex h-full flex-col justify-between p-2 text-xs" data-testid="widget-controls">
      {amp?.enabled && (
        <div className="mb-1.5 flex flex-wrap items-center gap-1.5">
          <span className={`flex items-center gap-1 rounded px-1.5 py-0.5 ${online ? 'bg-emerald-900/60 text-emerald-200' : 'bg-slate-800 text-slate-400'}`} data-testid="amp-source">
            <span className={`h-2 w-2 rounded-full ${online ? 'bg-emerald-400' : 'bg-rose-500'}`} />
            {amp.connected ? (SOURCE_LABEL[amp.source] ?? amp.source) : 'Offline'}
          </span>
          {amp.stale && <span className="rounded bg-amber-500 px-1.5 py-0.5 font-bold text-slate-950" data-testid="amp-stale">STALE</span>}
          {state && <span className={`rounded px-1.5 py-0.5 font-bold ${STATE_CLASS[state] ?? 'bg-slate-700 text-slate-100'}`} data-testid="amp-state">{state}</span>}
          <span className="ml-auto flex flex-wrap gap-1">
            {hasAmpCmd(amp, 'operate') && <Pill on={state === 'OPERATE' || state === 'TX'} tone="emerald" onClick={() => sendCommand('amp_cmd', { cmd: 'operate' })} testId="amp-operate">OPERATE</Pill>}
            {hasAmpCmd(amp, 'standby') && <Pill on={state === 'STANDBY'} onClick={() => sendCommand('amp_cmd', { cmd: 'standby' })} testId="amp-standby">STANDBY</Pill>}
            {hasAmpCmd(amp, 'reset_fault') && <Pill tone="rose" onClick={() => sendCommand('amp_cmd', { cmd: 'reset_fault' })} testId="amp-reset">RESET</Pill>}
          </span>
        </div>
      )}

      {extCat?.enabled && (
        <div className="mb-1.5 rounded border border-slate-800 px-2 py-1" data-testid="extcat-panel">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-semibold text-slate-300">Ext CAT</span>
            <span className={`rounded px-1.5 py-0.5 text-[10px] font-semibold ${extCat.connected ? 'bg-emerald-900/70 text-emerald-200' : 'bg-slate-800 text-slate-400'}`}>
              {extCat.connected ? `${(extCat.transport ?? 'tcp').toUpperCase()} Online` : 'Offline'}
            </span>
            {extCat.trip_mask ? <span className="rounded bg-rose-900/80 px-1.5 py-0.5 font-mono text-[10px] text-rose-200">TRIP 0x{extCat.trip_mask.toString(16)}</span> : null}
            <Pill on={!!extCat.tuning} tone="amber" onClick={() => sendCommand('ext_cat_cmd', { action: 'tune', on: !extCat.tuning })} testId="extcat-tune" className="ml-auto">
              ATU {extCat.tuning ? 'Tuning' : 'Tune'}
            </Pill>
            <Pill tone="rose" onClick={() => sendCommand('ext_cat_cmd', { action: 'reset_trip' })} testId="extcat-reset">
              Reset
            </Pill>
          </div>
        </div>
      )}

      <IOBoardSection onOpenAntennas={onOpenAntennas} />
    </div>
  )
}
