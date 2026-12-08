// SPDX-License-Identifier: GPL-2.0-or-later
// Waterfall palettes as 256-entry RGBA lookup tables (uploaded as a 256x1
// texture). Index 0 = at / below the low threshold, 255 = at / above the
// high threshold. The colour progressions follow the Thetis waterfall
// schemes (display.cs: enhanced, SPECTRAN, LinRad, BLACKWHITE).

export const PALETTES = ['Enhanced', 'SPECTRAN', 'LinRad', 'Classic', 'Monochrome'] as const
export type PaletteName = (typeof PALETTES)[number]

type RGB = [number, number, number]

/** Thetis "enhanced": 9 segments, black -> blue -> cyan -> green -> yellow -> red -> magenta -> purple. */
function enhanced(p: number): RGB {
  if (p <= 0) return [0, 0, 0]
  if (p >= 1) return [192, 124, 255]
  if (p < 2 / 9) return [0, 0, (p / (2 / 9)) * 255]
  if (p < 3 / 9) return [0, ((p - 2 / 9) / (1 / 9)) * 255, 255]
  if (p < 4 / 9) return [0, 255, (1 - (p - 3 / 9) / (1 / 9)) * 255]
  if (p < 5 / 9) return [((p - 4 / 9) / (1 / 9)) * 255, 255, 0]
  if (p < 7 / 9) return [255, (1 - (p - 5 / 9) / (2 / 9)) * 255, 0]
  if (p < 8 / 9) return [255, 0, ((p - 7 / 9) / (1 / 9)) * 255]
  const l = (p - 8 / 9) / (1 / 9)
  return [(0.75 + 0.25 * (1 - l)) * 255, l * 255 * 0.5, 255]
}

/** Thetis SPECTRAN: dark blue ramp, then blue -> white. */
function spectran(p: number): RGB {
  if (p <= 0) return [0, 0, 0]
  const pc = p * 100
  if (pc >= 99) return [240, 240, 240]
  if (pc < 51) return [0, 0, Math.floor(pc) * 5]
  const k = pc < 66 ? 2 : pc < 77 ? 3 : pc < 88 ? 4 : 5
  const v = Math.floor(pc - 50) * k
  return [v, v, 255]
}

/** Thetis LinRad: 23 discrete steps (dark red -> olive -> green -> teal -> blue -> white). */
const LINRAD: RGB[] = [
  [0, 0, 0], [32, 0, 0], [64, 0, 0], [96, 0, 0], [104, 40, 0], [112, 60, 0], [116, 88, 0], [92, 112, 0],
  [80, 132, 0], [20, 140, 0], [0, 160, 40], [0, 160, 120], [0, 140, 148], [0, 132, 192], [0, 112, 200],
  [0, 88, 208], [0, 60, 232], [0, 40, 252], [80, 80, 252], [124, 124, 252], [172, 172, 252], [252, 252, 252],
  [252, 252, 252],
]
function linrad(p: number): RGB {
  if (p >= 1) return [252, 252, 252]
  return LINRAD[Math.max(0, Math.min(22, Math.floor(p * 23)))]
}

/** Classic SDR heat map: black -> blue -> cyan -> yellow -> red -> white. */
const CLASSIC: [number, RGB][] = [
  [0, [0, 0, 0]],
  [0.2, [0, 0, 160]],
  [0.4, [0, 180, 220]],
  [0.6, [240, 230, 0]],
  [0.8, [240, 40, 0]],
  [1, [255, 255, 255]],
]
function classic(p: number): RGB {
  for (let i = 1; i < CLASSIC.length; i++) {
    const [p1, c1] = CLASSIC[i]
    if (p <= p1) {
      const [p0, c0] = CLASSIC[i - 1]
      const t = (p - p0) / (p1 - p0)
      return [c0[0] + (c1[0] - c0[0]) * t, c0[1] + (c1[1] - c0[1]) * t, c0[2] + (c1[2] - c0[2]) * t]
    }
  }
  return CLASSIC[CLASSIC.length - 1][1]
}

function mono(p: number): RGB {
  const v = Math.max(0, Math.min(1, p)) * 255
  return [v, v, v]
}

const FN: Record<PaletteName, (p: number) => RGB> = {
  Enhanced: enhanced,
  SPECTRAN: spectran,
  LinRad: linrad,
  Classic: classic,
  Monochrome: mono,
}

/** 256 x RGBA lookup table for a palette. */
export function paletteLUT(name: PaletteName): Uint8Array<ArrayBuffer> {
  const f = FN[name] ?? enhanced
  const lut = new Uint8Array(256 * 4)
  for (let i = 0; i < 256; i++) {
    const [r, g, b] = f(i / 255)
    lut[i * 4] = Math.round(Math.max(0, Math.min(255, r)))
    lut[i * 4 + 1] = Math.round(Math.max(0, Math.min(255, g)))
    lut[i * 4 + 2] = Math.round(Math.max(0, Math.min(255, b)))
    lut[i * 4 + 3] = 255
  }
  return lut
}
