// SPDX-License-Identifier: GPL-2.0-or-later
// HL2 EP4 bandscope helpers (T10C): frame decoding and the 0..38.4 MHz axis.

export interface WidebandFrameMsg {
  bin_hz: number
  min_dbm: number
  max_dbm: number
  /** uint8 levels, base64 */
  bins: string
}

export interface WidebandView {
  binHz: number
  minDbm: number
  maxDbm: number
  bins: Uint8Array
}

export function decodeWideband(m: WidebandFrameMsg): WidebandView {
  const raw = atob(m.bins)
  const bins = new Uint8Array(raw.length)
  for (let i = 0; i < raw.length; i++) bins[i] = raw.charCodeAt(i)
  return { binHz: m.bin_hz, minDbm: m.min_dbm, maxDbm: m.max_dbm, bins }
}

export function binDbm(v: WidebandView, i: number): number {
  return v.minDbm + (v.bins[i] * (v.maxDbm - v.minDbm)) / 255
}

/** Visible range: DC .. 30 MHz covers HF (the HL2 LPFs end there). */
export const WB_MAX_HZ = 30_000_000

export function hzToX(hz: number, width: number, maxHz = WB_MAX_HZ): number {
  return (hz / maxHz) * width
}

export function xToHz(x: number, width: number, maxHz = WB_MAX_HZ): number {
  return Math.min(maxHz, Math.max(0, (x / width) * maxHz))
}

/** Click-to-tune target: rounded to 1 kHz, kept above 100 kHz. */
export function tuneTarget(x: number, width: number): number {
  return Math.max(100_000, Math.round(xToHz(x, width) / 1000) * 1000)
}

/** Tune target and imperative pub/sub bus so wideband never triggers React/Zustand renders. */
export type WidebandListener = (v: WidebandView | null) => void

export class WidebandBus {
  private listeners = new Set<WidebandListener>()
  last: WidebandView | null = null

  subscribe(fn: WidebandListener): () => void {
    this.listeners.add(fn)
    return () => this.listeners.delete(fn)
  }

  publish(v: WidebandView): void {
    this.last = v
    for (const fn of this.listeners) fn(v)
  }

  clear(): void {
    this.last = null
    for (const fn of this.listeners) fn(null)
  }
}

export const widebandBus = new WidebandBus()

/** IARU region 1 HF amateur allocations (Hz) for the band shading. */
export const HAM_BANDS: { name: string; lo: number; hi: number }[] = [
  { name: '160', lo: 1_810_000, hi: 2_000_000 },
  { name: '80', lo: 3_500_000, hi: 3_800_000 },
  { name: '60', lo: 5_351_500, hi: 5_366_500 },
  { name: '40', lo: 7_000_000, hi: 7_200_000 },
  { name: '30', lo: 10_100_000, hi: 10_150_000 },
  { name: '20', lo: 14_000_000, hi: 14_350_000 },
  { name: '17', lo: 18_068_000, hi: 18_168_000 },
  { name: '15', lo: 21_000_000, hi: 21_450_000 },
  { name: '12', lo: 24_890_000, hi: 24_990_000 },
  { name: '10', lo: 28_000_000, hi: 29_700_000 },
]
