// SPDX-License-Identifier: GPL-2.0-or-later
// Canvas 2D drawing of the panadapter (with bottom IARU bandplan + frequency
// ruler) and of the waterfall overlay (markers, UTC time stamps, crosshair).
// All coordinates in device pixels.

import { SEGMENT_COLOR, segmentAtFreq, segmentsInView } from './bandplan.ts'
import { dbStep, formatFreq, formatGridLabel, freqToX, gridLines, gridStepHz, xToFreq, type FreqView } from './scale.ts'

export const AXIS_CSS_PX = 46
/** Dedicated bottom bar on panadapter: IARU bandplan strip (10 px) + frequency ticks/labels (16 px). */
export const RULER_CSS_PX = 26

export interface Marks {
  vfoA: number
  vfoB: number
  split: boolean
  ctun: boolean
  /** RX passband around the RX VFO (signed baseband Hz). */
  rxLow: number
  rxHigh: number
  /** TX passband around the TX VFO (signed baseband Hz). */
  txLow: number
  txHigh: number
  mox: boolean
  notches: { FreqHz: number; WidthHz: number; Active: boolean }[]
  /** RX2 passband around VFO B (signed baseband Hz) while RX2 is on. */
  rx2?: { low: number; high: number } | null
  /** RIT offset of the RX passband from VFO A (Hz, 0 = off). */
  rit?: number
  /** XIT offset of the TX passband from the TX VFO (Hz, 0 = off). */
  xit?: number
}

export interface SpectrumLine {
  /** dBm per bin. */
  dbm: Float32Array
  centerHz: number
  spanHz: number
}

export interface Cursor {
  x: number // device px inside the area
  y: number
  region: 'pan' | 'wf'
}

const C = {
  bg: '#060a13',
  rulerBg: '#0b1120',
  rulerBorder: 'rgba(148,163,184,0.28)',
  grid: 'rgba(148,163,184,0.13)',
  label: 'rgba(203,213,225,0.85)',
  axisBg: 'rgba(15,23,42,0.85)',
  line: '#7dd3fc',
  fillTop: 'rgba(56,189,248,0.38)',
  fillBottom: 'rgba(56,189,248,0.02)',
  peak: 'rgba(251,191,36,0.65)',
  nf: 'rgba(52,211,153,0.7)',
  rx: 'rgba(56,189,248,0.16)',
  rxEdge: 'rgba(125,211,252,0.55)',
  tx: 'rgba(244,63,94,0.16)',
  txEdge: 'rgba(251,113,133,0.75)',
  vfoA: '#facc15',
  vfoB: '#fb923c',
  rx2: 'rgba(251,146,60,0.13)',
  rx2Edge: 'rgba(251,146,60,0.65)',
  notch: 'rgba(244,63,94,0.30)',
  cross: 'rgba(241,245,249,0.45)',
}

/** Column-max resampling of a spectrum into the view (device columns). */
export function resample(line: SpectrumLine, view: FreqView, width: number, out: Float32Array): Float32Array {
  out.fill(Number.NEGATIVE_INFINITY)
  const n = line.dbm.length
  const binHz = line.spanHz / n
  const lo = line.centerHz - line.spanHz / 2
  for (let i = 0; i < n; i++) {
    const x = Math.floor(freqToX(lo + (i + 0.5) * binHz, view, width))
    if (x < 0 || x >= width) continue
    const v = line.dbm[i]
    if (v > out[x]) out[x] = v
  }
  return out
}

export interface PanDrawArgs {
  ctx: CanvasRenderingContext2D
  w: number
  h: number
  dpr: number
  view: FreqView
  lowDb: number
  highDb: number
  region: number
  fillGrad?: CanvasGradient | null
  line: SpectrumLine | null
  peak: SpectrumLine | null
  noiseFloor: number | null
  marks: Marks
  cursor: Cursor | null
  cursorDbm: number | null
  cols: Float32Array
  peakCols: Float32Array
}

