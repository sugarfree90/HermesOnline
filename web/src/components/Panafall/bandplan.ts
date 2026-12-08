// SPDX-License-Identifier: GPL-2.0-or-later
// IARU Region 1 / 2 / 3 amateur radio band allocations and sub-band mode
// segments matching server/internal/station/bandplan.go.

export type SegmentMode = 'CW' | 'DIGI' | 'PHONE' | 'BEACON' | 'ALL'

export interface BandAlloc {
  band: string
  lo: number
  hi: number
}

export interface BandSegment {
  band: string
  lo: number
  hi: number
  mode: SegmentMode
  label: string
}

export const SEGMENT_COLOR: Record<SegmentMode, string> = {
  CW: '#38bdf8',     // sky-400
  DIGI: '#a78bfa',   // violet-400
  PHONE: '#34d399',  // emerald-400
  BEACON: '#fbbf24', // amber-400
  ALL: '#64748b',    // slate-500
}

/** Exact amateur allocations matching server/internal/station/bandplan.go. */
export const IARU_ALLOCATIONS: Record<1 | 2 | 3, BandAlloc[]> = {
  1: [
    { band: '160m', lo: 1_810_000, hi: 2_000_000 },
    { band: '80m', lo: 3_500_000, hi: 3_800_000 },
    { band: '60m', lo: 5_351_500, hi: 5_366_500 },
    { band: '40m', lo: 7_000_000, hi: 7_200_000 },
    { band: '30m', lo: 10_100_000, hi: 10_150_000 },
    { band: '20m', lo: 14_000_000, hi: 14_350_000 },
    { band: '17m', lo: 18_068_000, hi: 18_168_000 },
    { band: '15m', lo: 21_000_000, hi: 21_450_000 },
    { band: '12m', lo: 24_890_000, hi: 24_990_000 },
    { band: '10m', lo: 28_000_000, hi: 29_700_000 },
    { band: '6m', lo: 50_000_000, hi: 52_000_000 },
  ],
  2: [
    { band: '160m', lo: 1_800_000, hi: 2_000_000 },
    { band: '80m', lo: 3_500_000, hi: 4_000_000 },
    { band: '60m', lo: 5_330_500, hi: 5_405_000 },
    { band: '40m', lo: 7_000_000, hi: 7_300_000 },
    { band: '30m', lo: 10_100_000, hi: 10_150_000 },
    { band: '20m', lo: 14_000_000, hi: 14_350_000 },
    { band: '17m', lo: 18_068_000, hi: 18_168_000 },
    { band: '15m', lo: 21_000_000, hi: 21_450_000 },
    { band: '12m', lo: 24_890_000, hi: 24_990_000 },
    { band: '10m', lo: 28_000_000, hi: 29_700_000 },
    { band: '6m', lo: 50_000_000, hi: 54_000_000 },
  ],
  3: [
    { band: '160m', lo: 1_800_000, hi: 2_000_000 },
    { band: '80m', lo: 3_500_000, hi: 3_900_000 },
    { band: '60m', lo: 5_351_500, hi: 5_366_500 },
    { band: '40m', lo: 7_000_000, hi: 7_200_000 },
    { band: '30m', lo: 10_100_000, hi: 10_150_000 },
    { band: '20m', lo: 14_000_000, hi: 14_350_000 },
    { band: '17m', lo: 18_068_000, hi: 18_168_000 },
    { band: '15m', lo: 21_000_000, hi: 21_450_000 },
    { band: '12m', lo: 24_890_000, hi: 24_990_000 },
    { band: '10m', lo: 28_000_000, hi: 29_700_000 },
    { band: '6m', lo: 50_000_000, hi: 54_000_000 },
  ],
}

