// SPDX-License-Identifier: GPL-2.0-or-later
// Frequency bookkeeping of the IF spectrum. Its axis is RF Hz relative to the
// RX carrier in every mode (as the server sends it): an LSB passband lies left
// of the carrier, as on the panafall. Every frame and the peak-hold trace
// carry the RF carrier they were taken at, so a retune shifts them on screen
// at once instead of starting the picture over.

import type { ModeName } from '../../api/types.ts'

/** Where (Hz from the view carrier) a point at offset a of a picture taken at
 *  carrier `from` sits in a view around carrier `view`: a + this. */
export function carrierShift(from: number, view: number): number {
  return from - view
}

/** Peak-hold trace aligned to an RF carrier. */
export interface PeakTrace {
  db: Float32Array
  at: Float64Array // when each bin last rose (ms)
  carrierHz: number
  spanHz: number
}

export function newPeak(dbm: Float32Array, carrierHz: number, spanHz: number, now: number): PeakTrace {
  return { db: Float32Array.from(dbm), at: new Float64Array(dbm.length).fill(now), carrierHz, spanHz }
}

/** Fold a frame (dBm per bin, taken at carrierHz) into the trace: the trace
 *  first moves by whole bins to the frame's carrier (bins coming in from the
 *  edge start from the frame), then holds rises and lets old peaks fall. A
 *  new span or a jump past the window starts it over. */
export function foldPeak(
  p: PeakTrace | null,
  dbm: Float32Array,
  carrierHz: number,
  spanHz: number,
  now: number,
  holdMs: number,
  fallDb: number,
  update = true,
): PeakTrace {
  const n = dbm.length
  if (!p || p.db.length !== n || p.spanHz !== spanHz) return newPeak(dbm, carrierHz, spanHz, now)
  const binHz = spanHz / n
  const k = Math.round((carrierHz - p.carrierHz) / binHz)
  if (Math.abs(k) >= n) return newPeak(dbm, carrierHz, spanHz, now)
  if (k !== 0) {
    const db = new Float32Array(n)
    const at = new Float64Array(n)
    for (let i = 0; i < n; i++) {
      const j = i + k
      if (j >= 0 && j < n) {
        db[i] = p.db[j]
        at[i] = p.at[j]
      } else {
        db[i] = dbm[i]
        at[i] = now
      }
    }
    p = { db, at, carrierHz: p.carrierHz + k * binHz, spanHz }
  }
  if (!update) return p
  for (let i = 0; i < n; i++) {
    if (dbm[i] >= p.db[i]) {
      p.db[i] = dbm[i]
      p.at[i] = now
    } else if (now - p.at[i] > holdMs) {
      p.db[i] = Math.max(dbm[i], p.db[i] - fallDb)
    }
  }
  return p
}

/** The strongest bin within ±radius bins of offset a (bin centres span
 *  ±halfHz), as Hz: a click lands on the signal, not next to it. Only a bin
 *  standing minRiseDb over the window's median counts; in plain noise the
 *  click stays where it was. */
export function nearestPeakHz(dbm: Float32Array, halfHz: number, a: number, radius: number, minRiseDb = 6): number {
  const n = dbm.length
  if (n < 2) return a
  const binHz = (2 * halfHz) / n
  const c = Math.floor((a + halfHz) / binHz)
  const win: number[] = []
  let best = -1
  for (let i = Math.max(0, c - radius); i <= Math.min(n - 1, c + radius); i++) {
    win.push(dbm[i])
    if (best < 0 || dbm[i] > dbm[best]) best = i
  }
  if (best < 0) return a
  win.sort((x, y) => x - y)
  if (dbm[best] - win[win.length >> 1] < minRiseDb) return a
  return -halfHz + (best + 0.5) * binHz
}

/** The VFO A frequency after a click at offset a (Hz from the view carrier,
 *  VFO A + RIT): the clicked point becomes the carrier, or in CW the centre
 *  of the passband (signed, as the filter: below 0 in CWL), so the station is
 *  heard at the pitch. */
export function clickTuneHz(mode: ModeName, vfoA: number, a: number, band: { lo: number; hi: number }): number {
  const target = mode === 'CWU' || mode === 'CWL' ? (band.lo + band.hi) / 2 : 0
  return Math.round(vfoA + a - target)
}

/** A filter dragged on the IF view, rounded to 10 Hz (edges in either order). */
export function roundFilter(lo: number, hi: number): { low: number; high: number } {
  return { low: Math.round(Math.min(lo, hi) / 10) * 10, high: Math.round(Math.max(lo, hi) / 10) * 10 }
}
