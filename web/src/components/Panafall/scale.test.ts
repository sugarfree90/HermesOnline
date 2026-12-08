// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import {
  MAX_ZOOM,
  clampSpectrum,
  formatFreq,
  formatGridLabel,
  formatSpanKhz,
  freqToX,
  gridLines,
  gridStepHz,
  snapHz,
  spanKhzForZoom,
  spanKhzPresets,
  viewFor,
  xToFreq,
  zoomAround,
  zoomForSpanKhz,
} from './scale.ts'
import { paletteLUT, PALETTES } from './palettes.ts'
import { resample, timeLabelInterval } from './draw.ts'

const FULL = 192000 * 0.92 // usable span at 192 kHz with 4% edge clip

describe('freqToX / xToFreq', () => {
  const cases = [
    { nco: 7_100_000, zoom: 1, pan: 0, w: 1024 },
    { nco: 14_074_000, zoom: 4, pan: 20_000, w: 1500 },
    { nco: 3_573_000, zoom: 20, pan: -60_000, w: 800 },
    { nco: 50_313_000, zoom: 32, pan: 80_000, w: 1920 },
  ]
  for (const c of cases) {
    it(`round-trips at ${c.nco} Hz zoom ${c.zoom} pan ${c.pan} (${c.w} px)`, () => {
      const v = viewFor(c.nco, FULL, c.zoom, c.pan)
      for (const x of [0, 1, c.w / 3, c.w / 2, c.w - 1, c.w]) {
        expect(freqToX(xToFreq(x, v, c.w), v, c.w)).toBeCloseTo(x, 6)
      }
      // window edges and centre
      expect(xToFreq(0, v, c.w)).toBeCloseTo(v.centerHz - v.spanHz / 2, 3)
      expect(xToFreq(c.w, v, c.w)).toBeCloseTo(v.centerHz + v.spanHz / 2, 3)
      expect(freqToX(v.centerHz, v, c.w)).toBeCloseTo(c.w / 2, 6)
      expect(v.spanHz).toBeCloseTo(FULL / Math.min(c.zoom, MAX_ZOOM), 6)
    })
  }

  it('zoom 1: NCO in the middle, 172.5 Hz/px on 1024 px', () => {
    const v = viewFor(7_100_000, FULL, 1, 0)
    expect(freqToX(7_100_000, v, 1024)).toBe(512)
    expect(xToFreq(513, v, 1024) - xToFreq(512, v, 1024)).toBeCloseTo(172.5, 6)
    expect(freqToX(7_100_000 + 24_000, v, 1024)).toBeCloseTo(651.1, 1) // matches the server analyzer test
  })

  it('CTUN: VFO away from the NCO is placed relative to the NCO window', () => {
    // NCO stays on 14.100 MHz, CTUN VFO at 14.130 MHz
    const nco = 14_100_000
    const vfo = 14_130_000
    const v1 = viewFor(nco, FULL, 1, 0)
    expect(freqToX(vfo, v1, 1000)).toBeCloseTo(500 + (30_000 / FULL) * 1000, 6)
    // zoom 4 with the window panned onto the VFO
    const v4 = viewFor(nco, FULL, 4, vfo - nco)
    expect(freqToX(vfo, v4, 1000)).toBeCloseTo(500, 6)
    expect(xToFreq(750, v4, 1000)).toBeCloseTo(vfo + FULL / 4 / 4, 6)
  })

  it('clamps zoom and keeps the window inside the band', () => {
    expect(clampSpectrum(FULL, 0.5, 1000)).toEqual({ zoom: 1, panHz: 0 })
    const c = clampSpectrum(FULL, 100, 1e9)
    expect(c.zoom).toBe(MAX_ZOOM)
    expect(c.panHz).toBeCloseTo((FULL - FULL / MAX_ZOOM) / 2, 6)
    const v = viewFor(7_000_000, FULL, 8, -1e9)
    expect(v.centerHz - v.spanHz / 2).toBeCloseTo(7_000_000 - FULL / 2, 3)
  })

  it('zoomAround keeps the frequency under the cursor fixed', () => {
    const nco = 7_100_000
    const before = viewFor(nco, FULL, 2, 10_000)
    const w = 1200
    const x = 900
    const f = xToFreq(x, before, w)
    const z = zoomAround(nco, FULL, 5, f, x / w)
    const after = viewFor(nco, FULL, z.zoom, z.panHz)
    expect(z.zoom).toBe(5)
    expect(freqToX(f, after, w)).toBeCloseTo(x, 6)
  })

  it('snaps to the tuning step', () => {
    expect(snapHz(14_074_049, 100)).toBe(14_074_000)
    expect(snapHz(14_074_051, 100)).toBe(14_074_100)
    expect(snapHz(7_100_249.7, 500)).toBe(7_100_000)
    expect(snapHz(7_100_250.3, 0)).toBe(7_100_250)
  })
})