function passband(ctx: CanvasRenderingContext2D, view: FreqView, w: number, h: number, f0: number, lo: number, hi: number, fill: string, edge: string) {
  const x0 = freqToX(f0 + lo, view, w)
  const x1 = freqToX(f0 + hi, view, w)
  if (x1 < 0 || x0 > w) return
  ctx.fillStyle = fill
  ctx.fillRect(x0, 0, x1 - x0, h)
  ctx.strokeStyle = edge
  ctx.lineWidth = 1
  ctx.beginPath()
  ctx.moveTo(Math.round(x0) + 0.5, 0)
  ctx.lineTo(Math.round(x0) + 0.5, h)
  ctx.moveTo(Math.round(x1) + 0.5, 0)
  ctx.lineTo(Math.round(x1) + 0.5, h)
  ctx.stroke()
}

function vline(ctx: CanvasRenderingContext2D, x: number, h: number, color: string, width: number, dash: number[] = []) {
  ctx.strokeStyle = color
  ctx.lineWidth = width
  ctx.setLineDash(dash)
  ctx.beginPath()
  ctx.moveTo(Math.round(x) + 0.5, 0)
  ctx.lineTo(Math.round(x) + 0.5, h)
  ctx.stroke()
  ctx.setLineDash([])
}

/** Markers shared by the panadapter and the waterfall overlay. */
function drawMarks(ctx: CanvasRenderingContext2D, view: FreqView, w: number, h: number, dpr: number, m: Marks, full: boolean) {
  for (const n of m.notches) {
    const x0 = freqToX(n.FreqHz - n.WidthHz / 2, view, w)
    const x1 = freqToX(n.FreqHz + n.WidthHz / 2, view, w)
    ctx.fillStyle = n.Active ? C.notch : 'rgba(148,163,184,0.2)'
    ctx.fillRect(x0, 0, Math.max(x1 - x0, dpr), h)
  }
  const rit = m.rit ?? 0
  const xit = m.xit ?? 0
  const txHz = (m.split ? m.vfoB : m.vfoA) + xit
  const txEdge = full ? C.txEdge : 'rgba(251,113,133,0.35)'
  const rxEdge = full ? C.rxEdge : 'rgba(125,211,252,0.3)'
  if (m.mox || m.split || xit !== 0) {
    passband(ctx, view, w, h, txHz, m.txLow, m.txHigh, full ? C.tx : 'rgba(244,63,94,0.06)', txEdge)
  }
  passband(ctx, view, w, h, m.vfoA + rit, m.rxLow, m.rxHigh, full ? C.rx : 'rgba(56,189,248,0.05)', rxEdge)
  if (m.rx2) {
    passband(ctx, view, w, h, m.vfoB, m.rx2.low, m.rx2.high, full ? C.rx2 : 'rgba(251,146,60,0.05)', full ? C.rx2Edge : 'rgba(251,146,60,0.3)')
  }
  if (m.split || m.rx2) vline(ctx, freqToX(m.vfoB, view, w), h, C.vfoB, dpr, m.rx2 && !m.split ? [] : [4 * dpr, 3 * dpr])
  // RIT / XIT: dotted lines where RX1 listens and where TX goes, the dial line stays
  if (rit !== 0) vline(ctx, freqToX(m.vfoA + rit, view, w), h, rxEdge, dpr, [2 * dpr, 2 * dpr])
  if (xit !== 0) vline(ctx, freqToX(txHz, view, w), h, txEdge, dpr, [2 * dpr, 2 * dpr])
  vline(ctx, freqToX(m.vfoA, view, w), h, full ? C.vfoA : 'rgba(250,204,21,0.5)', dpr)
}

