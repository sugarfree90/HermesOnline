// SPDX-License-Identifier: GPL-2.0-or-later
// Operator choices on top of the server's analyzer averaging: a slower
// waterfall (one row from every N frames, by peak or by mean) and a slower
// panadapter trace (exponential averaging in dB). The noise floor and the
// peak hold keep reading the raw frames.

import type { SpectrumFrame } from '../../net/spectrum.ts'

export interface Row {
  frame: SpectrumFrame
  timeMs: number
}

const MAX_FRAMES_PER_ROW = 16

/** Frames that may share one waterfall row (same tuning, scale and RX / TX). */
function sameRow(a: SpectrumFrame, b: SpectrumFrame): boolean {
  return a.width === b.width && a.centerHz === b.centerHz && a.spanHz === b.spanHz && a.minDb === b.minDb && a.maxDb === b.maxDb && a.tx === b.tx
}

/**
 * Builds one waterfall row from every N frames. A frame that does not belong
 * with the ones collected (retune, new span or scale, RX ↔ TX) closes the row
 * early, so a row never mixes two frequencies.
 */
export class RowCombiner {
  private n = 1
  private mode: 'peak' | 'mean' = 'peak'
  private sum = new Uint16Array(0)
  private peak = new Uint8Array(0)
  private count = 0
  private last: SpectrumFrame | null = null
  private lastTime = 0

  get framesPerRow(): number {
    return this.n
  }

  /** Sets frames per row and how they combine; a row being built is dropped on change. */
  configure(framesPerRow: number, mode: 'peak' | 'mean'): void {
    const n = Math.max(1, Math.min(MAX_FRAMES_PER_ROW, Math.round(framesPerRow) || 1))
    if (n === this.n && mode === this.mode) return
    this.n = n
    this.mode = mode
    this.count = 0
    this.last = null
  }

  /** Adds a frame; returns a finished row, or null while a row is being built. */
  add(f: SpectrumFrame, timeMs: number): Row | null {
    if (!f.wf) return null
    if (this.n === 1) return { frame: f, timeMs }
    let out: Row | null = null
    if (this.count > 0 && this.last && !sameRow(this.last, f)) out = this.flush()
    const w = f.width
    const wf = f.wf
    if (this.count === 0) {
      if (this.sum.length !== w) {
        this.sum = new Uint16Array(w)
        this.peak = new Uint8Array(w)
      }
      for (let i = 0; i < w; i++) {
        this.sum[i] = wf[i]
        this.peak[i] = wf[i]
      }
    } else {
      for (let i = 0; i < w; i++) {
        const v = wf[i]
        this.sum[i] += v
        if (v > this.peak[i]) this.peak[i] = v
      }
    }
    this.count++
    this.last = f
    this.lastTime = timeMs
    if (this.count >= this.n) out = this.flush()
    return out
  }

  private flush(): Row {
    const f = this.last!
    const w = f.width
    const row = new Uint8Array(w)
    if (this.mode === 'mean') {
      const c = this.count
      for (let i = 0; i < w; i++) row[i] = Math.round(this.sum[i] / c)
    } else {
      row.set(this.peak.subarray(0, w))
    }
    this.count = 0
    this.last = null
    return { frame: { ...f, wf: row }, timeMs: this.lastTime }
  }
}

/** Weight of a new sample in an exponential average after dtMs (1 = no averaging). */
export function emaAlpha(dtMs: number, tauMs: number): number {
  if (!(tauMs > 0) || !(dtMs > 0)) return 1
  return 1 - Math.exp(-dtMs / tauMs)
}

/** A gap this long (ms) restarts the average instead of blending in old data. */
const STALE_MS = 2000

/**
 * Panadapter trace averaging in dB (Thetis' "log recursive"). It restarts on
 * a retune, a new span and RX ↔ TX, so the trace never drags between
 * frequencies.
 */
export class TraceAverager {
  private avg = new Float32Array(0)
  private centerHz = Number.NaN
  private spanHz = Number.NaN
  private tx = false
  private lastMs = 0

  /** The averaged trace (the input itself when averaging is off). */
  update(dbm: Float32Array, centerHz: number, spanHz: number, tx: boolean, nowMs: number, tauMs: number): Float32Array {
    if (!(tauMs > 0)) {
      this.centerHz = Number.NaN
      return dbm
    }
    const restart =
      this.avg.length !== dbm.length || centerHz !== this.centerHz || spanHz !== this.spanHz || tx !== this.tx || !(nowMs - this.lastMs < STALE_MS)
    if (restart) {
      if (this.avg.length !== dbm.length) this.avg = new Float32Array(dbm.length)
      this.avg.set(dbm)
    } else {
      const a = emaAlpha(nowMs - this.lastMs, tauMs)
      const avg = this.avg
      for (let i = 0; i < dbm.length; i++) avg[i] += a * (dbm[i] - avg[i])
    }
    this.centerHz = centerHz
    this.spanHz = spanHz
    this.tx = tx
    this.lastMs = nowMs
    return this.avg
  }
}
