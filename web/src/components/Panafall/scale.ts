// SPDX-License-Identifier: GPL-2.0-or-later
// Frequency <-> pixel mapping for the panadapter / waterfall, the zoom /
// pan window (mirrors server/internal/dsp ClampView) and grid helpers.

/** A displayed frequency window. */
export interface FreqView {
  centerHz: number
  spanHz: number
}

export const MAX_ZOOM = 64

/** Clamps zoom to 1..MAX_ZOOM and keeps the window inside the usable band. */
export function clampSpectrum(fullSpanHz: number, zoom: number, panHz: number): { zoom: number; panHz: number } {
  const z = Number.isFinite(zoom) ? Math.min(MAX_ZOOM, Math.max(1, zoom)) : 1
  const maxOff = (fullSpanHz - fullSpanHz / z) / 2
  const p = Number.isFinite(panHz) ? Math.max(-maxOff, Math.min(maxOff, panHz)) : 0
  return { zoom: z, panHz: p }
}

/**
 * The window shown for an NCO frequency, usable span and zoom / pan
 * (pan = window centre minus NCO). Works the same with and without CTUN:
 * CTUN only decouples the VFO from the NCO, the window follows the NCO.
 */
export function viewFor(ncoHz: number, fullSpanHz: number, zoom: number, panHz: number): FreqView {
  const c = clampSpectrum(fullSpanHz, zoom, panHz)
  return { centerHz: ncoHz + c.panHz, spanHz: fullSpanHz / c.zoom }
}

export function freqToX(hz: number, v: FreqView, widthPx: number): number {
  return ((hz - v.centerHz) / v.spanHz + 0.5) * widthPx
}

export function xToFreq(x: number, v: FreqView, widthPx: number): number {
  return v.centerHz + (x / widthPx - 0.5) * v.spanHz
}

export function hzPerPx(v: FreqView, widthPx: number): number {
  return v.spanHz / widthPx
}

export function snapHz(hz: number, stepHz: number): number {
  return stepHz > 0 ? Math.round(hz / stepHz) * stepHz : Math.round(hz)
}

/**
 * New zoom / pan for a zoom step that keeps `cursorHz` under the cursor
 * (cursorFrac = cursor x / width).
 */
export function zoomAround(
  ncoHz: number,
  fullSpanHz: number,
  newZoom: number,
  cursorHz: number,
  cursorFrac: number,
): { zoom: number; panHz: number } {
  const z = clampSpectrum(fullSpanHz, newZoom, 0).zoom
  const span = fullSpanHz / z
  const center = cursorHz - (cursorFrac - 0.5) * span
  return clampSpectrum(fullSpanHz, z, center - ncoHz)
}

/** Grid step from the 1-2-5 series giving at least minPx between lines. */
export function gridStepHz(v: FreqView, widthPx: number, minPx = 90): number {
  const raw = (v.spanHz / widthPx) * minPx
  const p = 10 ** Math.floor(Math.log10(raw))
  for (const m of [1, 2, 5, 10]) if (m * p >= raw) return m * p
  return 10 * p
}

/** Grid line frequencies inside the view. */
export function gridLines(v: FreqView, step: number): number[] {
  const lo = v.centerHz - v.spanHz / 2
  const out: number[] = []
  for (let f = Math.ceil(lo / step) * step; f <= lo + v.spanHz; f += step) out.push(f)
  return out
}

/** "14.074" / "14.0745" / "7.100.250": precision follows the grid step. */
export function formatGridLabel(hz: number, step: number): string {
  const mhz = hz / 1e6
  const decimals = step >= 1e6 ? 0 : step >= 1e5 ? 1 : step >= 1e4 ? 2 : step >= 1e3 ? 3 : step >= 100 ? 4 : step >= 10 ? 5 : 6
  return mhz.toFixed(decimals)
}

/** 14.074.120 */
export function formatFreq(hz: number): string {
  const s = Math.round(hz).toString().padStart(7, '0')
  return `${s.slice(0, -6)}.${s.slice(-6, -3)}.${s.slice(-3)}`
}

/** dB grid step (5 / 10 / 20 dB) for a range and height. */
export function dbStep(rangeDb: number, heightPx: number, minPx = 28): number {
  for (const s of [5, 10, 20, 30]) if ((s / rangeDb) * heightPx >= minPx) return s
  return 40
}

export const ZOOM_PRESETS = [1, 1.5, 2, 3, 4, 6, 8, 12, 16, 24, 32, 48, 64] as const
const SPAN_KHZ_CANDIDATES = [350, 300, 250, 200, 175, 150, 120, 100, 80, 50, 40, 25, 20, 15, 10, 5, 3] as const

/** Converts a desired span in kHz into a clamped zoom factor for fullSpanHz. */
export function zoomForSpanKhz(fullSpanHz: number, khz: number): number {
  if (!(fullSpanHz > 0) || !(khz > 0)) return 1
  return clampSpectrum(fullSpanHz, fullSpanHz / (khz * 1000), 0).zoom
}

/** Visible span in kHz at the given zoom factor. */
export function spanKhzForZoom(fullSpanHz: number, zoom: number): number {
  if (!(fullSpanHz > 0)) return 0
  const z = clampSpectrum(fullSpanHz, zoom, 0).zoom
  return fullSpanHz / z / 1000
}

/** Standard kHz span choices available for the current usable radio span (widest first). */
export function spanKhzPresets(fullSpanHz: number): number[] {
  if (!(fullSpanHz > 0)) return [100, 50, 25, 10, 5]
  const fullKhz = Math.round((fullSpanHz / 1000) * 10) / 10
  const minKhz = fullSpanHz / MAX_ZOOM / 1000
  const out = [fullKhz]
  for (const c of SPAN_KHZ_CANDIDATES) {
    if (c < fullKhz - 1.5 && c >= minKhz - 0.05) out.push(c)
  }
  return out
}

/** Readable kHz span label (e.g. "176.6 kHz", "50 kHz", "3 kHz"). */
export function formatSpanKhz(khz: number): string {
  const r = Math.round(khz * 10) / 10
  return `${Number.isInteger(r) ? r.toFixed(0) : r.toFixed(1)} kHz`
}
