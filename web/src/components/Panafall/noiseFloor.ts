// SPDX-License-Identifier: GPL-2.0-or-later
// Noise-floor estimator and waterfall Auto-AGC, after the approach of
// Thetis display.cs processNoiseFloor(): average, in the linear power
// domain, only the bins lying below (current estimate + 2 dB), so carriers
// and strong SSB / FT8 signals never lift the floor; blend 50/50 with the
// previous estimate; if too few bins qualify the estimate creeps upwards
// (1 dB per frame, 3 dB in fast attack). The displayed value follows the
// estimate through a first-order lag of `attackMs`, bypassed in fast
// attack (band / LNA change, centre jump > 50 kHz).

export interface NoiseFloorOptions {
  /** Share of bins (in 1/20ths, Thetis "NF sensitivity") that must qualify. */
  sensitivity?: number
  /** Time constant of the displayed floor (ms). */
  attackMs?: number
  /** How long fast attack stays on (ms). */
  fastAttackMs?: number
  /** Bins this far below / above the estimate qualify (dB). */
  marginDb?: number
}

const pow10 = (db: number) => 10 ** (db / 10)

export class NoiseFloorEstimator {
  private o: Required<NoiseFloorOptions>
  /** Raw estimate (Thetis fftBinAverage). */
  estimate = Number.NaN
  /** Smoothed value for display / AGC (Thetis lerpAverage). */
  value = Number.NaN
  fastAttack = true
  private fastUntil = 0
  private lastMs = 0

  constructor(o: NoiseFloorOptions = {}) {
    this.o = { sensitivity: 3, attackMs: 2000, fastAttackMs: 1000, marginDb: 2, ...o }
  }

  /** Forces fast attack (band / LNA / large retune). */
  triggerFastAttack(nowMs: number): void {
    this.fastAttack = true
    this.fastUntil = nowMs + this.o.fastAttackMs
  }

  /** Feeds one spectrum in dBm per bin. Returns the smoothed floor. */
  update(dbm: ArrayLike<number>, nowMs: number): number {
    const n = dbm.length
    if (n === 0) return this.value
    if (Number.isNaN(this.estimate)) {
      // first frame: start from the lower quartile instead of creeping up from -200
      const sorted = Array.from(dbm).sort((a, b) => a - b)
      this.estimate = sorted[Math.floor(n / 4)]
      this.value = this.estimate
      this.triggerFastAttack(nowMs)
    }
    const limit = this.estimate + this.o.marginDb
    let sum = 0
    let count = 0
    for (let i = 0; i < n; i++) {
      const v = dbm[i]
      if (v < limit) {
        sum += pow10(v)
        count++
      }
    }
    const need = Math.floor(n * (this.o.sensitivity / 20))
    if (count >= need && count > 0) {
      const lin = (sum / count + pow10(this.estimate)) * 0.5
      this.estimate = 10 * Math.log10(lin + 1e-60)
    } else {
      this.estimate += this.fastAttack ? 3 : 1
    }
    this.estimate = Math.max(-200, Math.min(200, this.estimate))

    // capped: after a pause (TX freeze, hidden tab) the first frame must not
    // jump the displayed floor straight to a one-frame estimate
    const dt = this.lastMs > 0 ? Math.min(100, Math.max(1, nowMs - this.lastMs)) : 33
    this.lastMs = nowMs
    if (this.fastAttack) {
      this.value = this.estimate
      if (nowMs >= this.fastUntil) this.fastAttack = false
    } else {
      const frames = Math.max(1, this.o.attackMs / dt)
      this.value -= (this.value - this.estimate) / frames
    }
    return this.value
  }

  /** Marks time as passing without a measurement (TX hold). */
  touch(nowMs: number): void {
    this.lastMs = nowMs
  }

  /** Same as update() for a quantised frame (u8 between minDb and maxDb). */
  updateU8(u8: Uint8Array, minDb: number, maxDb: number, nowMs: number, scratch?: Float32Array): number {
    const out = scratch && scratch.length === u8.length ? scratch : new Float32Array(u8.length)
    const k = (maxDb - minDb) / 255
    for (let i = 0; i < u8.length; i++) out[i] = minDb + u8[i] * k
    return this.update(out, nowMs)
  }
}

export interface WaterfallRange {
  lowDb: number
  highDb: number
}

/**
 * Waterfall Auto-AGC: the black level sits `offsetDb` below the noise
 * floor and the top `rangeDb` above that.
 */
export function autoWaterfallRange(noiseFloorDbm: number, offsetDb: number, rangeDb: number): WaterfallRange {
  const lowDb = noiseFloorDbm - offsetDb
  return { lowDb, highDb: lowDb + rangeDb }
}