export function drawPanadapter(a: PanDrawArgs): void {
  const { ctx, w, h, dpr, view, lowDb, highDb, marks } = a
  const rulerH = Math.min(h - 1, Math.round(RULER_CSS_PX * dpr))
  const plotH = Math.max(1, h - rulerH)
  const ax = AXIS_CSS_PX * dpr
  const range = Math.max(1, highDb - lowDb)
  const yOf = (db: number) => ((highDb - db) / range) * plotH
  ctx.fillStyle = C.bg
  ctx.fillRect(0, 0, w, h)

  // grid
  ctx.font = `${11 * dpr}px ui-monospace, Consolas, monospace`
  ctx.textBaseline = 'middle'
  const dstep = dbStep(range, plotH / dpr)
  ctx.strokeStyle = C.grid
  ctx.lineWidth = 1
  ctx.beginPath()
  for (let db = Math.ceil(lowDb / dstep) * dstep; db <= highDb; db += dstep) {
    const y = Math.round(yOf(db)) + 0.5
    ctx.moveTo(0, y)
    ctx.lineTo(w, y)
  }
  const fstep = gridStepHz(view, w / dpr)
  const flines = gridLines(view, fstep)
  for (const f of flines) {
    const x = Math.round(freqToX(f, view, w)) + 0.5
    ctx.moveTo(x, 0)
    ctx.lineTo(x, plotH)
  }
  ctx.stroke()

  drawMarks(ctx, view, w, plotH, dpr, marks, true)

  // spectrum
  if (a.line) {
    const cols = resample(a.line, view, w, a.cols)
    let grad = a.fillGrad
    if (!grad) {
      grad = ctx.createLinearGradient(0, 0, 0, plotH)
      grad.addColorStop(0, C.fillTop)
      grad.addColorStop(1, C.fillBottom)
    }
    ctx.beginPath()
    let first = -1
    let lastX = 0
    for (let x = 0; x < w; x++) {
      const v = cols[x]
      if (v === Number.NEGATIVE_INFINITY) continue
      const y = Math.min(plotH, Math.max(0, yOf(v)))
      if (first < 0) {
        first = x
        ctx.moveTo(x, y)
      } else ctx.lineTo(x, y)
      lastX = x
    }
    if (first >= 0) {
      ctx.strokeStyle = C.line
      ctx.lineWidth = Math.max(1, dpr)
      ctx.stroke()
      ctx.lineTo(lastX, plotH)
      ctx.lineTo(first, plotH)
      ctx.closePath()
      ctx.fillStyle = grad
      ctx.fill()
    }
  }
  if (a.peak) {
    const cols = resample(a.peak, view, w, a.peakCols)
    ctx.beginPath()
    let started = false
    for (let x = 0; x < w; x++) {
      const v = cols[x]
      if (v === Number.NEGATIVE_INFINITY) continue
      const y = Math.min(plotH, Math.max(0, yOf(v)))
      if (!started) {
        ctx.moveTo(x, y)
        started = true
      } else ctx.lineTo(x, y)
    }
    ctx.strokeStyle = C.peak
    ctx.lineWidth = dpr
    ctx.stroke()
  }
  if (a.noiseFloor != null && Number.isFinite(a.noiseFloor)) {
    const y = Math.round(yOf(a.noiseFloor)) + 0.5
    ctx.strokeStyle = C.nf
    ctx.setLineDash([6 * dpr, 4 * dpr])
    ctx.lineWidth = dpr
    ctx.beginPath()
    ctx.moveTo(ax, y)
    ctx.lineTo(w, y)
    ctx.stroke()
    ctx.setLineDash([])
    ctx.fillStyle = C.nf
    ctx.textAlign = 'right'
    ctx.fillText(`NF ${a.noiseFloor.toFixed(1)}`, w - 4 * dpr, Math.max(10 * dpr, y - 8 * dpr))
  }

  // bottom ruler: IARU bandplan bar + frequency scale
  const bpH = Math.round(10 * dpr)
  ctx.fillStyle = C.rulerBg
  ctx.fillRect(0, plotH, w, rulerH)
  ctx.strokeStyle = C.rulerBorder
  ctx.lineWidth = 1
  ctx.beginPath()
  ctx.moveTo(0, plotH + 0.5)
  ctx.lineTo(w, plotH + 0.5)
  ctx.stroke()

  const viewLo = view.centerHz - view.spanHz / 2
  const viewHi = view.centerHz + view.spanHz / 2
  const segs = segmentsInView(a.region, viewLo, viewHi)
  ctx.font = `bold ${8.5 * dpr}px ui-monospace, Consolas, monospace`
  ctx.textBaseline = 'middle'
  ctx.textAlign = 'center'
  for (const s of segs) {
    const x0 = Math.max(ax, freqToX(s.lo, view, w))
    const x1 = Math.min(w, freqToX(s.hi, view, w))
    const sw = x1 - x0
    if (sw < 1) continue
    ctx.fillStyle = SEGMENT_COLOR[s.mode]
    ctx.globalAlpha = 0.82
    ctx.fillRect(x0, plotH + dpr, sw, bpH - 2 * dpr)
    ctx.globalAlpha = 1
    if (sw >= 32 * dpr) {
      ctx.fillStyle = '#020617'
      ctx.fillText(s.label, x0 + sw * 0.5, plotH + bpH * 0.5)
    }
  }

  // frequency ticks & labels below bandplan strip
  const freqY = plotH + bpH + (rulerH - bpH) * 0.5
  ctx.font = `${10.5 * dpr}px ui-monospace, Consolas, monospace`
  ctx.fillStyle = C.label
  ctx.textAlign = 'center'
  ctx.textBaseline = 'middle'
  for (const f of flines) {
    const x = freqToX(f, view, w)
    if (x < ax + 18 * dpr || x > w - 24 * dpr) continue
    ctx.strokeStyle = C.rulerBorder
    ctx.beginPath()
    ctx.moveTo(Math.round(x) + 0.5, plotH + bpH)
    ctx.lineTo(Math.round(x) + 0.5, plotH + bpH + 3 * dpr)
    ctx.stroke()
    ctx.fillText(formatGridLabel(f, fstep), x, freqY + dpr)
  }

  // dB axis (left)
  ctx.font = `${11 * dpr}px ui-monospace, Consolas, monospace`
  ctx.fillStyle = C.axisBg
  ctx.fillRect(0, 0, ax, h)
  ctx.fillStyle = C.label
  ctx.textAlign = 'right'
  ctx.textBaseline = 'middle'
  for (let db = Math.ceil(lowDb / dstep) * dstep; db <= highDb; db += dstep) {
    const y = yOf(db)
    if (y < 8 * dpr || y > plotH - 6 * dpr) continue
    ctx.fillText(String(db), ax - 5 * dpr, y)
  }
  ctx.font = `${9.5 * dpr}px ui-monospace, Consolas, monospace`
  ctx.fillStyle = 'rgba(148,163,184,0.8)'
  ctx.textAlign = 'center'
  ctx.fillText(`IARU R${a.region === 2 ? 2 : a.region === 3 ? 3 : 1}`, ax * 0.5, plotH + bpH * 0.5)

  if (a.cursor) {
    const yDb = a.cursor.region === 'pan' && a.cursor.y <= plotH ? lowDb + ((plotH - a.cursor.y) / plotH) * range : null
    drawCross(ctx, w, plotH, dpr, view, a.cursor, yDb, a.cursorDbm, a.region)
  }
}

