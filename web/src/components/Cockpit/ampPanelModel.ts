// SPDX-License-Identifier: GPL-2.0-or-later
// Data model, built-in catalog, value resolver and defaults for the editable
// Amplifier & ATU panel (persisted in config.json under "amp_panel").

import type { AmpTelemetry, ExtCATState, IOBoardState, Meters, ServerState } from '../../api/types.ts'
import { swrLevel } from './logic.ts'

export type DataSourceKind = 'builtin' | 'amp_custom' | 'pico_reg'

export type AlarmTrigger = 'crit' | 'warn' | 'nonzero' | 'truthy' | 'fault_text'

export interface PanelDataSource {
  id: string
  label: string
  kind: DataSourceKind
  /** builtin key (e.g. "amp.fwd_w"), amp custom_fields key, or Pico register index ("0".."35") */
  target: string
  /** Optional JSON path in MQTT/HTTP telemetry; synced to amp.custom_fields on Settings save */
  json_path?: string
  unit?: string
  min?: number
  max?: number
  precision?: number
  scale?: number
  offset?: number
  warn_above?: number
  crit_above?: number
  alarm_when?: AlarmTrigger
}

export interface WebSliceConfig {
  url: string
  title?: string
  crop: boolean
  page_w: number
  page_h: number
  offset_x: number
  offset_y: number
  scale: number
}

export type PanelWidgetType = 'big' | 'gauge' | 'spark' | 'table' | 'alarms' | 'web' | 'controls'

export interface PanelWidget {
  id: string
  type: PanelWidgetType
  title: string
  /** Grid width in twelfths of the panel (one of COL_SPANS: 1/6 … full). */
  col_span: number
  /** Height in grid rows (1..MAX_ROWS, 66 px each plus the 6 px gap). */
  row_span: number
  /** Position on the grid: first column (0..11) and row (0..). Absent in
   *  layouts saved before: then placed in order, as the grid flowed them. */
  x?: number
  y?: number
  /** Single primary source for big / gauge / spark. */
  source_id?: string
  /** Multi-source list for table / alarms. */
  source_ids?: string[]
  /** Automatically append any unmapped MQTT/HTTP amp.custom_fields to a table widget. */
  include_amp_custom?: boolean
  min?: number
  max?: number
  /** Chart + value: size of the value, % of the automatic size (absent = 100). */
  value_pct?: number
  web?: WebSliceConfig
}

/** Limits of PanelWidget.value_pct. */
export const VALUE_PCT_MIN = 40
export const VALUE_PCT_MAX = 300

export interface AmpPanelConfig {
  mode: 'widgets' | 'web'
  /** 12: col_span counts twelfths. Absent in layouts saved before, where it
   *  counted quarters (normalizeAmpPanelConfig converts them). */
  grid_cols?: number
  web_view: WebSliceConfig
  sources: PanelDataSource[]
  widgets: PanelWidget[]
}

export interface BuiltinCatalogItem {
  target: string
  label: string
  unit: string
  min: number
  max: number
  precision: number
  warn_above?: number
  crit_above?: number
  alarm_when?: AlarmTrigger
}

