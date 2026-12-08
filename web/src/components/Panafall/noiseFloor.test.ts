// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { NoiseFloorEstimator, autoWaterfallRange } from './noiseFloor.ts'

/** Deterministic pseudo-random noise, about +-2 dB around `floor`. */
function noise(n: number, floor: number, seed = 1): Float32Array {
  let x = seed
  const out = new Float32Array(n)
  for (let i = 0; i < n; i++) {
    x = (x * 1103515245 + 12345) & 0x7fffffff
    out[i] = floor + ((x / 0x7fffffff) * 4 - 2)
  }
  return out
}

function run(est: NoiseFloorEstimator, frames: (i: number) => Float32Array, count: number, t0 = 0): number {
  let v = Number.NaN
  for (let i = 0; i < count; i++) v = est.update(frames(i), t0 + i * 33)
  return v
}

describe('NoiseFloorEstimator', () => {
  it('converges to the noise floor', () => {
    const est = new NoiseFloorEstimator()
    const v = run(est, (i) => noise(1024, -130, i + 1), 300)
    expect(v).toBeGreaterThan(-132.5)
    expect(v).toBeLessThan(-128.5)
  })

  it('ignores a +40 dB carrier and strong signals', () => {
    const clean = new NoiseFloorEstimator()
    const busy = new NoiseFloorEstimator()
    const cleanV = run(clean, (i) => noise(1024, -130, i + 1), 300)
    const busyV = run(
      busy,
      (i) => {
        const f = noise(1024, -130, i + 1)
        for (let k = 500; k < 508; k++) f[k] = -90 // +40 dB carrier
        for (let k = 100; k < 250; k++) f[k] = -100 + (k % 7) // ~15% of the band: broad SSB / FT8 activity
        return f
      },
      300,
    )
    expect(Math.abs(busyV - cleanV)).toBeLessThan(1.5)
    expect(busyV).toBeLessThan(-127)
  })

  it('a strong peak cannot pull the estimate up even from a low start', () => {
    const est = new NoiseFloorEstimator()
    const v = run(
      est,
      (i) => {
        const f = noise(1024, -125, i + 7)
        f[512] = -85
        return f
      },
      200,
    )
    expect(v).toBeLessThan(-122)
    expect(v).toBeGreaterThan(-128)
  })

  it('fast attack follows a band change quickly, slow mode lags', () => {
    const est = new NoiseFloorEstimator()
    run(est, (i) => noise(1024, -130, i + 1), 200, 0)
    // 20 dB noisier band; without fast attack the display lags (2 s time constant)
    const slow = new NoiseFloorEstimator()
    run(slow, (i) => noise(1024, -130, i + 1), 200, 0)
    const t = 200 * 33
    const slowV = run(slow, (i) => noise(1024, -110, i + 1000), 10, t)
    est.triggerFastAttack(t)
    const fastV = run(est, (i) => noise(1024, -110, i + 1000), 10, t)
    expect(fastV).toBeGreaterThan(-113)
    expect(slowV).toBeLessThan(fastV - 3)
  })

  it('updateU8 matches dBm input', () => {
    const a = new NoiseFloorEstimator()
    const b = new NoiseFloorEstimator()
    const u8 = new Uint8Array(1024)
    for (let i = 0; i < 1024; i++) u8[i] = 30 + (i % 5)
    const dbm = Float32Array.from(u8, (v) => -145 + (v * 120) / 255)
    expect(a.updateU8(u8, -145, -25, 0)).toBeCloseTo(b.update(dbm, 0), 4)
  })
})

describe('autoWaterfallRange', () => {
  it('places the black level below the floor', () => {
    expect(autoWaterfallRange(-130, 6, 60)).toEqual({ lowDb: -136, highDb: -76 })
  })
})

describe('NoiseFloorEstimator after a pause (TX)', () => {
  it('does not jump to a one-frame dip after the freeze', () => {
    const nf = new NoiseFloorEstimator()
    const flat = (db: number) => new Float32Array(1024).fill(db)
    let t = 0
    for (let i = 0; i < 200; i++) nf.update(flat(-120), (t += 33))
    expect(nf.value).toBeCloseTo(-120, 0)
    t += 3000 // transmitting: no updates
    nf.update(flat(-140), t) // first frame after TX is 20 dB low (T/R relay)
    expect(nf.value).toBeGreaterThan(-122)
  })
})