function drawCross(
  ctx: CanvasRenderingContext2D,
  w: number,
  h: number,
  dpr: number,
  view: FreqView,
  c: Cursor,
  yDb: number | null,
  sigDbm: number | null,
  region: number,
) {
  ctx.strokeStyle = C.cross
  ctx.lineWidth = 1
  ctx.setLineDash([3 * dpr, 3 * dpr])
  ctx.beginPath()
  ctx.moveTo(Math.round(c.x) + 0.5, 0)
  ctx.lineTo(Math.round(c.x) + 0.5, h)
  if (yDb != null) {
    ctx.moveTo(0, Math.round(c.y) + 0.5)
    ctx.lineTo(w, Math.round(c.y) + 0.5)
  }
  ctx.stroke()
  ctx.setLineDash([])
  const f = xToFreq(c.x, view, w)
  const parts = [formatFreq(f)]
  if (yDb != null) parts.push(`${yDb.toFixed(1)} dBm`)
  if (sigDbm != null && Number.isFinite(sigDbm)) parts.push(`sig ${sigDbm.toFixed(1)}`)
  const seg = segmentAtFreq(region, f)
  parts.push(seg ? seg.label : 'Out of band')
  const text = parts.join('  ')
  ctx.font = `${12 * dpr}px ui-monospace, Consolas, monospace`
  const tw = ctx.measureText(text).width + 10 * dpr
  const ty = yDb != null ? Math.max(14 * dpr, c.y - 14 * dpr) : 24 * dpr
  const tx = Math.min(Math.max(c.x + 10 * dpr, AXIS_CSS_PX * dpr), w - tw - 2 * dpr)
  ctx.fillStyle = 'rgba(2,6,23,0.85)'
  ctx.fillRect(tx, ty - 9 * dpr, tw, 18 * dpr)
  ctx.fillStyle = '#f1f5f9'
  ctx.textAlign = 'left'
  ctx.textBaseline = 'middle'
  ctx.fillText(text, tx + 5 * dpr, ty)
}

