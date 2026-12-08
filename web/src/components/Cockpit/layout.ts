// SPDX-License-Identifier: GPL-2.0-or-later
// Resizable cockpit layout: dock column widths (fr) and dock height.

/** The smallest share of a dock column. */
const MIN_SHARE = 0.12

/**
 * Moves the border between columns i and i+1 by dx pixels of a row widthPx
 * wide (gutters excluded): the two columns trade width, the others keep it.
 */
export function dragColumns(fr: readonly number[], i: number, dx: number, widthPx: number): number[] {
  const out = [...fr]
  const sum = fr.reduce((a, b) => a + b, 0)
  if (!(widthPx > 0) || i < 0 || i + 1 >= fr.length) return out
  const min = sum * MIN_SHARE
  const pair = fr[i] + fr[i + 1]
  const a = Math.min(pair - min, Math.max(min, fr[i] + (dx * sum) / widthPx))
  out[i] = a
  out[i + 1] = pair - a
  return out
}

/**
 * Moves the border between the left block (columns 0..k-1, e.g. Receive and
 * Transmit) and the right column k (the full-height widget panel): the left
 * columns keep their ratio.
 */
export function dragSide(fr: readonly number[], k: number, dx: number, widthPx: number): number[] {
  const sum = fr.reduce((a, b) => a + b, 0)
  if (!(widthPx > 0) || k <= 0 || k >= fr.length) return [...fr]
  const left = fr.slice(0, k).reduce((a, b) => a + b, 0)
  const min = sum * MIN_SHARE
  const newLeft = Math.min(sum - min, Math.max(min, left + (dx * sum) / widthPx))
  const scale = newLeft / left
  return fr.map((v, j) => (j < k ? v * scale : j === k ? sum - newLeft : v))
}

/** Dock height after dragging its top edge by dy pixels (up = taller). */
export function dragDockHeight(cur: number, dy: number, viewportPx: number): number {
  const max = Math.max(200, viewportPx - 280) // the panafall keeps some room
  return Math.round(Math.min(max, Math.max(160, cur - dy)))
}

/** CSS grid columns: fr widths with a gutter between them. */
export function gridColumns(fr: readonly number[], gutterPx: number): string {
  return fr.map((v) => `minmax(0,${v.toFixed(3)}fr)`).join(` ${gutterPx}px `)
}
