// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import type { AmpTelemetry, Meters, ServerState } from '../../api/types.ts'
import { useDisplay } from '../../store/displayStore.ts'
import { usePanelConfig } from '../../store/panelConfigStore.ts'
import { useRadio } from '../../store/radioStore.ts'
import PanafallToolbar, { type PanafallFps } from '../Panafall/PanafallToolbar.tsx'
import AmpTelemetryPanel from './AmpTelemetryPanel.tsx'
import IOBoardSection from './IOBoardSection.tsx'
import PanelSourcesEditor from './PanelSourcesEditor.tsx'
import TxKeys from './TxKeys.tsx'
import { BigDisplayWidget, sparkValueSize } from './AmpPanelWidgets.tsx'
import { COL_SPANS, defaultAmpPanelConfig, layoutWidgets, normalizeAmpPanelConfig, resolveDataSource, snapSpan, spanLabel, stepSpan, type PanelWidget } from './ampPanelModel.ts'

function seed<T extends object>(store: { setState: (p: Partial<T>) => void; getInitialState: () => T }, p: Partial<T>): void {
  store.setState(p)
  Object.assign(store.getInitialState(), p)
}

const baseFps: PanafallFps = { draw: 30, data: 30, gapMs: 16, janks: 0, drawMs: 1.0, timer: 0, focused: true, pacer: null }

describe('PanafallToolbar width in X and kHz', () => {
  it('switches between zoom multiplier (X) and kHz span options', () => {
    seed(useRadio, {
      server: { full_span_hz: 192000 * 0.92, spectrum: { zoom: 2, pan_hz: 0 } } as unknown as ServerState,
    })
    seed(useDisplay, { spanMode: 'x' })
    const xHtml = renderToStaticMarkup(<PanafallToolbar fps={baseFps} onZoom={() => {}} onZoomReset={() => {}} />)
    expect(xHtml).toContain('data-testid="wf-span-select"')
    expect(xHtml).toContain('2× (88.3 kHz)')
    expect(xHtml).toContain('64×')

    seed(useDisplay, { spanMode: 'khz' })
    const khzHtml = renderToStaticMarkup(<PanafallToolbar fps={baseFps} onZoom={() => {}} onZoomReset={() => {}} />)
    expect(khzHtml).toContain('Full (176.6 kHz)')
    expect(khzHtml).toContain('50 kHz')
    expect(khzHtml).toContain('3 kHz')
    expect(khzHtml).toContain('Enter kHz…')
    seed(useDisplay, { spanMode: 'x' })
    seed(useRadio, { server: null })
  })
})

describe('ATU Auto + TUNE button integration', () => {
  it('shows Auto toggle on HL2 IO board and ATU Auto / ATU… state on TUNE key', () => {
    seed(useRadio, {
      tune: false,
      txMine: false,
      server: {
        ioboard: { checked: true, present: true, control: true, fw: '2.11', inputs: 0, tuner: 0, fault: 0, rx_ant: 0, tx_ant: 0, atu: 'idle', atu_auto: true },
      } as unknown as ServerState,
    })
    const ioHtml = renderToStaticMarkup(<IOBoardSection />)
    expect(ioHtml).toContain('data-testid="io-atu-auto"')
    const keysIdle = renderToStaticMarkup(<TxKeys outOfBand={false} region={1} />)
    expect(keysIdle).toContain('ATU Auto')

    seed(useRadio, {
      server: {
        ioboard: { checked: true, present: true, control: true, fw: '2.11', inputs: 0, tuner: 0xee, fault: 0, rx_ant: 0, tx_ant: 0, atu: 'tuning', atu_auto: true },
      } as unknown as ServerState,
    })
    const keysTuning = renderToStaticMarkup(<TxKeys outOfBand={false} region={1} />)
    expect(keysTuning).toContain('ATU…')
    expect(keysTuning).toContain('data-on="true"')
    seed(useRadio, { server: null })
  })
})

