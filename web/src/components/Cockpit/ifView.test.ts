// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { carrierShift, clickTuneHz, foldPeak, nearestPeakHz, newPeak, roundFilter } from './ifView.ts'

const N = 512
const SPAN = 12000 // ±6 kHz
const BIN = SPAN / N

/** A flat −120 dBm frame with one bin at −60 (a Hz from the carrier). */
function frame(a: number): Float32Array {
  const f = new Float32Array(N).fill(-120)
  f[Math.floor((a + SPAN / 2) / BIN)] = -60
  return f
}

const peakAt = (db: Float32Array) => db.indexOf(Math.max(...db))
const hzOf = (i: number) => -SPAN / 2 + (i + 0.5) * BIN

describe('IF view bookkeeping (RF order in every mode)', () => {
  it('moves a picture with the tuning', () => {
    // tuned 1 kHz up, a signal seen at +1500 Hz now sits at +500 Hz
    expect(1500 + carrierShift(7_100_000, 7_101_000)).toBe(500)
    // an LSB station 1500 Hz below the carrier: further left when tuned up
    expect(-1500 + carrierShift(7_100_000, 7_101_000)).toBe(-2500)
  })

  it('keeps the peak trace on the signal when the carrier moves', () => {
    const now = 1000
    let p = newPeak(frame(1500), 7_100_000, SPAN, now)
    // retuned 1 kHz up: the station now shows at +500 Hz; the old peak goes with it
    const f2 = new Float32Array(N).fill(-120)
    p = foldPeak(p, f2, 7_101_000, SPAN, now + 50, 1000, 1, true)
    const i = peakAt(p.db)
    expect(Math.abs(hzOf(i) + carrierShift(p.carrierHz, 7_101_000) - 500)).toBeLessThan(BIN)
    expect(p.db[i]).toBe(-60) // held, not started over
    // the residual below one bin stays in carrierHz
    expect(Math.abs(p.carrierHz - 7_101_000)).toBeLessThan(BIN / 2 + 1e-6)
  })

  it('starts over on a jump past the window or a new span', () => {
    const p = newPeak(frame(0), 7_100_000, SPAN, 0)
    expect(foldPeak(p, frame(0), 7_120_000, SPAN, 10, 1000, 1).carrierHz).toBe(7_120_000)
    expect(foldPeak(p, frame(0), 7_100_000, 2 * SPAN, 10, 1000, 1).spanHz).toBe(2 * SPAN)
  })

  it('does not take TX frames as peaks but still follows the tuning', () => {
    const p = newPeak(frame(1000), 7_100_000, SPAN, 0)
    const tx = new Float32Array(N).fill(-10)
    const q = foldPeak(p, tx, 7_100_000, SPAN, 10, 1000, 1, false)
    expect(Math.max(...q.db)).toBe(-60)
  })

  it('snaps a click onto the nearest strong bin', () => {
    const f = frame(700)
    expect(Math.abs(nearestPeakHz(f, SPAN / 2, 700 + 2 * BIN, 4) - 700)).toBeLessThan(BIN)
    expect(nearestPeakHz(f, SPAN / 2, 3000, 4)).not.toBeCloseTo(700, 0)
    // plain noise (no bin 6 dB over the rest): the click stays put
    const noise = new Float32Array(N).fill(-120)
    noise[Math.floor((3000 + 2 * BIN + SPAN / 2) / BIN)] = -117
    expect(nearestPeakHz(noise, SPAN / 2, 3000, 4)).toBe(3000)
  })

  it('tunes VFO A to a click: the carrier there, or in CW the passband centre', () => {
    // USB: a click at +1500 Hz puts the carrier there
    expect(clickTuneHz('USB', 7_100_000, 1500, { lo: 100, hi: 2900 })).toBe(7_101_500)
    // LSB: the passband is left of the carrier; a click at −1500 Hz is 1500 Hz below
    expect(clickTuneHz('LSB', 7_100_000, -1500, { lo: -2900, hi: -100 })).toBe(7_098_500)
    // CWU, passband 350…850 Hz: a station clicked at +1200 Hz lands at 600 Hz
    expect(clickTuneHz('CWU', 7_030_000, 1200, { lo: 350, hi: 850 })).toBe(7_030_600)
    // CWL, passband −850…−350 Hz: a station at −1200 Hz lands at −600 Hz
    expect(clickTuneHz('CWL', 7_030_000, -1200, { lo: -850, hi: -350 })).toBe(7_029_400)
  })

  it('rounds a dragged filter to 10 Hz, edges in either order', () => {
    expect(roundFilter(-2894, -104)).toEqual({ low: -2890, high: -100 })
    expect(roundFilter(2900, 98)).toEqual({ low: 100, high: 2900 })
  })
})
