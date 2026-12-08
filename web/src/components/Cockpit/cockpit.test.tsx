// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import type { AmpTelemetry } from '../../api/types.ts'
import { AmpTelemetryView, formatCustom } from './AmpTelemetryPanel.tsx'
import { hotkeyAction } from './hotkeys.ts'
import { inBandplan, segmentAtFreq } from '../Panafall/bandplan.ts'
import {
  activeFilterPreset,
  compressionPatch,
  digitClickDir,
  filterPresets,
  formatStateMap,
  jsonLeafPaths,
  parseFreqInput,
  parseStateMap,
  sUnits,
  stepDigit,
  swrLevel,
  vfoDigits,
} from './logic.ts'

describe('VFO digits', () => {
  it('splits a frequency into place digits', () => {
    expect(vfoDigits(7_074_000)).toEqual([0, 7, 0, 7, 4, 0, 0, 0])
    expect(vfoDigits(14_200_123)).toEqual([1, 4, 2, 0, 0, 1, 2, 3])
  })
  it('steps a digit with carry and borrow', () => {
    expect(stepDigit(7_099_900, 100, 1)).toBe(7_100_000) // carry across 3 places
    expect(stepDigit(7_100_000, 1_000, -1)).toBe(7_099_000) // borrow
    expect(stepDigit(14_074_000, 1_000_000, 1)).toBe(15_074_000)
    expect(stepDigit(20_000, 100_000, -1)).toBe(10_000) // clamped low
    expect(stepDigit(59_999_000, 10_000_000, 1)).toBe(60_000_000) // clamped high
  })
  it('upper half of a digit steps up, lower half down', () => {
    expect(digitClickDir(3, 40)).toBe(1)
    expect(digitClickDir(30, 40)).toBe(-1)
  })
  it('parses typed frequencies', () => {
    expect(parseFreqInput('14.074')).toBe(14_074_000)
    expect(parseFreqInput('7,1')).toBe(7_100_000)
    expect(parseFreqInput('3573k')).toBe(3_573_000)
    expect(parseFreqInput('7100000')).toBe(7_100_000)
    expect(parseFreqInput('abc')).toBeNull()
    expect(parseFreqInput('900')).toBe(900_000) // bare 100..99999 = kHz
    expect(parseFreqInput('5')).toBe(5_000_000)
    expect(parseFreqInput('99m')).toBeNull() // above 60 MHz
  })
})

describe('filters and meters', () => {
  it('mirrors sideband presets for LSB up to 5 kHz', () => {
    const usb = filterPresets('USB')
    const lsb = filterPresets('LSB')
    expect(usb).toHaveLength(6)
    expect(usb[1]).toMatchObject({ low: 100, high: 2500 })
    expect(usb[5]).toMatchObject({ label: '5k', low: 100, high: 5100 })
    expect(lsb[1]).toMatchObject({ low: -2500, high: -100 })
    expect(lsb[5]).toMatchObject({ label: '5k', low: -5100, high: -100 })
    expect(activeFilterPreset(usb, 100, 2500)).toBe(1)
    expect(activeFilterPreset(usb, 150, 2500)).toBe(-1)
  })
  it('centres CW presets on the pitch', () => {
    const cw = filterPresets('CWU', 700)
    expect(cw[2]).toMatchObject({ low: 450, high: 950 })
  })
  it('S units and SWR colours', () => {
    expect(sUnits(-200)).toBe('—')
    expect(sUnits(-130)).toBe('S0')
    expect(sUnits(-85.5)).toBe('S7')
    expect(sUnits(-73)).toBe('S9')
    expect(sUnits(-72.6)).toBe('S9')
    expect(sUnits(-72)).toBe('S9+1')
    expect(sUnits(-79)).toBe('S8')
    expect(sUnits(-53)).toBe('S9+20')
    expect(swrLevel(1.2)).toBe('ok')
    expect(swrLevel(1.8)).toBe('warn')
    expect(swrLevel(2.6)).toBe('crit')
  })
  it('IARU bandplan allocations across Regions 1/2/3', () => {
    expect(inBandplan(1, 7_150_000)).toBe(true)
    expect(inBandplan(1, 7_250_000)).toBe(false)
    expect(inBandplan(2, 7_250_000)).toBe(true)
    expect(inBandplan(3, 7_250_000)).toBe(false)
    expect(inBandplan(1, 3_850_000)).toBe(false)
    expect(inBandplan(2, 3_850_000)).toBe(true)
    expect(inBandplan(3, 3_850_000)).toBe(true)
    expect(segmentAtFreq(1, 14_025_000)?.mode).toBe('CW')
    expect(segmentAtFreq(1, 14_250_000)?.label).toBe('20m SSB')
  })
  it('compression knob', () => {
    expect(compressionPatch(0)).toEqual({ Compressor: false, CESSB: false })
    expect(compressionPatch(12.4)).toEqual({ Compressor: true, CompressorDb: 12, CESSB: true })
    expect(compressionPatch(99)).toMatchObject({ CompressorDb: 20 })
  })
})

