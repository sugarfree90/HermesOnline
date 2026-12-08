// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { estimateOutputW } from './TxAudioPanel.tsx'
import { ampMeterMax } from './logic.ts'

describe('estimateOutputW', () => {
  it('is zero with the HL2 PA off', () => {
    expect(estimateOutputW(false, 100)).toBe(0)
  })
  it('scales drive (power) and the tune level', () => {
    expect(estimateOutputW(true, 100)).toBe(5)
    expect(estimateOutputW(true, 10)).toBeCloseTo(0.5)
    expect(estimateOutputW(true, 10, 25)).toBeCloseTo(0.125)
  })
})

describe('ampMeterMax', () => {
  it('uses the full scale set in the amp settings', () => {
    expect(ampMeterMax(600, 40)).toBe(600)
    expect(ampMeterMax(600, 900)).toBe(600) // fixed: a stronger peak pins the bar
  })
  it('follows the peak when unset or 0', () => {
    expect(ampMeterMax(undefined, 40)).toBe(50)
    expect(ampMeterMax(0, 8)).toBe(10)
    expect(ampMeterMax(-5, 120)).toBe(150)
  })
})