export const BUILTIN_SOURCES_CATALOG: BuiltinCatalogItem[] = [
  { target: 'amp.fwd_w', label: 'PA FWD power', unit: 'W', min: 0, max: 1000, precision: 0, warn_above: 800, crit_above: 1000 },
  { target: 'amp.ref_w', label: 'PA REV power', unit: 'W', min: 0, max: 150, precision: 1, warn_above: 40, crit_above: 80 },
  { target: 'amp.swr', label: 'SWR PA', unit: '', min: 1, max: 3.5, precision: 2, warn_above: 1.8, crit_above: 2.5 },
  { target: 'amp.temp_c', label: 'Temp PA', unit: '°C', min: 15, max: 85, precision: 0, warn_above: 55, crit_above: 68 },
  { target: 'amp.voltage_v', label: 'PA voltage', unit: 'V', min: 0, max: 60, precision: 1 },
  { target: 'amp.current_a', label: 'PA current', unit: 'A', min: 0, max: 35, precision: 1, warn_above: 22, crit_above: 28 },
  { target: 'amp.state', label: 'PA state', unit: '', min: 0, max: 1, precision: 0, alarm_when: 'fault_text' },
  { target: 'amp.band', label: 'PA band', unit: '', min: 0, max: 1, precision: 0 },
  { target: 'amp.fault_reason', label: 'PA fault', unit: '', min: 0, max: 1, precision: 0, alarm_when: 'truthy' },
  { target: 'hl2.fwd_w', label: 'HL2 FWD power', unit: 'W', min: 0, max: 6, precision: 2, warn_above: 5.2, crit_above: 5.8 },
  { target: 'hl2.rev_w', label: 'HL2 REV power', unit: 'W', min: 0, max: 2, precision: 2, warn_above: 0.5, crit_above: 1.0 },
  { target: 'hl2.swr', label: 'SWR Meter (HL2)', unit: '', min: 1, max: 3.5, precision: 2, warn_above: 1.8, crit_above: 2.5 },
  { target: 'hl2.temp_c', label: 'Temp HL2', unit: '°C', min: 15, max: 65, precision: 1, warn_above: 48, crit_above: 55 },
  { target: 'hl2.pa_a', label: 'HL2 PA current', unit: 'A', min: 0, max: 2.5, precision: 2, warn_above: 1.8, crit_above: 2.2 },
  { target: 'hl2.swr_foldback', label: 'SWR Foldback', unit: '', min: 0, max: 1, precision: 0, alarm_when: 'truthy' },
  { target: 'ioboard.atu', label: 'Status ATU (HL2 IO)', unit: '', min: 0, max: 1, precision: 0, alarm_when: 'fault_text' },
  { target: 'ioboard.rx_ant', label: 'RX antenna (IO)', unit: '', min: 1, max: 4, precision: 0 },
  { target: 'ioboard.tx_ant', label: 'TX antenna (IO)', unit: '', min: 1, max: 4, precision: 0 },
  { target: 'ioboard.tuner', label: 'ATU setting / code (Pico reg 7)', unit: '', min: 0, max: 255, precision: 0 },
  { target: 'ioboard.fault', label: 'Fault IO Board', unit: '', min: 0, max: 255, precision: 0, alarm_when: 'nonzero' },
  { target: 'extcat.tuner_raw', label: 'ATU setting (ExtCAT ZZZS)', unit: '', min: 0, max: 10, precision: 0 },
  { target: 'extcat.tuning', label: 'ATU tuning (ExtCAT)', unit: '', min: 0, max: 1, precision: 0, alarm_when: 'truthy' },
  { target: 'extcat.trip_mask', label: 'PA Trip (ExtCAT ZZZA)', unit: '', min: 0, max: 255, precision: 0, alarm_when: 'nonzero' },
  { target: 'station.interlock', label: 'TX Interlock', unit: '', min: 0, max: 1, precision: 0, alarm_when: 'truthy' },
  { target: 'station.mox', label: 'Transmitting (TX)', unit: '', min: 0, max: 1, precision: 0, alarm_when: 'truthy' },
  { target: 'rx.s_dbm', label: 'S-Meter RX', unit: 'dBm', min: -130, max: -20, precision: 1 },
]

export const DEFAULT_WEB_SLICE: WebSliceConfig = {
  url: '',
  title: 'Amplifier / ATU web page',
  crop: false,
  page_w: 1024,
  page_h: 768,
  offset_x: 0,
  offset_y: 0,
  scale: 1,
}