export interface OverlayArgs {
  ctx: CanvasRenderingContext2D
  w: number
  h: number
  dpr: number
  view: FreqView
  marks: Marks
  cursor: Cursor | null
  /** Time (ms since epoch) of the waterfall row `age` rows back (NaN if empty). */
  timeOfAge: (age: number) => number
  rows: number
}

// Per-second LRU cache for UTC labels to avoid allocating Date objects 20x per frame.
const utcCache = new Map<number, string>()
function utcSec(sec: number): string {
  const hit = utcCache.get(sec)
  if (hit) return hit
  const d = new Date(sec * 1000)
  const p = (n: number) => (n < 10 ? `0${n}` : String(n))
  const s = `${p(d.getUTCHours())}:${p(d.getUTCMinutes())}:${p(d.getUTCSeconds())}`
  if (utcCache.size > 256) utcCache.clear()
  utcCache.set(sec, s)
  return s
}

/** Adaptive label interval: 5 / 15 / 30 s depending on the history shown. */
export function timeLabelInterval(secondsOnScreen: number): number {
  return secondsOnScreen <= 45 ? 5 : secondsOnScreen <= 150 ? 15 : 30
}

export function drawWaterfallOverlay(a: OverlayArgs): void {
  const { ctx, w, h, dpr, view, marks } = a
  ctx.clearRect(0, 0, w, h)
  drawMarks(ctx, view, w, h, dpr, { ...marks, notches: [] }, false)

  // UTC time stamps on the right edge
  const t0 = a.timeOfAge(0)
  const probe = Math.min(60, a.rows - 1)
  const tp = a.timeOfAge(probe)
  if (Number.isFinite(t0) && Number.isFinite(tp) && t0 > tp) {
    const msPerRow = (t0 - tp) / probe
    const interval = timeLabelInterval((msPerRow * a.rows) / 1000) * 1000
    ctx.font = `${10 * dpr}px ui-monospace, Consolas, monospace`
    ctx.textAlign = 'right'
    ctx.textBaseline = 'middle'
    const tw = ctx.measureText('00:00:00').width
    let prevK = Math.floor(t0 / interval)
    let lastY = Number.NEGATIVE_INFINITY
    for (let age = 1; age < a.rows; age++) {
      const t = a.timeOfAge(age)
      if (!Number.isFinite(t)) break
      const k = Math.floor(t / interval)
      if (k !== prevK) {
        const y = age // one row per device pixel
        if (y - lastY >= 16 * dpr && y > 8 * dpr && y < h - 6 * dpr) {
          ctx.strokeStyle = 'rgba(226,232,240,0.55)'
          ctx.lineWidth = 1
          ctx.beginPath()
          ctx.moveTo(w - 8 * dpr, y + 0.5)
          ctx.lineTo(w, y + 0.5)
          ctx.stroke()
          const label = utcSec(Math.floor((prevK * interval) / 1000))
          ctx.fillStyle = 'rgba(2,6,23,0.65)'
          ctx.fillRect(w - tw - 16 * dpr, y - 7 * dpr, tw + 6 * dpr, 14 * dpr)
          ctx.fillStyle = 'rgba(226,232,240,0.9)'
          ctx.fillText(label, w - 12 * dpr, y)
          lastY = y
        }
        prevK = k
      }
    }
  }
  if (a.cursor) {
    ctx.strokeStyle = C.cross
    ctx.setLineDash([3 * dpr, 3 * dpr])
    ctx.beginPath()
    ctx.moveTo(Math.round(a.cursor.x) + 0.5, 0)
    ctx.lineTo(Math.round(a.cursor.x) + 0.5, h)
    ctx.stroke()
    ctx.setLineDash([])
  }
}

