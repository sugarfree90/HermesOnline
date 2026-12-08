// SPDX-License-Identifier: GPL-2.0-or-later
// Card C: the editable Amplifier & ATU panel (widgets on a 12-column grid, or
// a web page / a cropped part of it).
// Preserves AmpTelemetryView & formatCustom exports for standalone tests.
import { useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react'
import { createPortal } from 'react-dom'
import type { AmpCustomField, AmpTelemetry } from '../../api/types.ts'
import { sendCommand } from '../../net/session.ts'
import { usePanelConfig } from '../../store/panelConfigStore.ts'
import { useRadio } from '../../store/radioStore.ts'
import {
  AlarmsWidget,
  AnalogGaugeWidget,
  BigDisplayWidget,
  ControlsWidget,
  SOURCE_LABEL,
  STATE_CLASS,
  SparklineWidget,
  ValueTableWidget,
  WebSliceView,
} from './AmpPanelWidgets.tsx'
import {
  DEFAULT_WEB_SLICE,
  PANEL_COLS,
  effectiveSources,
  normalizeWebSlice,
  resolveDataSource,
  bottomRow,
  layoutWidgets,
  MAX_ROWS,
  VALUE_PCT_MAX,
  VALUE_PCT_MIN,
  MIN_COLS,
  spanLabel,
  type PanelDataSource,
  type PanelWidget,
  type PanelWidgetType,
  type ResolvedValue,
} from './ampPanelModel.ts'
import { LEVEL_TEXT, statusClass, swrLevel } from './logic.ts'
import { Card, NumericInput, Pill } from './ui.tsx'

/** Formats a custom field value with its precision and unit. */
export function formatCustom(f: AmpCustomField): string {
  if (f.value != null && Number.isFinite(f.value)) return `${f.value.toFixed(f.precision ?? 0)}${f.unit ? ` ${f.unit}` : ''}`
  if (f.text != null) return f.text
  return '—'
}

function Tile({ label, value, unit, digits = 1, status, testId }: { label: string; value: number | null; unit: string; digits?: number; status?: string; testId?: string }) {
  return (
    <div className="rounded-lg border border-slate-800 bg-slate-950/60 px-2 py-1.5" data-testid={testId} data-status={status ?? 'ok'}>
      <div className="text-[10px] uppercase tracking-wider text-slate-500">{label}</div>
      <div className={`font-mono text-lg leading-tight ${value == null ? LEVEL_TEXT.missing : statusClass(status)}`}>
        {value == null ? '—' : value.toFixed(digits)}
        <span className="ml-0.5 text-xs text-slate-500">{unit}</span>
      </div>
    </div>
  )
}

export interface AmpViewProps {
  amp: AmpTelemetry | null
  interlock: string
  lastAlert?: string
  onCommand?: (cmd: string) => void
  onClearInterlock?: () => void
}

function has(amp: AmpTelemetry, name: string): boolean {
  return !amp.commands || amp.commands.includes(name)
}

/** Legacy / standalone presentational view (kept for unit tests). */
export function AmpTelemetryView({ amp, interlock, lastAlert, onCommand, onClearInterlock }: AmpViewProps) {
  const fs = amp?.field_status ?? {}
  const online = !!amp?.enabled && amp.connected && !amp.stale
  const state = amp?.state ?? null
  return (
    <div data-testid="amp-panel">
      {interlock && (
        <div className="mb-2 flex items-center justify-between gap-2 rounded-lg border border-rose-700 bg-rose-950/70 px-2 py-1.5 text-sm text-rose-100" role="alert" data-testid="interlock-banner">
          <span>
            <b>TX INTERLOCK</b> · {interlock}
          </span>
          {onClearInterlock && (
            <button type="button" onClick={onClearInterlock} className="rounded border border-rose-500 px-2 py-0.5 text-xs hover:bg-rose-800">
              Clear
            </button>
          )}
        </div>
      )}
      {!interlock && lastAlert && <div className="mb-2 rounded bg-amber-950/60 px-2 py-1 text-xs text-amber-200">Last TX drop: {lastAlert}</div>}

      {!amp?.enabled ? (
        <p className="text-sm text-slate-500" data-testid="amp-disabled">
          Amplifier integration is off. Configure it in Settings → AMP/ATU data.
        </p>
      ) : (
        <>
          <div className="mb-2 flex flex-wrap items-center gap-2 text-xs">
            <span className={`flex items-center gap-1 rounded px-1.5 py-0.5 ${online ? 'bg-emerald-900/60 text-emerald-200' : 'bg-slate-800 text-slate-400'}`} data-testid="amp-source">
              <span className={`h-2 w-2 rounded-full ${online ? 'bg-emerald-400' : 'bg-rose-500'}`} />
              {amp.connected ? (SOURCE_LABEL[amp.source] ?? amp.source) : 'Offline'}
            </span>
            {amp.stale && <span className="rounded bg-amber-500 px-1.5 py-0.5 font-bold text-slate-950" data-testid="amp-stale">STALE</span>}
            {state && <span className={`rounded px-1.5 py-0.5 font-bold ${STATE_CLASS[state] ?? 'bg-slate-700 text-slate-100'}`} data-testid="amp-state">{state}</span>}
            {amp.band && <span className="rounded bg-slate-800 px-1.5 py-0.5 text-slate-300">{amp.band}</span>}
            {amp.last_updated_unix_ms > 0 && <span className="ml-auto text-slate-500">{new Date(amp.last_updated_unix_ms).toLocaleTimeString()}</span>}
          </div>
          {amp.fault_reason && <div className="mb-2 rounded bg-rose-950/70 px-2 py-1 text-xs text-rose-200">Fault: {amp.fault_reason}</div>}
          {amp.error && <div className="mb-2 text-xs text-amber-300">{amp.error}</div>}
          <div className="mb-2 grid grid-cols-3 gap-1.5">
            <Tile label="FWD" value={amp.fwd_w} unit="W" digits={0} status={fs.fwd_w} testId="amp-fwd" />
            <Tile label="REV" value={amp.ref_w} unit="W" digits={1} status={fs.ref_w} testId="amp-ref" />
            <Tile label="SWR" value={amp.swr} unit="" digits={2} status={fs.swr ?? (amp.swr != null ? swrLevel(amp.swr) : undefined)} testId="amp-swr" />
            <Tile label="Temp" value={amp.temp_c} unit="°C" digits={0} status={fs.temp_c} testId="amp-temp" />
            {(amp.voltage_v != null || amp.current_a != null || fs.voltage_v || fs.current_a) && (
              <>
                <Tile label="Volt" value={amp.voltage_v} unit="V" digits={1} status={fs.voltage_v} testId="amp-volt" />
                <Tile label="Current" value={amp.current_a} unit="A" digits={1} status={fs.current_a} testId="amp-current" />
              </>
            )}
          </div>
          {amp.custom_fields && amp.custom_fields.length > 0 && (
            <div className="mb-2 grid grid-cols-2 gap-1.5" data-testid="amp-custom">
              {amp.custom_fields.map((f) => (
                <div key={f.key} className="flex items-center justify-between rounded border border-slate-800 bg-slate-950/40 px-2 py-1" data-testid={`custom-${f.key}`} data-status={f.status}>
                  <span className="truncate text-xs text-slate-400">{f.label || f.key}</span>
                  <span className={`font-mono text-sm ${statusClass(f.status)}`}>{formatCustom(f)}</span>
                </div>
              ))}
            </div>
          )}
          {onCommand && (!amp.commands || amp.commands.length > 0) && (
            <div className="flex flex-wrap gap-1">
              {has(amp, 'operate') && <Pill on={state === 'OPERATE' || state === 'TX'} tone="emerald" onClick={() => onCommand('operate')} testId="amp-operate">OPERATE</Pill>}
              {has(amp, 'standby') && <Pill on={state === 'STANDBY'} onClick={() => onCommand('standby')} testId="amp-standby">STANDBY</Pill>}
              {has(amp, 'reset_fault') && <Pill tone="rose" onClick={() => onCommand('reset_fault')} testId="amp-reset">RESET FAULT</Pill>}
            </div>
          )}
        </>
      )}
    </div>
  )
}

const WIDGET_PALETTE: { type: PanelWidgetType; label: string; col: number; row: number }[] = [
  { type: 'big', label: '+ Big display', col: 4, row: 2 },
  { type: 'gauge', label: '+ Needle', col: 4, row: 2 },
  { type: 'spark', label: '+ Chart + value', col: 4, row: 2 },
  { type: 'table', label: '+ Table', col: 6, row: 2 },
  { type: 'alarms', label: '+ Alarms', col: 12, row: 1 },
  { type: 'web', label: '+ Web page / crop', col: 12, row: 3 },
  { type: 'controls', label: '+ Controls', col: 12, row: 2 },
]

/** Grid row height and gap (px): a widget of n rows is n·66 + (n−1)·6 px tall. */
const ROW_PX = 66
const GAP_PX = 6

/** A widget being moved (by its title bar) or resized (by its corner), like a window. */
type WidgetDrag = {
  id: string
  kind: 'move' | 'resize'
  startX: number
  startY: number
  x0: number
  y0: number
  col0: number
  row0: number
  colW: number // one column plus the gap (px)
  dx: number // pointer travel (px), for the smooth preview
  dy: number
}

function WidgetInspector({
  widget,
  sources,
  onChange,
  onClose,
}: {
  widget: PanelWidget
  sources: PanelDataSource[]
  onChange: (patch: Partial<PanelWidget>) => void
  onClose: () => void
}) {
  const inputCls = 'w-full rounded border border-slate-700 bg-slate-950 px-1.5 py-1 text-xs text-slate-100 outline-none focus:border-sky-500'
  const selectedIds = new Set(widget.source_ids ?? [])

  const toggleMulti = (id: string) => {
    const next = new Set(selectedIds)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    onChange({ source_ids: Array.from(next) })
  }

  return (
    <div className="bg-slate-900 p-3 text-xs space-y-2" data-testid={`widget-inspector-${widget.id}`}>
      <div className="flex items-center justify-between gap-2">
        <span className="font-semibold text-sky-300">Widget settings · {widget.title || widget.type}</span>
        <button type="button" onClick={onClose} className="rounded px-1.5 py-0.5 text-slate-400 hover:bg-slate-800 hover:text-white">
          Done
        </button>
      </div>
      <div className="grid grid-cols-2 gap-1.5">
        <label className="text-[11px] text-slate-400">
          Title
          <input className={inputCls} value={widget.title} onChange={(e) => onChange({ title: e.target.value })} />
        </label>
        <label className="text-[11px] text-slate-400">
          Widget type
          <select className={inputCls} value={widget.type} onChange={(e) => onChange({ type: e.target.value as PanelWidgetType })}>
            <option value="big">Big display</option>
            <option value="gauge">Needle gauge</option>
            <option value="spark">Small chart + value</option>
            <option value="table">Value table</option>
            <option value="alarms">Lit alarms</option>
            <option value="web">Web page / crop</option>
            <option value="controls">PA / ATU / IO controls</option>
          </select>
        </label>
      </div>

      {(widget.type === 'big' || widget.type === 'gauge' || widget.type === 'spark') && (
        <div className="grid grid-cols-3 gap-1.5">
          <label className="col-span-3 text-[11px] text-slate-400">
            Data source
            <select className={inputCls} value={widget.source_id ?? ''} onChange={(e) => onChange({ source_id: e.target.value })}>
              {sources.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.label} ({s.target})
                </option>
              ))}
            </select>
          </label>
          <label className="text-[11px] text-slate-400">
            Scale min
            <NumericInput className={inputCls} allowEmpty placeholder="auto" value={widget.min} onCommit={(v) => onChange({ min: v })} />
          </label>
          <label className="text-[11px] text-slate-400">
            Scale max
            <NumericInput className={inputCls} allowEmpty placeholder="auto" value={widget.max} onCommit={(v) => onChange({ max: v })} />
          </label>
          {widget.type === 'spark' && (
            <label className="text-[11px] text-slate-400" title="size of the value next to the chart, % of the automatic size">
              Value size (%)
              <NumericInput
                className={inputCls}
                allowEmpty
                min={VALUE_PCT_MIN}
                max={VALUE_PCT_MAX}
                step={10}
                placeholder="100"
                testId="widget-value-pct"
                value={widget.value_pct}
                onCommit={(v) => onChange({ value_pct: v == null || v === 100 ? undefined : Math.max(VALUE_PCT_MIN, Math.min(VALUE_PCT_MAX, Math.round(v))) })}
              />
            </label>
          )}
        </div>
      )}

      {(widget.type === 'table' || widget.type === 'alarms') && (
        <div>
          <div className="mb-1 text-[11px] text-slate-400">Data sources shown:</div>
          <div className="flex max-h-28 flex-wrap gap-1 overflow-y-auto">
            {sources.map((s) => (
              <Pill key={s.id} on={selectedIds.has(s.id)} tone="sky" onClick={() => toggleMulti(s.id)}>
                {s.label}
              </Pill>
            ))}
          </div>
          {widget.type === 'table' && (
            <label className="mt-1.5 flex items-center gap-1.5 text-[11px] text-slate-300">
              <input
                type="checkbox"
                checked={widget.include_amp_custom !== false}
                onChange={(e) => onChange({ include_amp_custom: e.target.checked })}
              />
              Add the other MQTT / HTTP fields automatically (<code>custom_fields</code>)
            </label>
          )}
        </div>
      )}
    </div>
  )
}