const R1_SEGMENTS: BandSegment[] = [
  // 160m
  { band: '160m', lo: 1_810_000, hi: 1_838_000, mode: 'CW', label: '160m CW' },
  { band: '160m', lo: 1_838_000, hi: 1_843_000, mode: 'DIGI', label: '160m DIGI' },
  { band: '160m', lo: 1_843_000, hi: 2_000_000, mode: 'PHONE', label: '160m SSB' },
  // 80m
  { band: '80m', lo: 3_500_000, hi: 3_570_000, mode: 'CW', label: '80m CW' },
  { band: '80m', lo: 3_570_000, hi: 3_600_000, mode: 'DIGI', label: '80m DIGI' },
  { band: '80m', lo: 3_600_000, hi: 3_800_000, mode: 'PHONE', label: '80m SSB' },
  // 60m
  { band: '60m', lo: 5_351_500, hi: 5_354_000, mode: 'CW', label: '60m CW' },
  { band: '60m', lo: 5_354_000, hi: 5_366_000, mode: 'PHONE', label: '60m ALL' },
  { band: '60m', lo: 5_366_000, hi: 5_366_500, mode: 'DIGI', label: '60m WSPR' },
  // 40m
  { band: '40m', lo: 7_000_000, hi: 7_040_000, mode: 'CW', label: '40m CW' },
  { band: '40m', lo: 7_040_000, hi: 7_060_000, mode: 'DIGI', label: '40m DIGI' },
  { band: '40m', lo: 7_060_000, hi: 7_200_000, mode: 'PHONE', label: '40m SSB' },
  // 30m
  { band: '30m', lo: 10_100_000, hi: 10_130_000, mode: 'CW', label: '30m CW' },
  { band: '30m', lo: 10_130_000, hi: 10_150_000, mode: 'DIGI', label: '30m DIGI' },
  // 20m
  { band: '20m', lo: 14_000_000, hi: 14_070_000, mode: 'CW', label: '20m CW' },
  { band: '20m', lo: 14_070_000, hi: 14_099_000, mode: 'DIGI', label: '20m DIGI' },
  { band: '20m', lo: 14_099_000, hi: 14_101_000, mode: 'BEACON', label: '20m BCN' },
  { band: '20m', lo: 14_101_000, hi: 14_350_000, mode: 'PHONE', label: '20m SSB' },
  // 17m
  { band: '17m', lo: 18_068_000, hi: 18_095_000, mode: 'CW', label: '17m CW' },
  { band: '17m', lo: 18_095_000, hi: 18_109_000, mode: 'DIGI', label: '17m DIGI' },
  { band: '17m', lo: 18_109_000, hi: 18_111_000, mode: 'BEACON', label: '17m BCN' },
  { band: '17m', lo: 18_111_000, hi: 18_168_000, mode: 'PHONE', label: '17m SSB' },
  // 15m
  { band: '15m', lo: 21_000_000, hi: 21_070_000, mode: 'CW', label: '15m CW' },
  { band: '15m', lo: 21_070_000, hi: 21_149_000, mode: 'DIGI', label: '15m DIGI' },
  { band: '15m', lo: 21_149_000, hi: 21_151_000, mode: 'BEACON', label: '15m BCN' },
  { band: '15m', lo: 21_151_000, hi: 21_450_000, mode: 'PHONE', label: '15m SSB' },
  // 12m
  { band: '12m', lo: 24_890_000, hi: 24_915_000, mode: 'CW', label: '12m CW' },
  { band: '12m', lo: 24_915_000, hi: 24_929_000, mode: 'DIGI', label: '12m DIGI' },
  { band: '12m', lo: 24_929_000, hi: 24_931_000, mode: 'BEACON', label: '12m BCN' },
  { band: '12m', lo: 24_931_000, hi: 24_990_000, mode: 'PHONE', label: '12m SSB' },
  // 10m
  { band: '10m', lo: 28_000_000, hi: 28_070_000, mode: 'CW', label: '10m CW' },
  { band: '10m', lo: 28_070_000, hi: 28_190_000, mode: 'DIGI', label: '10m DIGI' },
  { band: '10m', lo: 28_190_000, hi: 28_225_000, mode: 'BEACON', label: '10m BCN' },
  { band: '10m', lo: 28_225_000, hi: 29_200_000, mode: 'PHONE', label: '10m SSB' },
  { band: '10m', lo: 29_200_000, hi: 29_700_000, mode: 'ALL', label: '10m FM/AM' },
  // 6m
  { band: '6m', lo: 50_000_000, hi: 50_100_000, mode: 'CW', label: '6m CW' },
  { band: '6m', lo: 50_100_000, hi: 50_500_000, mode: 'PHONE', label: '6m SSB/DIGI' },
  { band: '6m', lo: 50_500_000, hi: 52_000_000, mode: 'ALL', label: '6m ALL' },
]