/** Peak-hold envelope, aligned to RF: when the centre moves (tuning, dragging
 *  the waterfall) the held peaks move with it by whole bins, so they stay on
 *  their signals instead of starting over with every frame. A new zoom or a
 *  jump past the window starts it over. A frame taken while the tuning moved
 *  (smeared: the server sends no waterfall row with it) only moves the trace,
 *  (take = false): its smear would otherwise be held as a wide band. */
export class PeakHold {
  values = new Float32Array(0)
  private times = new Float64Array(0)
  private center = Number.NaN // RF of the held bins (within half a bin of the frame's)
  private span = Number.NaN
  private last = 0

  update(line: SpectrumLine, now: number, holdMs: number, decayDbS: number, take = true): SpectrumLine {
    const n = line.dbm.length
    const binHz = line.spanHz / Math.max(1, n)
    const k = Math.round((line.centerHz - this.center) / binHz)
    if (n !== this.values.length || line.spanHz !== this.span || !Number.isFinite(k) || Math.abs(k) >= n) {
      this.values = Float32Array.from(line.dbm)
      this.times = new Float64Array(n).fill(now)
      this.center = line.centerHz
      this.span = line.spanHz
      this.last = now
      return { dbm: this.values, centerHz: this.center, spanHz: line.spanHz }
    }
    if (k !== 0) {
      // the frame's bin i is the held bin i + k: shift, the bins coming in
      // at the edge start from the frame
      const v = new Float32Array(n)
      const t = new Float64Array(n)
      for (let i = 0; i < n; i++) {
        const j = i + k
        if (j >= 0 && j < n) {
          v[i] = this.values[j]
          t[i] = this.times[j]
        } else {
          v[i] = line.dbm[i]
          t[i] = now
        }
      }
      this.values = v
      this.times = t
      this.center += k * binHz
    }
    if (!take) return { dbm: this.values, centerHz: this.center, spanHz: line.spanHz }
    const dt = Math.max(0, now - this.last) / 1000
    this.last = now
    for (let i = 0; i < n; i++) {
      const v = line.dbm[i]
      if (v >= this.values[i]) {
        this.values[i] = v
        this.times[i] = now
      } else if (now - this.times[i] > holdMs) {
        this.values[i] = Math.max(v, this.values[i] - decayDbS * dt)
      }
    }
    return { dbm: this.values, centerHz: this.center, spanHz: line.spanHz }
  }
}