export const DEFAULT_PANEL_SOURCES: PanelDataSource[] = [
  { id: 'pwr_pa', label: 'PA power', kind: 'builtin', target: 'amp.fwd_w', unit: 'W', min: 0, max: 600, precision: 0, warn_above: 500, crit_above: 650 },
  { id: 'pwr_hl2', label: 'HL2 power', kind: 'builtin', target: 'hl2.fwd_w', unit: 'W', min: 0, max: 6, precision: 2, warn_above: 5.0, crit_above: 5.6 },
  { id: 'swr_pa', label: 'SWR PA', kind: 'builtin', target: 'amp.swr', unit: '', min: 1, max: 3.5, precision: 2, warn_above: 1.8, crit_above: 2.5, alarm_when: 'crit' },
  { id: 'swr_meter', label: 'SWR Meter', kind: 'builtin', target: 'hl2.swr', unit: '', min: 1, max: 3.5, precision: 2, warn_above: 1.8, crit_above: 2.5, alarm_when: 'crit' },
  { id: 'swr_atu', label: 'SWR ATU', kind: 'amp_custom', target: 'swr_atu', json_path: '', unit: '', min: 1, max: 3.5, precision: 2, warn_above: 1.8, crit_above: 2.5, alarm_when: 'crit' },
  { id: 'atu_setting', label: 'ATU setting', kind: 'builtin', target: 'ioboard.atu', unit: '', min: 0, max: 1, precision: 0, alarm_when: 'fault_text' },
  { id: 'temp_pa', label: 'Temp PA', kind: 'builtin', target: 'amp.temp_c', unit: '°C', min: 15, max: 85, precision: 0, warn_above: 55, crit_above: 68, alarm_when: 'crit' },
  { id: 'temp_hl2', label: 'Temp HL2', kind: 'builtin', target: 'hl2.temp_c', unit: '°C', min: 15, max: 65, precision: 1, warn_above: 48, crit_above: 55, alarm_when: 'crit' },
  { id: 'pa_state', label: 'PA state', kind: 'builtin', target: 'amp.state', unit: '', precision: 0, alarm_when: 'fault_text' },
  { id: 'pa_volt', label: 'PA voltage', kind: 'builtin', target: 'amp.voltage_v', unit: 'V', min: 0, max: 60, precision: 1 },
  { id: 'pa_curr', label: 'PA current', kind: 'builtin', target: 'amp.current_a', unit: 'A', min: 0, max: 35, precision: 1, warn_above: 22, crit_above: 28 },
  { id: 'interlock', label: 'Interlock', kind: 'builtin', target: 'station.interlock', unit: '', alarm_when: 'truthy' },
  { id: 'foldback', label: 'SWR Foldback', kind: 'builtin', target: 'hl2.swr_foldback', unit: '', alarm_when: 'truthy' },
]

export const DEFAULT_PANEL_WIDGETS: PanelWidget[] = [
  {
    id: 'w-alarms',
    type: 'alarms',
    title: 'PA · ATU alarms',
    col_span: 12,
    row_span: 1,
    source_ids: ['interlock', 'pa_state', 'swr_pa', 'swr_meter', 'foldback', 'atu_setting'],
  },
  {
    id: 'w-pwr',
    type: 'big',
    title: 'Output power',
    col_span: 6,
    row_span: 2,
    source_id: 'pwr_pa',
    min: 0,
    max: 600,
  },
  {
    id: 'w-swr-gauge',
    type: 'gauge',
    title: 'SWR',
    col_span: 6,
    row_span: 2,
    source_id: 'swr_meter',
    min: 1,
    max: 3,
  },
  {
    id: 'w-temp-spark',
    type: 'spark',
    title: 'Temperature',
    col_span: 6,
    row_span: 2,
    source_id: 'temp_pa',
    min: 20,
    max: 75,
  },
  {
    id: 'w-table',
    type: 'table',
    title: 'PA / ATU values',
    col_span: 6,
    row_span: 2,
    source_ids: ['atu_setting', 'swr_pa', 'pwr_hl2', 'pa_volt', 'pa_curr'],
    include_amp_custom: true,
  },
  {
    id: 'w-controls',
    type: 'controls',
    title: 'PA · ATU · IO controls',
    col_span: 12,
    row_span: 2,
  },
]

/** The panel grid: 12 columns, so widgets can sit 2, 3, 4 or 6 to a row. */
export const PANEL_COLS = 12
/** Widget widths in twelfths: 1/6, 1/4, 1/3, 1/2, 2/3, 3/4, full. */
export const COL_SPANS = [2, 3, 4, 6, 8, 9, 12] as const