describe('WYSIWYG Amplifier & ATU panel and Data Sources', () => {
  it('resolves built-in, MQTT custom_fields and Pico I2C register data sources', () => {
    const snap = {
      amp: {
        enabled: true,
        source: 'mqtt',
        connected: true,
        stale: false,
        last_updated_unix_ms: 1000,
        fwd_w: 540,
        ref_w: 18,
        swr: 2.65,
        temp_c: 52,
        voltage_v: 50.2,
        current_a: 19.1,
        band: '40m',
        state: 'OPERATE',
        fault_reason: null,
        custom_fields: [{ key: 'swr_atu', label: 'SWR ATU', value: 1.18, precision: 2, status: 'ok' }],
      } as AmpTelemetry,
      meters: { hl2_fwd_w: 4.2, hl2_rev_w: 0.1, hl2_swr: 1.35, hl2_temp_c: 39, hl2_pa_a: 0.9, s_dbm: -73, s_units: 'S9', adc_clip: false, tx_mic_db: 0, tx_lvlr_db: 0, tx_cfc_db: 0, tx_comp_db: 0, tx_comp_gr_db: 0, tx_alc_db: 0, tx_out_db: 0, tx_fifo_ms: 10, mox: true } as Meters,
      server: {
        ioboard: { checked: true, present: true, control: true, fw: '2.11', inputs: 0, tuner: 0, fault: 0, rx_ant: 1, tx_ant: 2, atu: 'done', atu_auto: true, registers: [0, 0, 0, 0, 0, 0, 0, 0x2a] },
      } as unknown as ServerState,
      interlock: '',
      mox: true,
    }

    const swrPa = resolveDataSource({ id: 's1', label: 'SWR PA', kind: 'builtin', target: 'amp.swr', precision: 2, warn_above: 1.8, crit_above: 2.5, alarm_when: 'crit' }, snap)
    expect(swrPa.text).toBe('2.65')
    expect(swrPa.status).toBe('crit')
    expect(swrPa.alarmActive).toBe(true)

    const swrAtu = resolveDataSource({ id: 's2', label: 'SWR ATU', kind: 'amp_custom', target: 'swr_atu', precision: 2 }, snap)
    expect(swrAtu.text).toBe('1.18')
    expect(swrAtu.status).toBe('ok')

    const pico7 = resolveDataSource({ id: 's3', label: 'Pico 7', kind: 'pico_reg', target: '7', precision: 0 }, snap)
    expect(pico7.numeric).toBe(0x2a)
  })

  it('renders all WYSIWYG widget types, edit handles, web crop view and Settings data-source editor', () => {
    const def = defaultAmpPanelConfig()
    seed(usePanelConfig, { panel: def, editMode: true })
    seed(useRadio, {
      interlock: 'PA HIGH SWR',
      amp: {
        enabled: true,
        source: 'mqtt',
        connected: true,
        stale: false,
        last_updated_unix_ms: 1000,
        fwd_w: 480,
        ref_w: 12,
        swr: 1.4,
        temp_c: 47,
        voltage_v: 49.8,
        current_a: 16.4,
        band: '20m',
        state: 'OPERATE',
        fault_reason: null,
        custom_fields: [{ key: 'atu_lc', label: 'C/L ATU', text: 'C42 L18', precision: 0, status: 'ok' }],
      } as AmpTelemetry,
    })

    const html = renderToStaticMarkup(<AmpTelemetryPanel />)
    expect(html).toContain('data-testid="wysiwyg-toolbar"')
    expect(html).toContain('data-testid="widget-alarms-w-alarms"')
    expect(html).toContain('data-testid="widget-big-w-pwr"')
    expect(html).toContain('480')
    expect(html).toContain('data-testid="widget-gauge-w-swr-gauge"')
    expect(html).toContain('data-testid="widget-spark-w-temp-spark"')
    expect(html).toContain('data-testid="widget-table-w-table"')
    expect(html).toContain('C42 L18')
    expect(html).toContain('data-testid="resize-handle-w-pwr"')

    // Switch panel to cropped web slice mode
    seed(usePanelConfig, {
      panel: {
        ...def,
        mode: 'web',
        web_view: { url: 'https://pa.local/meters', crop: true, page_w: 1200, page_h: 800, offset_x: 140, offset_y: 90, scale: 1.25 },
      },
      editMode: false,
    })
    const webHtml = renderToStaticMarkup(<AmpTelemetryPanel />)
    expect(webHtml).toContain('data-testid="panel-full-web"')
    expect(webHtml).toContain('https://pa.local/meters')
    expect(webHtml).toContain('translate(-140px, -90px)')

    const editorHtml = renderToStaticMarkup(<PanelSourcesEditor panel={def} onChange={() => {}} />)
    expect(editorHtml).toContain('data-testid="panel-sources-editor"')
    expect(editorHtml).toContain('+ SWR ATU')
    expect(editorHtml).toContain('+ ATU setting')

    seed(usePanelConfig, { panel: defaultAmpPanelConfig(), editMode: false })
    seed(useRadio, { amp: null, interlock: '' })
  })
})

