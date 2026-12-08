// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { PeakHold } from './draw.ts'

const N = 1000
const SPAN = 100_000 // 100 Hz bins

/** −120 dBm with one −60 dBm signal at RF hz, in a frame around centre. */
function line(center: number, hz: number) {
  const dbm = new Float32Array(N).fill(-120)
  const i = Math.floor((hz - (center - SPAN / 2)) / (SPAN / N))
  if (i >= 0 && i < N) dbm[i] = -60
  return { dbm, centerHz: center, spanHz: SPAN }
}

/** RF of the strongest held bin. */
function peakHz(l: { dbm: Float32Array; centerHz: number; spanHz: number }): number {
  const i = l.dbm.indexOf(Math.max(...l.dbm))
  return l.centerHz - l.spanHz / 2 + (i + 0.5) * (l.spanHz / l.dbm.length)
}

describe('panadapter peak hold', () => {
  it('stays on the signal while the centre moves (dragging the waterfall)', () => {
    const p = new PeakHold()
    p.update(line(7_100_000, 7_101_000), 0, 1000, 30)
    // the signal keys off; the view moves 2.5 kHz in 25 steps: the held
    // peak goes with the tuning and stays at its RF
    let out = p.update(line(7_100_000, 0), 10, 1000, 30)
    for (let s = 1; s <= 25; s++) out = p.update(line(7_100_000 + s * 100, 0), 10 + s * 10, 1000, 30)
    expect(Math.abs(peakHz(out) - 7_101_050)).toBeLessThanOrEqual(100)
    expect(Math.max(...out.dbm)).toBe(-60)
  })

  it('keeps the sub-bin remainder of the centre', () => {
    const p = new PeakHold()
    p.update(line(7_100_000, 7_101_000), 0, 1000, 30)
    const out = p.update(line(7_100_030, 0), 10, 1000, 30)
    expect(out.centerHz).toBe(7_100_000) // 30 Hz is under half a bin: no shift
    expect(p.update(line(7_100_080, 0), 20, 1000, 30).centerHz).toBe(7_100_100)
  })

  it('moves but does not take smeared frames', () => {
    const p = new PeakHold()
    p.update(line(7_100_000, 0), 0, 1000, 30)
    const smear = { dbm: new Float32Array(N).fill(-50), centerHz: 7_100_500, spanHz: SPAN }
    const out = p.update(smear, 10, 1000, 30, false)
    expect(out.centerHz).toBe(7_100_500)
    // only the 5 bins that came in at the edge come from the frame
    expect(out.dbm.filter((v) => v === -50).length).toBe(5)
  })

  it('starts over on a new zoom or a jump past the window', () => {
    const p = new PeakHold()
    p.update(line(7_100_000, 7_101_000), 0, 1000, 30)
    expect(Math.max(...p.update(line(7_300_000, 0), 10, 1000, 30).dbm)).toBe(-120)
    p.update(line(7_100_000, 7_101_000), 20, 1000, 30)
    const z = { ...line(7_100_000, 0), spanHz: SPAN / 2 }
    expect(Math.max(...p.update(z, 30, 1000, 30).dbm)).toBe(-120)
  })
})
