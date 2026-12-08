// SPDX-License-Identifier: GPL-2.0-or-later
// Playout buffer for spectrum / waterfall frames.
//
// Frames come over an unordered, unreliable DataChannel through VPN / WAN,
// so they arrive in clumps (two in one animation frame, then a 70 ms gap).
// Drawing each one as it lands makes the waterfall jerk. The pacer holds a
// small, adaptive backlog (sized from the measured arrival jitter) and
// releases frames on a steady clock at the measured frame interval, nudging
// the clock a little faster or slower to keep the backlog at its target, the
// way an audio jitter buffer does. Added latency is usually 1-3 frames.

export interface PacerStats {
  intervalMs: number
  jitterMs: number
  target: number
  depth: number
  underruns: number
}

export class FramePacer<T> {
  private q: T[] = []
  private lastArrival = -1
  private interval = 33.3 // EWMA of the arrival interval (ms)
  private jitter = 0 // EWMA of |dt - interval| (ms)
  private clock = -1 // when the next frame is due (ms); -1 = (re)buffering
  underruns = 0
  readonly maxDepth: number

  constructor(maxDepth = 24) {
    this.maxDepth = maxDepth
  }

  /** Frames the pacer aims to hold back. */
  get target(): number {
    return Math.min(8, Math.max(1, Math.ceil((2.5 * this.jitter) / this.interval)))
  }

  get depth(): number {
    return this.q.length
  }

  stats(): PacerStats {
    return { intervalMs: this.interval, jitterMs: this.jitter, target: this.target, depth: this.q.length, underruns: this.underruns }
  }

  push(item: T, now: number): void {
    if (this.lastArrival >= 0) {
      const dt = now - this.lastArrival
      if (dt < 1000) {
        // interval tracks slowly (the server rate is steady), jitter faster
        this.interval += 0.02 * (Math.min(Math.max(dt, 8), 250) - this.interval)
        this.jitter += 0.08 * (Math.abs(dt - this.interval) - this.jitter)
      }
    }
    this.lastArrival = now
    this.q.push(item)
    if (this.q.length > this.maxDepth) this.q.splice(0, this.q.length - this.maxDepth)
  }

  /** Frames to show in the animation frame at `now` (usually 0 or 1). */
  take(now: number): T[] {
    const out: T[] = []
    if (this.q.length === 0) {
      if (this.clock >= 0 && now - this.clock > this.interval) {
        this.clock = -1 // ran dry: rebuffer
        this.underruns++
      }
      return out
    }
    if (this.clock < 0) {
      // start once the backlog reaches the target, or when the oldest frame
      // has waited as long as the target would take to fill anyway
      if (this.q.length < this.target && now - this.lastArrival < this.interval * this.target) return out
      this.clock = now
    }
    // far behind (tab was hidden, long stall): catch up at once, keeping
    // only the target backlog
    if (now - this.clock > 1000) {
      out.push(...this.q.splice(0, Math.max(0, this.q.length - this.target)))
      this.clock = now
    }
    while (this.q.length > 0 && now >= this.clock) {
      out.push(this.q.shift()!)
      const excess = this.q.length - this.target
      const k = excess > 1 ? 0.85 : excess < -1 ? 1.1 : 1
      this.clock += this.interval * k
    }
    return out
  }

  reset(): void {
    this.q = []
    this.clock = -1
  }

  /** Everything still queued, oldest first; the pacer then rebuffers. */
  drain(): T[] {
    const out = this.q
    this.q = []
    this.clock = -1
    return out
  }
}