describe('hotkeys', () => {
  const input = { tagName: 'INPUT', type: 'text' }
  it('Escape always drops TX, even while typing', () => {
    expect(hotkeyAction({ key: 'Escape' }, 'down', 'hold')).toEqual({ kind: 'tx-off' })
    expect(hotkeyAction({ key: 'Escape', target: input }, 'down', 'hold')).toEqual({ kind: 'tx-off' })
    expect(hotkeyAction({ key: 'Escape', target: { tagName: 'TEXTAREA' } }, 'down', 'toggle')).toEqual({ kind: 'tx-off' })
    expect(hotkeyAction({ key: 'Escape' }, 'up', 'hold')).toBeNull()
  })
  it('space is hold-to-talk or toggle', () => {
    expect(hotkeyAction({ key: ' ', code: 'Space' }, 'down', 'hold')).toEqual({ kind: 'ptt', on: true })
    expect(hotkeyAction({ key: ' ', code: 'Space' }, 'up', 'hold')).toEqual({ kind: 'ptt', on: false })
    expect(hotkeyAction({ key: ' ', code: 'Space', repeat: true }, 'down', 'hold')).toBeNull()
    expect(hotkeyAction({ key: ' ', code: 'Space' }, 'down', 'toggle')).toEqual({ kind: 'ptt-toggle' })
    expect(hotkeyAction({ key: ' ', code: 'Space' }, 'up', 'toggle')).toBeNull()
  })
  it('other shortcuts are ignored in text fields', () => {
    expect(hotkeyAction({ key: ' ', code: 'Space', target: input }, 'down', 'hold')).toBeNull()
    expect(hotkeyAction({ key: 'm', target: input }, 'down', 'hold')).toBeNull()
    expect(hotkeyAction({ key: 'm' }, 'down', 'hold')).toEqual({ kind: 'mute-toggle' })
    expect(hotkeyAction({ key: 'ArrowUp' }, 'down', 'hold')).toEqual({ kind: 'vfo-step', dir: 1 })
    expect(hotkeyAction({ key: '3' }, 'down', 'hold')).toEqual({ kind: 'filter', index: 2 })
    expect(hotkeyAction({ key: '6' }, 'down', 'hold')).toEqual({ kind: 'filter', index: 5 })
    expect(hotkeyAction({ key: '3', ctrlKey: true }, 'down', 'hold')).toBeNull()
    // range sliders keep the shortcuts (only text inputs block them)
    expect(hotkeyAction({ key: 'm', target: { tagName: 'INPUT', type: 'range' } }, 'down', 'hold')).toEqual({ kind: 'mute-toggle' })
  })
})