describe('amp panel grid', () => {
  it('fits 2, 3, 4 or 6 widgets to a row', () => {
    expect(COL_SPANS.map(spanLabel)).toEqual(['1/6', '1/4', '1/3', '1/2', '2/3', '3/4', 'full'])
    expect(snapSpan(5)).toBe(4) // 5/12 snaps to 1/3 (nearest, first on a tie)
    expect(snapSpan(7)).toBe(6)
    expect(stepSpan(6, -1)).toBe(4)
    expect(stepSpan(4, 1)).toBe(6)
    expect(stepSpan(12, 1)).toBe(12)
    expect(stepSpan(2, -1)).toBe(2)
  })

  it('converts a layout saved in quarters to twelfths, once', () => {
    const old = { mode: 'widgets' as const, widgets: [{ id: 'a', type: 'big' as const, title: 'A', col_span: 1, row_span: 2 }, { id: 'b', type: 'table' as const, title: 'B', col_span: 4, row_span: 2 }] }
    const p = normalizeAmpPanelConfig(old as never)
    expect(p.grid_cols).toBe(12)
    expect(p.widgets.map((w) => w.col_span)).toEqual([3, 12])
    // normalizing again (every setPanel does) keeps it
    expect(normalizeAmpPanelConfig(p).widgets.map((w) => w.col_span)).toEqual([3, 12])
    // three to a row
    const three = { ...p, widgets: [1, 2, 3].map((i) => ({ id: `w${i}`, type: 'big' as const, title: '', col_span: 4, row_span: 2 })) }
    expect(normalizeAmpPanelConfig(three).widgets.reduce((a, w) => a + w.col_span, 0)).toBe(12)
  })

  it('sizes the big display number from the widget', () => {
    const html = renderToStaticMarkup(
      <BigDisplayWidget widget={{ id: 'x', type: 'big', title: 'PWR', col_span: 4, row_span: 2 }} val={{ id: 'p', label: 'PWR', numeric: 512, text: '512', unit: 'W', min: 0, max: 600, status: 'ok', alarmActive: false }} />,
    )
    expect(html).toContain('cqh')
    expect(html).toContain('container-type:size')
  })
})

describe('amp panel widgets as windows', () => {
  const W = (id: string, col: number, row: number, x?: number, y?: number): PanelWidget => ({ id, type: 'big', title: id, col_span: col, row_span: row, x, y })
  const noOverlap = (ws: { x: number; y: number; col_span: number; row_span: number }[]) =>
    ws.every((a, i) => ws.every((b, j) => i === j || a.x + a.col_span <= b.x || b.x + b.col_span <= a.x || a.y + a.row_span <= b.y || b.y + b.row_span <= a.y))

  it('places a layout saved without positions as the grid flowed it', () => {
    const p = normalizeAmpPanelConfig(defaultAmpPanelConfig())
    const at = p.widgets.map((w) => [w.x, w.y])
    // alarms (full, 1 row); power + SWR (halves); temperature + table; controls
    expect(at).toEqual([[0, 0], [0, 1], [6, 1], [0, 3], [6, 3], [0, 5]])
    expect(noOverlap(layoutWidgets(p.widgets))).toBe(true)
  })

  it('makes room for a dragged widget and closes the holes after the drop', () => {
    const ws = [W('a', 6, 2, 0, 0), W('b', 6, 2, 6, 0), W('c', 12, 1, 0, 2)]
    // b dragged onto a's place: a moves down out of its way
    const d = layoutWidgets(ws.map((w) => (w.id === 'b' ? { ...w, x: 0, y: 0 } : w)), { fixedId: 'b' })
    expect(d.find((w) => w.id === 'b')).toMatchObject({ x: 0, y: 0 })
    expect(d.find((w) => w.id === 'a')!.y).toBeGreaterThanOrEqual(2)
    expect(noOverlap(d)).toBe(true)
    // dropped: everything rises, no holes
    const c = layoutWidgets(d, { compact: true })
    expect(noOverlap(c)).toBe(true)
    expect(Math.max(...c.map((w) => w.y + w.row_span))).toBe(5) // b 2 + a 2 + c 1 rows
    expect(c.find((w) => w.id === 'a')).toMatchObject({ x: 0, y: 2 }) // a keeps its column, right under b
  })

  it('keeps any width when resized by the corner, and old quarter layouts snap', () => {
    const p = normalizeAmpPanelConfig({ mode: 'widgets', grid_cols: 12, widgets: [W('a', 5, 9)] } as never)
    expect(p.widgets[0]).toMatchObject({ col_span: 5, row_span: 8 })
    const old = normalizeAmpPanelConfig({ mode: 'widgets', widgets: [W('a', 1, 2)] } as never)
    expect(old.widgets[0].col_span).toBe(3)
  })
})

describe('the default panel', () => {
  it('has every widget placed (nothing piled up at the top left)', () => {
    const p = defaultAmpPanelConfig()
    expect(p.widgets.every((w) => w.x != null && w.y != null)).toBe(true)
    expect(new Set(p.widgets.map((w) => `${w.x},${w.y}`)).size).toBe(p.widgets.length)
  })
})

describe('chart + value: value size', () => {
  it('is automatic by default and scales by value_pct within limits', () => {
    expect(sparkValueSize(undefined)).toBe('clamp(1.5rem, min(26cqh, 13cqw), 4.5rem)')
    expect(sparkValueSize(150)).toBe('calc(clamp(1.5rem, min(26cqh, 13cqw), 4.5rem) * 1.5)')
    expect(sparkValueSize(5)).toContain('* 0.4')
    expect(sparkValueSize(1000)).toContain('* 3')
  })
  it('survives loading the layout', () => {
    const p = normalizeAmpPanelConfig({ mode: 'widgets', grid_cols: 12, widgets: [{ id: 's', type: 'spark', title: 'T', col_span: 4, row_span: 2, value_pct: 180 }] })
    expect(p.widgets[0].value_pct).toBe(180)
  })
})