const R2_SEGMENTS: BandSegment[] = [
  { band: '160m', lo: 1_800_000, hi: 1_838_000, mode: 'CW', label: '160m CW' },
  { band: '160m', lo: 1_838_000, hi: 1_843_000, mode: 'DIGI', label: '160m DIGI' },
  { band: '160m', lo: 1_843_000, hi: 2_000_000, mode: 'PHONE', label: '160m PHONE' },
  { band: '80m', lo: 3_500_000, hi: 3_570_000, mode: 'CW', label: '80m CW' },
  { band: '80m', lo: 3_570_000, hi: 3_600_000, mode: 'DIGI', label: '80m DIGI' },
  { band: '80m', lo: 3_600_000, hi: 4_000_000, mode: 'PHONE', label: '80m SSB' },
  { band: '60m', lo: 5_330_500, hi: 5_405_000, mode: 'ALL', label: '60m' },
  { band: '40m', lo: 7_000_000, hi: 7_070_000, mode: 'CW', label: '40m CW' },
  { band: '40m', lo: 7_070_000, hi: 7_125_000, mode: 'DIGI', label: '40m DIGI' },
  { band: '40m', lo: 7_125_000, hi: 7_300_000, mode: 'PHONE', label: '40m SSB' },
  ...R1_SEGMENTS.filter((s) => ['30m', '20m', '17m', '15m', '12m', '10m'].includes(s.band)),
  { band: '6m', lo: 50_000_000, hi: 50_100_000, mode: 'CW', label: '6m CW' },
  { band: '6m', lo: 50_100_000, hi: 50_500_000, mode: 'PHONE', label: '6m SSB/DIGI' },
  { band: '6m', lo: 50_500_000, hi: 54_000_000, mode: 'ALL', label: '6m ALL' },
]

const R3_SEGMENTS: BandSegment[] = [
  { band: '160m', lo: 1_800_000, hi: 1_838_000, mode: 'CW', label: '160m CW' },
  { band: '160m', lo: 1_838_000, hi: 1_843_000, mode: 'DIGI', label: '160m DIGI' },
  { band: '160m', lo: 1_843_000, hi: 2_000_000, mode: 'PHONE', label: '160m SSB' },
  { band: '80m', lo: 3_500_000, hi: 3_570_000, mode: 'CW', label: '80m CW' },
  { band: '80m', lo: 3_570_000, hi: 3_600_000, mode: 'DIGI', label: '80m DIGI' },
  { band: '80m', lo: 3_600_000, hi: 3_900_000, mode: 'PHONE', label: '80m SSB' },
  ...R1_SEGMENTS.filter((s) => ['60m', '40m', '30m', '20m', '17m', '15m', '12m', '10m'].includes(s.band)),
  { band: '6m', lo: 50_000_000, hi: 50_100_000, mode: 'CW', label: '6m CW' },
  { band: '6m', lo: 50_100_000, hi: 50_500_000, mode: 'PHONE', label: '6m SSB/DIGI' },
  { band: '6m', lo: 50_500_000, hi: 54_000_000, mode: 'ALL', label: '6m ALL' },
]

const REGION_SEGMENTS: Record<1 | 2 | 3, BandSegment[]> = {
  1: R1_SEGMENTS,
  2: R2_SEGMENTS,
  3: R3_SEGMENTS,
}

export function normalizeRegion(region: number): 1 | 2 | 3 {
  return region === 2 ? 2 : region === 3 ? 3 : 1
}

export function allocationsForRegion(region: number): BandAlloc[] {
  return IARU_ALLOCATIONS[normalizeRegion(region)]
}

export function inBandplan(region: number, hz: number): boolean {
  for (const r of allocationsForRegion(region)) {
    if (hz >= r.lo && hz <= r.hi) return true
  }
  return false
}

export function segmentsInView(region: number, loHz: number, hiHz: number): BandSegment[] {
  const segs = REGION_SEGMENTS[normalizeRegion(region)]
  const out: BandSegment[] = []
  for (const s of segs) {
    if (s.hi >= loHz && s.lo <= hiHz) out.push(s)
  }
  return out
}

export function segmentAtFreq(region: number, hz: number): BandSegment | null {
  const segs = REGION_SEGMENTS[normalizeRegion(region)]
  for (const s of segs) {
    if (hz >= s.lo && hz <= s.hi) return s
  }
  return null
}