/** The allowed width nearest to n twelfths. */
export function snapSpan(n: number): number {
  let best: number = COL_SPANS[0]
  for (const s of COL_SPANS) if (Math.abs(s - n) < Math.abs(best - n)) best = s
  return best
}

/** The next allowed width up (dir 1) or down (dir −1). */
export function stepSpan(n: number, dir: 1 | -1): number {
  const i = COL_SPANS.indexOf(snapSpan(n) as (typeof COL_SPANS)[number])
  return COL_SPANS[Math.max(0, Math.min(COL_SPANS.length - 1, i + dir))]
}

const SPAN_LABEL: Record<number, string> = { 2: '1/6', 3: '1/4', 4: '1/3', 6: '1/2', 8: '2/3', 9: '3/4', 12: 'full' }

/** Narrowest widget (twelfths) and tallest (rows). */
export const MIN_COLS = 2
export const MAX_ROWS = 8

function clampInt(v: number, lo: number, hi: number): number {
  return Math.max(lo, Math.min(hi, Math.round(Number.isFinite(v) ? v : lo)))
}

type Placed = PanelWidget & { x: number; y: number }

function overlap(a: Placed, b: Placed): boolean {
  return a.x < b.x + b.col_span && b.x < a.x + a.col_span && a.y < b.y + b.row_span && b.y < a.y + a.row_span
}

/**
 * Gives every widget a free place on the 12-column grid, like windows that
 * cannot overlap. The widget being dragged (fixedId) stays where it is put
 * and the others move out of its way; with compact, every widget then rises
 * as far as it can (no holes), as after a drop. Widgets without a position
 * (layouts saved before) are placed in order, as the grid used to flow them.
 * The array order is kept.
 */
export function layoutWidgets(ws: PanelWidget[], opts: { fixedId?: string; compact?: boolean } = {}): Placed[] {
  const placed: Placed[] = []
  const out = new Map<string, Placed>()
  const fits = (c: Placed) => placed.every((p) => !overlap(p, c))
  const xOf = (w: PanelWidget) => Math.max(0, Math.min(PANEL_COLS - Math.min(PANEL_COLS, w.col_span), w.x ?? 0))
  const put = (w: PanelWidget, x: number, y: number) => {
    const p = { ...w, x, y }
    placed.push(p)
    out.set(w.id, p)
  }
  const fixed = opts.fixedId ? ws.find((w) => w.id === opts.fixedId && w.x != null && w.y != null) : undefined
  if (fixed) put(fixed, xOf(fixed), Math.max(0, fixed.y!))
  const positioned = ws.filter((w) => w !== fixed && w.x != null && w.y != null).sort((a, b) => a.y! - b.y! || a.x! - b.x!)
  for (const w of positioned) {
    const x = xOf(w)
    let y = opts.compact ? 0 : Math.max(0, w.y!)
    while (!fits({ ...w, x, y })) y++
    put(w, x, y)
  }
  let cx = 0
  let cy = 0
  for (const w of ws) {
    if (out.has(w.id)) continue
    const span = Math.min(PANEL_COLS, w.col_span)
    for (;;) {
      if (cx + span > PANEL_COLS) {
        cx = 0
        cy++
      }
      if (fits({ ...w, x: cx, y: cy })) break
      cx++
    }
    put(w, cx, cy)
    cx += span
  }
  return ws.map((w) => out.get(w.id)!)
}

/** The first free row below every widget. */
export function bottomRow(ws: PanelWidget[]): number {
  return layoutWidgets(ws).reduce((m, w) => Math.max(m, w.y + w.row_span), 0)
}

/** "1/3" for 4 twelfths. */
export function spanLabel(n: number): string {
  return SPAN_LABEL[n] ?? String(n) + '/12'
}

export function defaultAmpPanelConfig(): AmpPanelConfig {
  return {
    mode: 'widgets',
    grid_cols: PANEL_COLS,
    web_view: { ...DEFAULT_WEB_SLICE },
    sources: DEFAULT_PANEL_SOURCES.map((s) => ({ ...s })),
    // placed on the grid in order (the defaults carry no positions)
    widgets: layoutWidgets(
      DEFAULT_PANEL_WIDGETS.map((w) => ({
        ...w,
        source_ids: w.source_ids ? [...w.source_ids] : undefined,
        web: w.web ? { ...w.web } : undefined,
      })),
    ),
  }
}

