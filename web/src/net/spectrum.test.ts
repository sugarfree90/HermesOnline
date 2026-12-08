// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import {
  FLAG_IF,
  FLAG_PAN,
  FLAG_TX,
  FLAG_WF,
  SpectrumBus,
  SpectrumFrameError,
  buildSpectrumFrame,
  parseSpectrumFrame,
} from './spectrum.ts'

/** Hand-written frame, byte by byte (independent of buildSpectrumFrame). */
function handFrame(width: number, flags: number): ArrayBuffer {
  const ab = new ArrayBuffer(32 + ((flags & FLAG_PAN) ? width : 0) + ((flags & FLAG_WF) ? width : 0))
  const dv = new DataView(ab)
  dv.setUint32(0, ((0x4853 << 16) | 0xbeef) >>> 0, true)
  dv.setFloat64(4, 14_074_000.5, true)
  dv.setUint32(12, 96_000, true)
  dv.setFloat32(16, -118.25, true)
  dv.setFloat32(20, -140, true)
  dv.setFloat32(24, -40, true)
  dv.setUint16(28, width, true)
  dv.setUint8(30, flags)
  const u8 = new Uint8Array(ab)
  for (let i = 0; i < width; i++) {
    if (flags & FLAG_PAN) u8[32 + i] = i & 0xff
    if (flags & FLAG_WF) u8[32 + ((flags & FLAG_PAN) ? width : 0) + i] = 255 - (i & 0xff)
  }
  return ab
}

describe('parseSpectrumFrame', () => {
  it('decodes every little-endian header field', () => {
    const f = parseSpectrumFrame(handFrame(1024, FLAG_PAN | FLAG_WF | FLAG_TX))
    expect(f.seq).toBe(0xbeef)
    expect(f.centerHz).toBe(14_074_000.5)
    expect(f.spanHz).toBe(96_000)
    expect(f.noiseFloorDbm).toBe(-118.25)
    expect(f.minDb).toBe(-140)
    expect(f.maxDb).toBe(-40)
    expect(f.width).toBe(1024)
    expect(f.tx).toBe(true)
    expect(f.pan?.length).toBe(1024)
    expect(f.wf?.length).toBe(1024)
    expect(f.pan?.[0]).toBe(0)
    expect(f.pan?.[300]).toBe(300 & 0xff)
    expect(f.wf?.[0]).toBe(255)
    expect(f.wf?.[1023]).toBe(255 - (1023 & 0xff))
  })

  it('returns zero-copy views into the received buffer', () => {
    const ab = handFrame(64, FLAG_PAN | FLAG_WF)
    const f = parseSpectrumFrame(ab)
    expect(f.pan?.buffer).toBe(ab)
    expect(f.pan?.byteOffset).toBe(32)
    expect(f.wf?.byteOffset).toBe(32 + 64)
    new Uint8Array(ab)[32] = 77
    expect(f.pan?.[0]).toBe(77)
  })

  it('handles pan-only and wf-only frames', () => {
    const p = parseSpectrumFrame(handFrame(16, FLAG_PAN))
    expect(p.pan).not.toBeNull()
    expect(p.wf).toBeNull()
    expect(p.tx).toBe(false)
    const w = parseSpectrumFrame(handFrame(16, FLAG_WF))
    expect(w.pan).toBeNull()
    expect(w.wf?.[0]).toBe(255)
  })

  it('accepts a typed-array view at an offset', () => {
    const inner = new Uint8Array(handFrame(8, FLAG_PAN))
    const outer = new Uint8Array(inner.length + 5)
    outer.set(inner, 5)
    const f = parseSpectrumFrame(outer.subarray(5))
    expect(f.seq).toBe(0xbeef)
    expect(Array.from(f.pan ?? [])).toEqual([0, 1, 2, 3, 4, 5, 6, 7])
  })

  it('round-trips through buildSpectrumFrame', () => {
    const pan = Uint8Array.from({ length: 300 }, (_, i) => (i * 7) & 0xff)
    const wf = Uint8Array.from({ length: 300 }, (_, i) => (i * 3) & 0xff)
    const ab = buildSpectrumFrame({ seq: 70000, centerHz: 7_100_000, spanHz: 48_000, noiseFloorDbm: -120, minDb: -150, maxDb: -30, width: 300, flags: 0, pan, wf })
    const f = parseSpectrumFrame(ab)
    expect(f.seq).toBe(70000 & 0xffff)
    expect(f.flags).toBe(FLAG_PAN | FLAG_WF)
    expect(f.isIF).toBe(false)
    expect(Array.from(f.pan ?? [])).toEqual(Array.from(pan))
    expect(Array.from(f.wf ?? [])).toEqual(Array.from(wf))
  })

  it('preserves FLAG_IF for IF spectrum frames', () => {
    const pan = Uint8Array.from({ length: 384 }, (_, i) => i & 0xff)
    const ab = buildSpectrumFrame({ seq: 42, centerHz: 7_100_000, spanHz: 9000, noiseFloorDbm: -115, minDb: -145, maxDb: 5, width: 384, flags: FLAG_IF, pan, wf: null })
    const f = parseSpectrumFrame(ab)
    expect(f.isIF).toBe(true)
    expect(f.flags & FLAG_IF).toBe(FLAG_IF)
    expect(f.pan?.length).toBe(384)
    expect(f.wf).toBeNull()
  })

  it('rejects corrupt frames', () => {
    expect(() => parseSpectrumFrame(new ArrayBuffer(10))).toThrow(SpectrumFrameError)
    const badMagic = handFrame(16, FLAG_PAN)
    new DataView(badMagic).setUint32(0, 0x12340001, true)
    expect(() => parseSpectrumFrame(badMagic)).toThrow(/magic/)
    const truncated = handFrame(16, FLAG_PAN | FLAG_WF).slice(0, 32 + 20)
    expect(() => parseSpectrumFrame(truncated)).toThrow(/truncated/)
    const zeroWidth = handFrame(16, FLAG_PAN)
    new DataView(zeroWidth).setUint16(28, 0, true)
    expect(() => parseSpectrumFrame(zeroWidth)).toThrow(/width/)
    const badRange = handFrame(16, FLAG_PAN)
    new DataView(badRange).setFloat32(24, -200, true)
    expect(() => parseSpectrumFrame(badRange)).toThrow(/dB range/)
    const bigEndian = handFrame(16, FLAG_PAN)
    new DataView(bigEndian).setUint32(0, ((0x4853 << 16) | 1) >>> 0, false)
    expect(() => parseSpectrumFrame(bigEndian)).toThrow(SpectrumFrameError)
  })
})

describe('SpectrumBus', () => {
  it('delivers frames to subscribers without copying', () => {
    const bus = new SpectrumBus()
    const f = parseSpectrumFrame(handFrame(8, FLAG_PAN))
    const got: unknown[] = []
    const off = bus.subscribe((x) => got.push(x))
    bus.publish(f)
    off()
    bus.publish(f)
    expect(got).toEqual([f])
    expect(got[0]).toBe(f)
    expect(bus.last).toBe(f)
  })
})