describe('amplifier mapping helpers', () => {
  it('lists leaf paths in the server mapper syntax', () => {
    const leaves = jsonLeafPaths({ power: { fwd: 512, ref: 4.1 }, pa: { temps: [{ c: 41 }, { c: 44 }] }, ok: true, x: null })
    expect(leaves.map((l) => l.path)).toEqual(['power.fwd', 'power.ref', 'pa.temps[0].c', 'pa.temps[1].c', 'ok', 'x'])
    expect(jsonLeafPaths([{ v: 1 }, { v: 2 }]).map((l) => l.path)).toEqual(['[0].v', '[1].v'])
  })
  it('state map text round-trips', () => {
    const m = parseStateMap('1=operate\n 0 = STANDBY\nbad line\n=x\nerr=Fault')
    expect(m).toEqual({ '1': 'OPERATE', '0': 'STANDBY', err: 'FAULT' })
    expect(parseStateMap(formatStateMap(m))).toEqual(m)
  })
})

function amp(p: Partial<AmpTelemetry>): AmpTelemetry {
  return {
    enabled: true,
    connected: true,
    stale: false,
    last_updated_unix_ms: 0,
    source: 'http_push',
    status: 'ok',
    fwd_w: 500,
    ref_w: 5,
    swr: 1.2,
    temp_c: 48,
    voltage_v: 50.1,
    current_a: 18.2,
    band: '20m',
    state: 'OPERATE',
    fault_reason: null,
    field_status: { temp_c: 'warn' },
    custom_fields: null,
    ...p,
  }
}

describe('AmpTelemetryView', () => {
  it('renders custom fields with warn / crit colours', () => {
    const html = renderToStaticMarkup(
      <AmpTelemetryView
        interlock=""
        amp={amp({
          custom_fields: [
            { key: 'fan', label: 'Fan', unit: 'rpm', precision: 0, value: 2400, status: 'ok' },
            { key: 'drain', label: 'Drain I', unit: 'A', precision: 1, value: 22.37, warn_above: 20, crit_above: 25, status: 'warn' },
            { key: 'sink', label: 'Heatsink', unit: '°C', precision: 0, value: 71, crit_above: 65, status: 'crit' },
            { key: 'mode', label: 'Mode', precision: 0, text: 'AUTO', status: 'ok' },
            { key: 'gone', label: 'Missing', precision: 0, status: 'missing' },
          ],
        })}
      />,
    )
    const cell = (key: string) => {
      const m = new RegExp(`data-testid="custom-${key}" data-status="(\\w+)">.*?class="font-mono text-sm ([\\w-]+)">([^<]*)<`).exec(html)
      return m ? { status: m[1], cls: m[2], text: m[3] } : null
    }
    expect(cell('fan')).toEqual({ status: 'ok', cls: 'text-emerald-300', text: '2400 rpm' })
    expect(cell('drain')).toEqual({ status: 'warn', cls: 'text-amber-300', text: '22.4 A' })
    expect(cell('sink')).toEqual({ status: 'crit', cls: 'text-rose-400', text: '71 °C' })
    expect(cell('mode')?.text).toBe('AUTO')
    expect(cell('gone')).toEqual({ status: 'missing', cls: 'text-slate-500', text: '—' })
    // standard tile with a server field status
    expect(html).toMatch(/data-testid="amp-temp" data-status="warn"/)
    expect(html).toContain('OPERATE')
  })
  it('shows interlock, stale and disabled states', () => {
    const banner = renderToStaticMarkup(<AmpTelemetryView interlock="amp FAULT: high SWR" amp={amp({ stale: true, state: 'FAULT', fault_reason: 'high SWR' })} />)
    expect(banner).toContain('data-testid="interlock-banner"')
    expect(banner).toContain('amp FAULT: high SWR')
    expect(banner).toContain('data-testid="amp-stale"')
    const off = renderToStaticMarkup(<AmpTelemetryView interlock="" amp={null} />)
    expect(off).toContain('data-testid="amp-disabled"')
    expect(off).not.toContain('interlock-banner')
  })
  it('formats custom values', () => {
    expect(formatCustom({ key: 'a', label: '', precision: 2, value: 1.005, unit: 'V', status: 'ok' })).toMatch(/^1\.0\d V$/)
    expect(formatCustom({ key: 'a', label: '', precision: 0, status: 'missing' })).toBe('—')
  })
})
