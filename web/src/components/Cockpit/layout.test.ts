// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { dragColumns, dragDockHeight, dragSide, gridColumns } from './layout.ts'

const close = (a: number[], b: number[]) => a.forEach((v, i) => expect(v).toBeCloseTo(b[i], 6))

describe('resizable dock', () => {
  it('trades width between two neighbouring columns only', () => {
    // 340 fr-units over 1020 px: 1 px = 1/3 fr... here sum 3.4 over 1020 px
    const r = dragColumns([1.5, 1, 0.9], 0, 30, 1020) // 30 px = 0.1 fr
    close(r, [1.6, 0.9, 0.9])
    const back = dragColumns([1.5, 1, 0.9], 1, -60, 1020) // the second border, 0.2 fr to the left
    close(back, [1.5, 0.8, 1.1])
  })
  it('never squeezes a column below its minimum', () => {
    const r = dragColumns([1.5, 1, 0.9], 0, 5000, 1020)
    expect(r[1]).toBeCloseTo(3.4 * 0.12, 6)
    expect(r[0] + r[1]).toBeCloseTo(2.5, 6)
    expect(dragColumns([1, 1], 3, 10, 500)).toEqual([1, 1])
  })
  it('moves the full-height panel border keeping the left ratio', () => {
    const r = dragSide([1.5, 1, 0.9], 2, -34, 1020) // 34 px = 0.1134 fr: the panel grows
    expect(r[2]).toBeCloseTo(0.9 + (34 * 3.4) / 1020, 6)
    expect(r[0] / r[1]).toBeCloseTo(1.5, 6)
    expect(r[0] + r[1] + r[2]).toBeCloseTo(3.4, 6)
  })
  it('bounds the dock height and builds the grid template', () => {
    expect(dragDockHeight(300, -50, 1000)).toBe(350) // dragged up: taller
    expect(dragDockHeight(300, 500, 1000)).toBe(160)
    expect(dragDockHeight(300, -2000, 1000)).toBe(720)
    expect(gridColumns([1.5, 1], 6)).toBe('minmax(0,1.500fr) 6px minmax(0,1.000fr)')
  })
})
