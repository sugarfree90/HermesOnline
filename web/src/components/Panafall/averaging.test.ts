// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import type { SpectrumFrame } from '../../net/spectrum.ts'
import { RowCombiner, TraceAverager, emaAlpha } from './averaging.ts'

const frame = (wf: number[], over: Partial<SpectrumFrame> = {}): SpectrumFrame => ({
  seq: 0,
  centerHz: 7_150_000,
  spanHz: 192_000,
  noiseFloorDbm: -120,
  minDb: -150,
  maxDb: 0,
  width: wf.length,
  flags: 3,
  tx: false,
  isIF: false,
  pan: null,
  wf: Uint8Array.from(wf),
  ...over,
})

const px = (r: { frame: SpectrumFrame } | null) => Array.from(r!.frame.wf!)

describe('waterfall speed', () => {
  it('passes every frame through untouched at full speed', () => {
    const c = new RowCombiner()
    const f = frame([1, 2, 3])
    const row = c.add(f, 10)
    expect(row?.frame).toBe(f)
    expect(row?.timeMs).toBe(10)
  })

  it('builds one row from N frames, by peak or by mean', () => {
    const c = new RowCombiner()
    c.configure(3, 'peak')
    expect(c.add(frame([10, 200, 0]), 1)).toBeNull()
    expect(c.add(frame([40, 100, 3]), 2)).toBeNull()
    const row = c.add(frame([20, 0, 6]), 3)
    expect(px(row)).toEqual([40, 200, 6])
    expect(row!.timeMs).toBe(3) // the newest frame's time labels the row
    c.configure(3, 'mean')
    c.add(frame([10, 200, 0]), 4)
    c.add(frame([40, 100, 3]), 5)
    expect(px(c.add(frame([20, 0, 6]), 6))).toEqual([23, 100, 3])
  })

  it('closes a row early on a retune or at TX, never mixing two frequencies', () => {
    const c = new RowCombiner()
    c.configure(4, 'peak')
    c.add(frame([5, 5]), 1)
    c.add(frame([9, 1]), 2)
    const early = c.add(frame([100, 100], { centerHz: 7_151_000 }), 3)
    expect(px(early)).toEqual([9, 5])
    expect(early!.frame.centerHz).toBe(7_150_000)
    c.add(frame([0, 0], { centerHz: 7_151_000 }), 4)
    const atTx = c.add(frame([1, 1], { centerHz: 7_151_000, tx: true }), 5)
    expect(px(atTx)).toEqual([100, 100])
    expect(atTx!.frame.centerHz).toBe(7_151_000)
    expect(atTx!.frame.tx).toBe(false)
  })

  it('drops a partly built row when the speed changes', () => {
    const c = new RowCombiner()
    c.configure(2, 'peak')
    c.add(frame([200]), 1)
    c.configure(3, 'peak')
    expect(c.framesPerRow).toBe(3)
    expect(c.add(frame([1]), 2)).toBeNull()
    expect(c.add(frame([2]), 3)).toBeNull()
    expect(px(c.add(frame([3]), 4))).toEqual([3])
  })

  it('ignores frames without waterfall data and bounds the speed', () => {
    const c = new RowCombiner()
    expect(c.add(frame([1], { wf: null }), 1)).toBeNull()
    c.configure(99, 'mean')
    expect(c.framesPerRow).toBe(16)
    c.configure(0, 'mean')
    expect(c.framesPerRow).toBe(1)
  })
})

describe('panadapter averaging', () => {
  it('weights a new trace by the time constant', () => {
    expect(emaAlpha(33, 0)).toBe(1)
    expect(emaAlpha(0, 250)).toBe(1)
    expect(emaAlpha(100, 100)).toBeCloseTo(1 - Math.exp(-1))
  })

  it('smooths in dB and restarts on a retune, at TX and after a gap', () => {
    const a = new TraceAverager()
    const x = (v: number) => Float32Array.from([v, v])
    const raw = x(-100)
    expect(a.update(raw, 7e6, 192e3, false, 1000, 0)).toBe(raw) // off: the raw trace itself
    expect(Array.from(a.update(x(-100), 7e6, 192e3, false, 1000, 250))).toEqual([-100, -100])
    expect(a.update(x(-80), 7e6, 192e3, false, 1250, 250)[0]).toBeCloseTo(-100 + 20 * (1 - Math.exp(-1)), 3)
    expect(a.update(x(-60), 7.001e6, 192e3, false, 1280, 250)[0]).toBe(-60) // retune
    expect(a.update(x(-20), 7.001e6, 192e3, true, 1310, 250)[0]).toBe(-20) // RX -> TX
    expect(a.update(x(-90), 7.001e6, 192e3, true, 9000, 250)[0]).toBe(-90) // stale
  })
})