export function normalizeWebSlice(w?: Partial<WebSliceConfig> | null): WebSliceConfig {
  return {
    url: typeof w?.url === 'string' ? w.url : '',
    title: typeof w?.title === 'string' ? w.title : 'Panel WWW',
    crop: Boolean(w?.crop),
    page_w: Number.isFinite(w?.page_w) && (w?.page_w ?? 0) >= 200 ? Math.round(w!.page_w!) : 1024,
    page_h: Number.isFinite(w?.page_h) && (w?.page_h ?? 0) >= 150 ? Math.round(w!.page_h!) : 768,
    offset_x: Number.isFinite(w?.offset_x) ? Math.round(w!.offset_x!) : 0,
    offset_y: Number.isFinite(w?.offset_y) ? Math.round(w!.offset_y!) : 0,
    scale: Number.isFinite(w?.scale) && (w?.scale ?? 0) >= 0.2 && (w?.scale ?? 0) <= 4 ? Number(w!.scale!) : 1,
  }
}

export function normalizeAmpPanelConfig(raw?: Partial<AmpPanelConfig> | null): AmpPanelConfig {
  const def = defaultAmpPanelConfig()
  if (!raw || typeof raw !== 'object') return def
  const sources =
    Array.isArray(raw.sources) && raw.sources.length > 0
      ? raw.sources.filter((s) => s && typeof s.id === 'string' && typeof s.target === 'string')
      : def.sources
  // layouts saved before the 12-column grid counted quarters
  const unit = raw.grid_cols === PANEL_COLS ? 1 : 3
  const widgets =
    Array.isArray(raw.widgets) && raw.widgets.length > 0
      ? raw.widgets
          .filter((w) => w && typeof w.id === 'string' && typeof w.type === 'string')
          .map((w) => ({
            ...w,
            // quarters snap to the widths of the old 4-column grid
            col_span: unit === 3 ? snapSpan((w.col_span || 2) * 3) : clampInt(w.col_span || 6, MIN_COLS, PANEL_COLS),
            row_span: clampInt(w.row_span || 2, 1, MAX_ROWS),
            x: Number.isFinite(w.x) ? Math.max(0, Math.round(w.x!)) : undefined,
            y: Number.isFinite(w.y) ? Math.max(0, Math.round(w.y!)) : undefined,
            web: w.web ? normalizeWebSlice(w.web) : undefined,
          }))
      : def.widgets
  return {
    mode: raw.mode === 'web' ? 'web' : 'widgets',
    grid_cols: PANEL_COLS,
    web_view: normalizeWebSlice(raw.web_view),
    sources,
    widgets: layoutWidgets(widgets),
  }
}

export interface TelemetrySnapshot {
  amp: AmpTelemetry | null
  meters: Meters | null
  server: ServerState | null
  interlock: string
  mox: boolean
}

export interface ResolvedValue {
  id: string
  label: string
  numeric: number | null
  text: string
  unit: string
  min: number
  max: number
  warn_above?: number
  crit_above?: number
  status: 'ok' | 'warn' | 'crit' | 'missing'
  alarmActive: boolean
}

/** Lists all configured sources PLUS any live MQTT/HTTP custom_fields not yet wrapped in a source. */
export function effectiveSources(cfg: AmpPanelConfig, amp: AmpTelemetry | null): PanelDataSource[] {
  const out = [...cfg.sources]
  const knownCustom = new Set(out.filter((s) => s.kind === 'amp_custom').map((s) => s.target))
  for (const cf of amp?.custom_fields ?? []) {
    if (!knownCustom.has(cf.key)) {
      out.push({
        id: `custom:${cf.key}`,
        label: cf.label || cf.key,
        kind: 'amp_custom',
        target: cf.key,
        unit: cf.unit ?? '',
        precision: cf.precision ?? 1,
        warn_above: cf.warn_above,
        crit_above: cf.crit_above,
      })
    }
  }
  return out
}

