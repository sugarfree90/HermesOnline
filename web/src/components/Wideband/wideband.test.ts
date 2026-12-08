// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { binDbm, decodeWideband, hzToX, tuneTarget, WB_MAX_HZ, xToHz } from './wideband.ts'

describe('wideband bandscope', () => {
  it('decodes base64 uint8 bins and maps them to dBm', () => {
    const v = decodeWideband({ bin_hz: 37500, min_dbm: -140, max_dbm: -20, bins: btoa(String.fromCharCode(0, 255, 128)) })
    expect(Array.from(v.bins)).toEqual([0, 255, 128])
    expect(binDbm(v, 0)).toBe(-140)
    expect(binDbm(v, 1)).toBe(-20)
    expect(binDbm(v, 2)).toBeCloseTo(-79.8, 1)
  })
  it('maps frequency to x and back', () => {
    expect(hzToX(15e6, 1000)).toBe(500)
    expect(xToHz(500, 1000)).toBe(15e6)
    expect(xToHz(-5, 1000)).toBe(0)
    expect(xToHz(2000, 1000)).toBe(WB_MAX_HZ)
  })
  it('tunes to whole kHz above 100 kHz', () => {
    expect(tuneTarget(hzToX(14_200_400, 1200), 1200)).toBe(14_200_000)
    expect(tuneTarget(0, 1200)).toBe(100_000)
  })
})