/** The widget settings as a popup over everything (the full-screen panel too);
 *  Escape or a click outside closes it. */
function InspectorPopup(props: { widget: PanelWidget; sources: PanelDataSource[]; onChange: (patch: Partial<PanelWidget>) => void; onClose: () => void }) {
  const { onClose } = props
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation()
        onClose()
      }
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [onClose])
  if (typeof document === 'undefined') return null
  return createPortal(
    <div
      className="fixed inset-0 z-[70] flex items-center justify-center bg-black/50 p-4"
      onPointerDown={(e) => {
        if (e.target === e.currentTarget) onClose()
      }}
      data-testid="widget-inspector-popup"
    >
      <div className="max-h-[85vh] w-full max-w-md overflow-y-auto rounded-xl border border-sky-500/60 shadow-2xl" role="dialog" aria-label="Widget settings">
        <WidgetInspector {...props} />
      </div>
    </div>,
    document.body,
  )
}

export default function AmpTelemetryPanel({
  onOpenAntennas,
  onOpenAmpSettings,
}: {
  onOpenAntennas?: () => void
  onOpenAmpSettings?: () => void
}) {
  const amp = useRadio((s) => s.amp)
  const meters = useRadio((s) => s.meters)
  const server = useRadio((s) => s.server)
  const interlock = useRadio((s) => s.interlock)
  const mox = useRadio((s) => s.mox || s.tune)
  const lastAlert = server?.last_alert?.Reason

  const panel = usePanelConfig((s) => s.panel)
  const editMode = usePanelConfig((s) => s.editMode)
  const expand = usePanelConfig((s) => s.expand)
  const dirty = usePanelConfig((s) => s.dirty)
  const saving = usePanelConfig((s) => s.saving)
  const setPanel = usePanelConfig((s) => s.setPanel)
  const setEditMode = usePanelConfig((s) => s.setEditMode)
  const cycleExpand = usePanelConfig((s) => s.cycleExpand)
  const setExpand = usePanelConfig((s) => s.setExpand)
  const savePanel = usePanelConfig((s) => s.save)
  const resetDefault = usePanelConfig((s) => s.resetDefault)

  const [inspectId, setInspectId] = useState<string | null>(null)
  const [drag, setDrag] = useState<WidgetDrag | null>(null)
  // pointer events can outrun React's renders: read the live drag and panel
  const dragRef = useRef<WidgetDrag | null>(null)
  const gridRef = useRef<HTMLDivElement | null>(null)

  const allSources = effectiveSources(panel, amp)
  const snap = { amp, meters, server, interlock, mox }
  const resolvedMap = new Map<string, ResolvedValue>()
  for (const s of allSources) {
    resolvedMap.set(s.id, resolveDataSource(s, snap))
  }

  const updateWidget = (id: string, patch: Partial<PanelWidget>) => {
    setPanel({
      ...panel,
      widgets: panel.widgets.map((w) => (w.id === id ? { ...w, ...patch } : w)),
    })
  }

  const removeWidget = (id: string) => {
    setPanel({
      ...panel,
      widgets: panel.widgets.filter((w) => w.id !== id),
    })
    if (inspectId === id) setInspectId(null)
  }

  /** Starts moving (title bar) or resizing (corner) a widget. */
  const startDrag = (e: ReactPointerEvent<HTMLElement>, w: PanelWidget, kind: WidgetDrag['kind']) => {
    if (e.button !== 0) return
    if (kind === 'move' && (e.target as HTMLElement).closest('button, input, select')) return
    e.preventDefault()
    e.stopPropagation()
    e.currentTarget.setPointerCapture(e.pointerId)
    const gridW = gridRef.current?.clientWidth || 360
    dragRef.current = { id: w.id, kind, startX: e.clientX, startY: e.clientY, x0: w.x ?? 0, y0: w.y ?? 0, col0: w.col_span, row0: w.row_span, colW: (gridW + GAP_PX) / PANEL_COLS, dx: 0, dy: 0 }
    setDrag(dragRef.current)
  }

  /** Pointer travel → grid cells; the others make room at once. */
  const moveDrag = (e: ReactPointerEvent<HTMLElement>) => {
    const d = dragRef.current
    if (!d) return
    const dx = e.clientX - d.startX
    const dy = e.clientY - d.startY
    dragRef.current = { ...d, dx, dy }
    setDrag(dragRef.current)
    const panel = usePanelConfig.getState().panel
    const dc = Math.round(dx / d.colW)
    const dr = Math.round(dy / (ROW_PX + GAP_PX))
    const w = panel.widgets.find((x) => x.id === d.id)
    if (!w) return
    let patch: Partial<PanelWidget>
    if (d.kind === 'move') {
      patch = { x: Math.max(0, Math.min(PANEL_COLS - w.col_span, d.x0 + dc)), y: Math.max(0, d.y0 + dr) }
    } else {
      patch = { col_span: Math.max(MIN_COLS, Math.min(PANEL_COLS - (w.x ?? 0), d.col0 + dc)), row_span: Math.max(1, Math.min(MAX_ROWS, d.row0 + dr)) }
    }
    if (Object.entries(patch).every(([k, v]) => w[k as keyof PanelWidget] === v)) return
    const widgets = panel.widgets.map((x) => (x.id === d.id ? { ...x, ...patch } : x))
    setPanel({ ...panel, widgets: layoutWidgets(widgets, { fixedId: d.id }) })
  }

  const endDrag = () => {
    if (!dragRef.current) return
    dragRef.current = null
    setDrag(null)
    const panel = usePanelConfig.getState().panel
    setPanel({ ...panel, widgets: layoutWidgets(panel.widgets, { compact: true }) }) // no holes after a drop
  }

  const addWidget = (type: PanelWidgetType, col: number, row: number) => {
    const id = `w-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 5)}`
    const firstSrc = allSources[0]?.id ?? 'pwr_pa'
    const labels: Record<PanelWidgetType, string> = {
      big: 'Big display',
      gauge: 'Needle',
      spark: 'Chart',
      table: 'Values',
      alarms: 'Alarms',
      web: 'Web page',
      controls: 'PA · ATU controls',
    }
    const w: PanelWidget = {
      id,
      type,
      title: labels[type],
      col_span: col,
      row_span: row,
      x: 0,
      y: bottomRow(panel.widgets), // a new widget goes below the others
      source_id: firstSrc,
      source_ids: allSources.slice(0, 4).map((s) => s.id),
      include_amp_custom: type === 'table',
      web: type === 'web' ? { ...DEFAULT_WEB_SLICE } : undefined,
    }
    setPanel({ ...panel, mode: 'widgets', widgets: [...panel.widgets, w] })
    setInspectId(id)
  }

  const headerControls = (
    <span className="flex flex-wrap items-center gap-1">
      <Pill
        on={panel.mode === 'widgets'}
        onClick={() => {
          const next = { ...panel, mode: 'widgets' as const }
          setPanel(next)
          if (!editMode) void savePanel(next)
        }}
        testId="amp-mode-widgets"
        title="Show the PA / ATU telemetry widgets"
      >
        Data
      </Pill>
      <Pill
        on={panel.mode === 'web'}
        tone="sky"
        onClick={() => {
          const next = { ...panel, mode: 'web' as const }
          setPanel(next)
          if (!editMode) void savePanel(next)
        }}
        testId="amp-mode-web"
        title="Show a web page, or a cropped part of it, instead"
      >
        WWW
      </Pill>
      <Pill
        on={editMode}
        tone="amber"
        onClick={() => setEditMode(!editMode)}
        testId="amp-wysiwyg-toggle"
        title="Edit the panel: add, move and resize widgets"
      >
        ✎ {editMode ? 'Editing' : 'Edit'}
      </Pill>
      <Pill
        on={expand !== 'normal'}
        onClick={cycleExpand}
        testId="amp-expand-toggle"
        title="Panel size (click: in the dock → full height beside the waterfall → full screen)"
      >
        {expand === 'fullscreen' ? '⤡' : '⤢'}
      </Pill>
    </span>
  )

  const renderWidgetBody = (w: PanelWidget) => {
    const fallbackVal: ResolvedValue = {
      id: 'none',
      label: w.title,
      numeric: null,
      text: '—',
      unit: '',
      min: 0,
      max: 100,
      status: 'missing',
      alarmActive: false,
    }
    const primary = (w.source_id ? resolvedMap.get(w.source_id) : undefined) ?? resolvedMap.values().next().value ?? fallbackVal

    switch (w.type) {
      case 'big':
        return <BigDisplayWidget widget={w} val={primary} />
      case 'gauge':
        return <AnalogGaugeWidget widget={w} val={primary} />
      case 'spark':
        return <SparklineWidget widget={w} val={primary} />
      case 'table': {
        const chosenIds = w.source_ids ?? []
        const rows: ResolvedValue[] = chosenIds.map((id) => resolvedMap.get(id)).filter((x): x is ResolvedValue => x != null)
        if (w.include_amp_custom !== false) {
          const seen = new Set(chosenIds)
          for (const s of allSources) {
            if (s.id.startsWith('custom:') && !seen.has(s.id)) {
              const rv = resolvedMap.get(s.id)
              if (rv) rows.push(rv)
            }
          }
        }
        return <ValueTableWidget widget={w} rows={rows} />
      }
      case 'alarms': {
        const items = (w.source_ids ?? []).map((id) => resolvedMap.get(id)).filter((x): x is ResolvedValue => x != null)
        return <AlarmsWidget widget={w} items={items} />
      }
      case 'web':
        return (
          <WebSliceView
            slice={normalizeWebSlice(w.web)}
            editing={editMode}
            onChange={(web) => updateWidget(w.id, { web })}
            testId={`widget-web-${w.id}`}
          />
        )
      case 'controls':
        return <ControlsWidget amp={amp} extCat={server?.ext_cat} onOpenAntennas={onOpenAntennas} />
    }
  }

  const cardContent = (
    <Card title="Amplifier · ATU" right={headerControls}>
      {/* Safety interlock is always pinned at the top regardless of custom layout */}
      {interlock && (
        <div className="mb-2 flex items-center justify-between gap-2 rounded-lg border border-rose-700 bg-rose-950/70 px-2 py-1.5 text-sm text-rose-100" role="alert" data-testid="interlock-banner">
          <span>
            <b>TX INTERLOCK</b> · {interlock}
          </span>
          <button type="button" onClick={() => sendCommand('clear_interlock')} className="rounded border border-rose-500 px-2 py-0.5 text-xs hover:bg-rose-800">
            Clear
          </button>
        </div>
      )}
      {!interlock && lastAlert && <div className="mb-2 rounded bg-amber-950/60 px-2 py-1 text-xs text-amber-200">Last TX drop: {lastAlert}</div>}

      {/* edit mode toolbar */}
      {editMode && (
        <div className="mb-2 space-y-1.5 rounded-lg border border-amber-500/40 bg-amber-950/20 p-2 text-xs" data-testid="wysiwyg-toolbar">
          <div className="flex flex-wrap items-center gap-1">
            {panel.mode === 'widgets' &&
              WIDGET_PALETTE.map((item) => (
                <Pill key={item.type} onClick={() => addWidget(item.type, item.col, item.row)} testId={`add-widget-${item.type}`}>
                  {item.label}
                </Pill>
              ))}
            <span className="ml-auto flex items-center gap-1">
              {onOpenAmpSettings && (
                <Pill onClick={onOpenAmpSettings} tone="sky" testId="open-panel-sources">
                  Data sources…
                </Pill>
              )}
              <Pill onClick={resetDefault} title="Back to the default widget layout">
                Default
              </Pill>
              <Pill
                on
                tone="emerald"
                disabled={saving}
                onClick={() => void savePanel().then((ok) => ok && setEditMode(false))}
                testId="wysiwyg-save"
              >
                {saving ? 'Saving…' : dirty ? 'Save layout *' : 'Save'}
              </Pill>
            </span>
          </div>
          <p className="text-[11px] text-slate-400">
            Like windows: drag a widget by its title bar to move it (the others make room), drag its lower right corner <b>↘</b> to resize it. Click <b>⚙</b> for its settings (data source, scale, value size, web page crop).
          </p>
        </div>
      )}

      {panel.mode === 'web' ? (
        <div className="h-full min-h-[180px] flex-1 rounded-xl border border-slate-800 bg-slate-950/70 overflow-hidden">
          <WebSliceView
            slice={panel.web_view}
            editing={editMode}
            onChange={(web_view) => setPanel({ ...panel, web_view })}
            testId="panel-full-web"
          />
        </div>
      ) : (
        <>
          <div
            ref={gridRef}
            className="relative grid grid-cols-12"
            style={{ gridAutoRows: `${ROW_PX}px`, gap: `${GAP_PX}px` }}
            data-testid="wysiwyg-grid"
            data-cols={PANEL_COLS}
          >
            {panel.widgets.map((w) => {
              const inspecting = editMode && inspectId === w.id
              const dragging = drag?.id === w.id
              // while dragged, the widget follows the pointer smoothly; its
              // grid cell (and the room the others make) snaps to columns / rows
              let shift: string | undefined
              let grow: { w: number; h: number } | undefined
              if (drag && dragging && drag.kind === 'move') {
                const sx = drag.dx - ((w.x ?? 0) - drag.x0) * drag.colW
                const sy = drag.dy - ((w.y ?? 0) - drag.y0) * (ROW_PX + GAP_PX)
                shift = `translate(${sx}px, ${sy}px)`
              } else if (drag && dragging) {
                grow = { w: drag.dx - (w.col_span - drag.col0) * drag.colW, h: drag.dy - (w.row_span - drag.row0) * (ROW_PX + GAP_PX) }
              }
              const scroll = w.type === 'table' || w.type === 'controls' || w.type === 'alarms'
              return (
                <div
                  key={w.id}
                  data-testid={`panel-widget-${w.id}`}
                  data-col={w.col_span}
                  data-row={w.row_span}
                  data-x={w.x}
                  data-y={w.y}
                  style={{
                    gridColumn: `${(w.x ?? 0) + 1} / span ${w.col_span}`,
                    gridRow: `${(w.y ?? 0) + 1} / span ${w.row_span}`,
                    transform: shift,
                    width: grow ? `calc(100% + ${grow.w}px)` : undefined,
                    height: grow ? `calc(100% + ${grow.h}px)` : undefined,
                  }}
                  className={`relative flex min-w-0 flex-col overflow-hidden rounded-xl border bg-slate-950/65 ${
                    dragging ? 'z-30 border-sky-400 opacity-90 shadow-2xl shadow-sky-950' : editMode ? 'border-sky-500/50 ring-1 ring-sky-500/20' : 'border-slate-800/90'
                  } ${inspecting ? 'ring-2 ring-sky-400' : ''}`}
                >
                  {editMode && (
                    <div
                      className={`flex items-center gap-0.5 border-b border-slate-800/90 bg-slate-900/90 px-1.5 py-0.5 text-[10px] text-slate-300 ${dragging ? 'cursor-grabbing' : 'cursor-grab'} select-none touch-none`}
                      title="Drag to move the widget"
                      onPointerDown={(e) => startDrag(e, w, 'move')}
                      onPointerMove={moveDrag}
                      onPointerUp={endDrag}
                      onPointerCancel={endDrag}
                      data-testid={`move-handle-${w.id}`}
                    >
                      <span className="text-slate-500">⠿</span>
                      <span className="min-w-0 flex-1 truncate font-semibold text-slate-300">{w.title || w.type}</span>
                      {(dragging || w.col_span >= 6) && (
                        <span className={`mx-0.5 shrink-0 font-mono ${dragging ? 'text-sky-300' : 'text-slate-500'}`} title="width × height (rows)">
                          {spanLabel(w.col_span)} × {w.row_span}
                        </span>
                      )}
                      <button
                        type="button"
                        onClick={() => setInspectId(inspecting ? null : w.id)}
                        className={`rounded px-1.5 py-0.5 ${inspecting ? 'bg-sky-600 text-white' : 'bg-slate-800 hover:bg-slate-700'}`}
                        title="Widget settings"
                        data-testid={`inspect-btn-${w.id}`}
                      >
                        ⚙
                      </button>
                      <button type="button" onClick={() => removeWidget(w.id)} className="rounded px-1 text-rose-400 hover:bg-rose-950" title="Remove the widget">
                        ×
                      </button>
                    </div>
                  )}

                  <div className={`min-h-0 flex-1 ${scroll ? 'overflow-y-auto' : 'overflow-hidden'}`}>{renderWidgetBody(w)}</div>

                  {editMode && (
                    <div
                      data-testid={`resize-handle-${w.id}`}
                      title="Drag to resize the widget"
                      onPointerDown={(e) => startDrag(e, w, 'resize')}
                      onPointerMove={moveDrag}
                      onPointerUp={endDrag}
                      onPointerCancel={endDrag}
                      className="absolute bottom-0 right-0 z-20 flex h-5 w-5 cursor-nwse-resize touch-none select-none items-center justify-center rounded-tl bg-sky-600/80 font-mono text-[10px] text-white hover:bg-sky-500"
                    >
                      ↘
                    </div>
                  )}
                </div>
              )
            })}
          </div>
          {editMode &&
            (() => {
              const w = inspectId ? panel.widgets.find((x) => x.id === inspectId) : undefined
              return w ? <InspectorPopup widget={w} sources={allSources} onChange={(patch) => updateWidget(w.id, patch)} onClose={() => setInspectId(null)} /> : null
            })()}
        </>
      )}
    </Card>
  )

  if (expand === 'fullscreen' && typeof document !== 'undefined') {
    return createPortal(
      <div className="fixed inset-0 z-40 flex flex-col bg-slate-950/90 p-3 backdrop-blur-sm" data-testid="amp-fullscreen-overlay">
        <div className="mb-2 flex justify-end">
          <Pill on tone="sky" onClick={() => setExpand('normal')}>
            ⤡ Back to the dock
          </Pill>
        </div>
        <div className="min-h-0 flex-1 flex flex-col">{cardContent}</div>
      </div>,
      document.body,
    )
  }

  return cardContent
}