describe('grid', () => {
  it('chooses 1-2-5 steps with enough spacing', () => {
    const v = viewFor(7_100_000, FULL, 1, 0)
    const step = gridStepHz(v, 1000, 90)
    expect([10_000, 20_000, 50_000]).toContain(step)
    expect((step / v.spanHz) * 1000).toBeGreaterThanOrEqual(90)
    const lines = gridLines(v, step)
    expect(lines.every((f) => f % step === 0)).toBe(true)
    expect(lines[0]).toBeGreaterThanOrEqual(v.centerHz - v.spanHz / 2)
  })
  it('formats labels', () => {
    expect(formatGridLabel(14_075_000, 5000)).toBe('14.075')
    expect(formatGridLabel(14_074_500, 500)).toBe('14.0745')
    expect(formatFreq(7_100_250)).toBe('7.100.250')
    expect(formatFreq(14_074_000)).toBe('14.074.000')
  })
})

describe('palettes and drawing helpers', () => {
  it('every palette is a 256-entry opaque LUT; Enhanced ends on Thetis purple', () => {
    for (const p of PALETTES) {
      const lut = paletteLUT(p)
      expect(lut.length).toBe(1024)
      for (let i = 3; i < 1024; i += 4) expect(lut[i]).toBe(255)
    }
    const e = paletteLUT('Enhanced')
    expect(Array.from(e.slice(0, 3))).toEqual([0, 0, 0])
    expect(Array.from(e.slice(1020, 1023))).toEqual([192, 124, 255])
  })

  it('resample maps bins into view columns with column max', () => {
    const dbm = new Float32Array(100).fill(-130)
    dbm[75] = -60
    const line = { dbm, centerHz: 1_000_000, spanHz: 10_000 }
    const out = resample(line, { centerHz: 1_000_000, spanHz: 10_000 }, 50, new Float32Array(50))
    expect(out[37]).toBe(-60)
    expect(out[10]).toBe(-130)
    // zoomed view: the peak lands mid-screen
    const z = resample(line, { centerHz: 1_002_550, spanHz: 2_000 }, 100, new Float32Array(100))
    expect(Math.max(...z)).toBe(-60)
    expect(z.indexOf(-60)).toBe(50)
  })

  it('UTC label interval adapts to the history on screen', () => {
    expect(timeLabelInterval(20)).toBe(5)
    expect(timeLabelInterval(100)).toBe(15)
    expect(timeLabelInterval(600)).toBe(30)
  })

  it('converts waterfall width between zoom (X) and kHz presets cleanly', () => {
    const presets = spanKhzPresets(FULL)
    expect(presets[0]).toBeCloseTo(176.6, 1)
    expect(presets).toContain(100)
    expect(presets).toContain(50)
    expect(presets).toContain(25)
    expect(presets).toContain(10)
    expect(presets).toContain(5)
    expect(presets).toContain(3)

    const z25 = zoomForSpanKhz(FULL, 25)
    expect(spanKhzForZoom(FULL, z25)).toBeCloseTo(25, 4)
    expect(zoomForSpanKhz(FULL, 999)).toBe(1)
    expect(zoomForSpanKhz(FULL, 0.5)).toBe(MAX_ZOOM)
    expect(formatSpanKhz(50)).toBe('50 kHz')
    expect(formatSpanKhz(176.64)).toBe('176.6 kHz')
  })
})