function evalStatus(num: number | null, src: PanelDataSource, fallbackStatus?: string): 'ok' | 'warn' | 'crit' | 'missing' {
  if (fallbackStatus === 'crit' || fallbackStatus === 'warn' || fallbackStatus === 'ok') {
    if (num == null && fallbackStatus !== 'crit' && fallbackStatus !== 'warn') return 'missing'
    if (fallbackStatus === 'crit' || fallbackStatus === 'warn') return fallbackStatus
  }
  if (num == null || !Number.isFinite(num)) return 'missing'
  if (src.crit_above != null && num >= src.crit_above) return 'crit'
  if (src.warn_above != null && num >= src.warn_above) return 'warn'
  return 'ok'
}

function evalAlarm(num: number | null, text: string, status: 'ok' | 'warn' | 'crit' | 'missing', trigger?: AlarmTrigger): boolean {
  switch (trigger) {
    case 'warn':
      return status === 'warn' || status === 'crit'
    case 'nonzero':
      return num != null && num !== 0
    case 'truthy':
      return (num != null && num > 0) || (text !== '' && text !== '—' && text !== 'OFF' && text !== '0' && text !== 'OK' && text !== 'idle')
    case 'fault_text': {
      const up = text.toUpperCase()
      return up.includes('FAULT') || up.includes('FAIL') || up.includes('ERR') || up.includes('TRIP') || up.includes('TUNING')
    }
    case 'crit':
    default:
      return status === 'crit'
  }
}

