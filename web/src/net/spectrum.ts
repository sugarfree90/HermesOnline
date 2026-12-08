// SPDX-License-Identifier: GPL-2.0-or-later
// Binary `spectrum` DataChannel frame (docs/ARCHITECTURE.md §5.3), all LE:
//   0 u32 magic_seq (0x4853 << 16 | seq)   4 f64 center_hz   12 u32 span_hz
//  16 f32 noise_floor_dbm  20 f32 min_db  24 f32 max_db  28 u16 width
//  30 u8 flags (bit0 pan, bit1 wf, bit2 TX)  31 u8 reserved
//  32 u8[width] pan (if bit0), then u8[width] waterfall (if bit1)

export const SPECTRUM_MAGIC = 0x4853
export const SPECTRUM_HEADER = 32
export const FLAG_PAN = 1
export const FLAG_WF = 2
export const FLAG_TX = 4
export const FLAG_IF = 8

export interface SpectrumFrame {
  seq: number
  centerHz: number
  spanHz: number
  noiseFloorDbm: number
  minDb: number
  maxDb: number
  width: number
  flags: number
  tx: boolean
  isIF: boolean
  /** Zero-copy views into the received ArrayBuffer (null when absent). */
  pan: Uint8Array | null
  wf: Uint8Array | null
}

export class SpectrumFrameError extends Error {}

/** Decodes one frame without copying the pixel data. Throws SpectrumFrameError on corrupt input. */
export function parseSpectrumFrame(buf: ArrayBuffer | ArrayBufferView): SpectrumFrame {
  const ab = buf instanceof ArrayBuffer ? buf : (buf.buffer as ArrayBuffer)
  const base = buf instanceof ArrayBuffer ? 0 : buf.byteOffset
  const len = buf instanceof ArrayBuffer ? buf.byteLength : buf.byteLength
  if (len < SPECTRUM_HEADER) throw new SpectrumFrameError(`short frame (${len} B)`)
  const dv = new DataView(ab, base, len)
  const ms = dv.getUint32(0, true)
  if (ms >>> 16 !== SPECTRUM_MAGIC) throw new SpectrumFrameError('bad magic')
  const width = dv.getUint16(28, true)
  const flags = dv.getUint8(30)
  if (width === 0 || width > 16384) throw new SpectrumFrameError(`bad width ${width}`)
  const need = SPECTRUM_HEADER + ((flags & FLAG_PAN) !== 0 ? width : 0) + ((flags & FLAG_WF) !== 0 ? width : 0)
  if (len < need) throw new SpectrumFrameError(`truncated frame (${len} < ${need} B)`)
  let off = base + SPECTRUM_HEADER
  let pan: Uint8Array | null = null
  let wf: Uint8Array | null = null
  if ((flags & FLAG_PAN) !== 0) {
    pan = new Uint8Array(ab, off, width)
    off += width
  }
  if ((flags & FLAG_WF) !== 0) wf = new Uint8Array(ab, off, width)
  const minDb = dv.getFloat32(20, true)
  const maxDb = dv.getFloat32(24, true)
  if (!(maxDb > minDb)) throw new SpectrumFrameError('bad dB range')
  return {
    seq: ms & 0xffff,
    centerHz: dv.getFloat64(4, true),
    spanHz: dv.getUint32(12, true),
    noiseFloorDbm: dv.getFloat32(16, true),
    minDb,
    maxDb,
    width,
    flags,
    tx: (flags & FLAG_TX) !== 0,
    isIF: (flags & FLAG_IF) !== 0,
    pan,
    wf,
  }
}

/** Encodes a frame (tests, offline tools). */
export function buildSpectrumFrame(f: Omit<SpectrumFrame, 'tx' | 'isIF'>): ArrayBuffer {
  const w = f.width
  const size = SPECTRUM_HEADER + (f.pan ? w : 0) + (f.wf ? w : 0)
  const ab = new ArrayBuffer(size)
  const dv = new DataView(ab)
  let flags = f.flags & (FLAG_TX | FLAG_IF)
  if (f.pan) flags |= FLAG_PAN
  if (f.wf) flags |= FLAG_WF
  dv.setUint32(0, ((SPECTRUM_MAGIC << 16) | (f.seq & 0xffff)) >>> 0, true)
  dv.setFloat64(4, f.centerHz, true)
  dv.setUint32(12, f.spanHz, true)
  dv.setFloat32(16, f.noiseFloorDbm, true)
  dv.setFloat32(20, f.minDb, true)
  dv.setFloat32(24, f.maxDb, true)
  dv.setUint16(28, w, true)
  dv.setUint8(30, flags)
  let off = SPECTRUM_HEADER
  if (f.pan) {
    new Uint8Array(ab, off, w).set(f.pan)
    off += w
  }
  if (f.wf) new Uint8Array(ab, off, w).set(f.wf)
  return ab
}

/**
 * Spectrum frames bypass React state: the WebGL engine subscribes
 * here directly so 30–60 FPS never re-render components.
 */
export type SpectrumListener = (f: SpectrumFrame) => void

export class SpectrumBus {
  private listeners = new Set<SpectrumListener>()
  private frames = 0
  private windowStart = performance.now()
  fps = 0
  last: SpectrumFrame | null = null

  subscribe(fn: SpectrumListener): () => void {
    this.listeners.add(fn)
    return () => this.listeners.delete(fn)
  }

  publish(f: SpectrumFrame): void {
    this.last = f
    this.frames++
    const now = performance.now()
    if (now - this.windowStart >= 1000) {
      this.fps = (this.frames * 1000) / (now - this.windowStart)
      this.frames = 0
      this.windowStart = now
    }
    for (const fn of this.listeners) fn(f)
  }
}

export const spectrumBus = new SpectrumBus()
export const ifSpectrumBus = new SpectrumBus()
