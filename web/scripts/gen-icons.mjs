// SPDX-License-Identifier: GPL-2.0-or-later
// Renders the PWA PNG icons (same glyph as public/favicon.svg) without any
// image dependency: anti-aliased polyline on a rounded square, zlib PNG.
// Usage: node scripts/gen-icons.mjs  (writes public/icons/*.png)

import { deflateSync } from 'node:zlib'
import { mkdirSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const BG = [0x0b, 0x12, 0x20]
const FG = [0x38, 0xbd, 0xf8]
// favicon.svg path in a 32x32 box
const PTS = [[3, 22], [8, 22], [10, 12], [13, 26], [16, 6], [19, 24], [22, 16], [24, 22], [29, 22]]

function segDist(px, py, ax, ay, bx, by) {
  const dx = bx - ax
  const dy = by - ay
  const t = Math.max(0, Math.min(1, ((px - ax) * dx + (py - ay) * dy) / (dx * dx + dy * dy)))
  return Math.hypot(px - (ax + t * dx), py - (ay + t * dy))
}

function render(size, { maskable }) {
  const px = new Uint8Array(size * size * 4)
  const glyph = maskable ? 0.72 : 1 // maskable: glyph inside the 80% safe zone
  const off = ((1 - glyph) * size) / 2
  const s = (size * glyph) / 32
  const radius = maskable ? 0 : 6 * s
  const half = (2.2 * s) / 2
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      const cx = x + 0.5
      const cy = y + 0.5
      // background coverage (rounded rect, 1px AA)
      let bgA = 1
      if (radius > 0) {
        const qx = Math.max(radius - cx, cx - (size - radius), 0)
        const qy = Math.max(radius - cy, cy - (size - radius), 0)
        const d = Math.hypot(qx, qy) - radius
        bgA = Math.max(0, Math.min(1, 0.5 - d))
      }
      // stroke coverage
      const gx = (cx - off) / s
      const gy = (cy - off) / s
      let d = Infinity
      for (let i = 1; i < PTS.length; i++) d = Math.min(d, segDist(gx, gy, ...PTS[i - 1], ...PTS[i]))
      const fgA = Math.max(0, Math.min(1, half - d * s + 0.5))
      const i = (y * size + x) * 4
      for (let c = 0; c < 3; c++) px[i + c] = Math.round(BG[c] * (1 - fgA) + FG[c] * fgA)
      px[i + 3] = Math.round(255 * bgA)
    }
  }
  return encodePng(size, size, px)
}

const CRC = new Int32Array(256).map((_, n) => {
  let c = n
  for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1
  return c
})
function crc32(buf) {
  let c = -1
  for (const b of buf) c = CRC[(c ^ b) & 0xff] ^ (c >>> 8)
  return (c ^ -1) >>> 0
}
function chunk(type, data) {
  const out = Buffer.alloc(12 + data.length)
  out.writeUInt32BE(data.length, 0)
  out.write(type, 4, 'ascii')
  data.copy(out, 8)
  out.writeUInt32BE(crc32(out.subarray(4, 8 + data.length)), 8 + data.length)
  return out
}
function encodePng(w, h, rgba) {
  const raw = Buffer.alloc(h * (w * 4 + 1))
  for (let y = 0; y < h; y++) {
    raw[y * (w * 4 + 1)] = 0
    Buffer.from(rgba.buffer, y * w * 4, w * 4).copy(raw, y * (w * 4 + 1) + 1)
  }
  const ihdr = Buffer.alloc(13)
  ihdr.writeUInt32BE(w, 0)
  ihdr.writeUInt32BE(h, 4)
  ihdr[8] = 8 // bit depth
  ihdr[9] = 6 // RGBA
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', ihdr),
    chunk('IDAT', deflateSync(raw, { level: 9 })),
    chunk('IEND', Buffer.alloc(0)),
  ])
}

const outDir = join(dirname(fileURLToPath(import.meta.url)), '..', 'public', 'icons')
mkdirSync(outDir, { recursive: true })
for (const [name, size, maskable] of [
  ['icon-192.png', 192, false],
  ['icon-512.png', 512, false],
  ['maskable-512.png', 512, true],
  ['apple-touch-icon.png', 180, true],
]) {
  writeFileSync(join(outDir, name), render(size, { maskable }))
  console.log('wrote', name)
}