export function resolveDataSource(src: PanelDataSource, snap: TelemetrySnapshot): ResolvedValue {
  const { amp, meters, server, interlock, mox } = snap
  const io: IOBoardState | undefined = server?.ioboard
  const ext: ExtCATState | undefined = server?.ext_cat
  const prec = src.precision ?? 1
  const scale = src.scale ?? 1
  const offset = src.offset ?? 0
  const min = src.min ?? 0
  const max = src.max ?? 100
  const unit = src.unit ?? ''

  let rawNum: number | null = null
  let rawText: string | null = null
  let serverFieldStatus: string | undefined

  if (src.kind === 'amp_custom') {
    const cf = amp?.custom_fields?.find((f) => f.key === src.target)
    if (cf) {
      if (cf.value != null && Number.isFinite(cf.value)) rawNum = cf.value
      else if (cf.text != null) rawText = cf.text
      serverFieldStatus = cf.status
    }
  } else if (src.kind === 'pico_reg') {
    const idx = Number(src.target)
    const regs = io?.registers
    if (regs && Number.isInteger(idx) && idx >= 0 && idx < regs.length) {
      rawNum = regs[idx]
    }
  } else {
    switch (src.target) {
      case 'amp.fwd_w':
        rawNum = amp?.enabled && amp.fwd_w != null ? amp.fwd_w : meters?.hl2_fwd_w ?? null
        serverFieldStatus = amp?.field_status?.fwd_w
        break
      case 'amp.ref_w':
        rawNum = amp?.enabled && amp.ref_w != null ? amp.ref_w : meters?.hl2_rev_w ?? null
        serverFieldStatus = amp?.field_status?.ref_w
        break
      case 'amp.swr':
        rawNum = amp?.enabled && amp.swr != null ? amp.swr : null
        serverFieldStatus = amp?.field_status?.swr ?? (rawNum != null ? swrLevel(rawNum) : undefined)
        break
      case 'amp.temp_c':
        rawNum = amp?.enabled && amp.temp_c != null ? amp.temp_c : meters?.hl2_temp_c ?? null
        serverFieldStatus = amp?.field_status?.temp_c
        break
      case 'amp.voltage_v':
        rawNum = amp?.voltage_v ?? null
        serverFieldStatus = amp?.field_status?.voltage_v
        break
      case 'amp.current_a':
        rawNum = amp?.current_a ?? null
        serverFieldStatus = amp?.field_status?.current_a
        break
      case 'amp.state':
        rawText = amp?.enabled ? amp.state ?? (amp.connected ? 'ONLINE' : 'OFFLINE') : mox ? 'TX' : 'RX'
        if (rawText === 'FAULT') serverFieldStatus = 'crit'
        break
      case 'amp.band':
        rawText = amp?.band || server?.band || '—'
        break
      case 'amp.fault_reason':
        rawText = amp?.fault_reason || ''
        if (rawText) serverFieldStatus = 'crit'
        break
      case 'hl2.fwd_w':
        rawNum = meters?.hl2_fwd_w ?? null
        break
      case 'hl2.rev_w':
        rawNum = meters?.hl2_rev_w ?? null
        break
      case 'hl2.swr':
        rawNum = meters?.hl2_swr ?? null
        if (rawNum != null) serverFieldStatus = swrLevel(rawNum)
        break
      case 'hl2.temp_c':
        rawNum = meters?.hl2_temp_c ?? null
        break
      case 'hl2.pa_a':
        rawNum = meters?.hl2_pa_a ?? null
        break
      case 'hl2.swr_foldback':
        rawNum = meters?.swr_foldback ? 1 : 0
        rawText = meters?.swr_foldback ? 'FOLDBACK' : 'OK'
        if (meters?.swr_foldback) serverFieldStatus = 'warn'
        break
      case 'ioboard.atu':
        rawText = io?.present ? `${io.atu}${io.atu_auto ? ' (Auto)' : ''}` : ext?.enabled ? (ext.tuning ? 'tuning' : ext.tuner_raw || 'idle') : '—'
        if (io?.atu === 'failed') serverFieldStatus = 'crit'
        else if (io?.atu === 'tuning') serverFieldStatus = 'warn'
        break
      case 'ioboard.rx_ant':
        rawNum = io?.present ? io.rx_ant + 1 : null
        break
      case 'ioboard.tx_ant':
        rawNum = io?.present ? io.tx_ant + 1 : null
        break
      case 'ioboard.tuner':
        rawNum = io?.present ? io.tuner : null
        rawText = io?.present ? `0x${io.tuner.toString(16).padStart(2, '0').toUpperCase()}` : '—'
        break
      case 'ioboard.fault':
        rawNum = io?.present ? io.fault : 0
        if (rawNum) serverFieldStatus = 'crit'
        break
      case 'extcat.tuner_raw':
        rawText = ext?.enabled ? ext.tuner_raw || (ext.tuning ? 'TUNING' : 'IDLE') : '—'
        break
      case 'extcat.tuning':
        rawNum = ext?.tuning ? 1 : 0
        rawText = ext?.tuning ? 'TUNING' : 'IDLE'
        if (ext?.tuning) serverFieldStatus = 'warn'
        break
      case 'extcat.trip_mask':
        rawNum = ext?.trip_mask ?? 0
        rawText = rawNum ? `0x${rawNum.toString(16).toUpperCase()}` : 'OK'
        if (rawNum) serverFieldStatus = 'crit'
        break
      case 'station.interlock':
        rawNum = interlock ? 1 : 0
        rawText = interlock || 'OK'
        if (interlock) serverFieldStatus = 'crit'
        break
      case 'station.mox':
        rawNum = mox ? 1 : 0
        rawText = mox ? 'TX' : 'RX'
        if (mox) serverFieldStatus = 'warn'
        break
      case 'rx.s_dbm':
        rawNum = meters && meters.s_dbm > -190 ? meters.s_dbm : null
        break
    }
  }

  const num = rawNum != null && Number.isFinite(rawNum) ? rawNum * scale + offset : null
  const text =
    rawText != null && rawText !== ''
      ? rawText
      : num != null
        ? num.toFixed(Math.max(0, Math.min(4, prec)))
        : '—'
  const status = evalStatus(num, src, serverFieldStatus)
  const alarmActive = evalAlarm(num, text, status, src.alarm_when)

  return {
    id: src.id,
    label: src.label,
    numeric: num,
    text,
    unit,
    min,
    max: max > min ? max : min + 1,
    warn_above: src.warn_above,
    crit_above: src.crit_above,
    status,
    alarmActive,
  }
}
