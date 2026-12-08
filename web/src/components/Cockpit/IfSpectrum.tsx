// SPDX-License-Identifier: GPL-2.0-or-later
// Interactive RX IF spectrum (±6 kHz around the carrier in RF order, LSB
// passband on the left; wider when the filter reaches further), the full width of the Receive card: live WDSP pre-NBP FFT with a
// peak-hold trace. Click = tune VFO A there (CW: onto the signal at the
// pitch), drag the passband = tune VFO A, Shift+drag = PBT, drag an edge =
// filter width; manual notches (+ Notch / Ctrl+click, drag, wheel = width,
// right click = remove). The picture and the peak trace carry the RF carrier
// they were taken at, so retuning (here or on the panafall) shifts them at
// once instead of starting over (see ifView.ts).

import { useEffect, useRef, useState, type PointerEvent as RPointerEvent, type ReactNode } from 'react'
import type { Notch } from '../../api/types.ts'
import { ifSpectrumBus, type SpectrumFrame } from '../../net/spectrum.ts'
import { sendCoalesced, sendCommand, sendDebounced } from '../../net/session.ts'
import { useDisplay } from '../../store/displayStore.ts'
import { useRadio } from '../../store/radioStore.ts'
import { tuneBlocked } from '../../store/vfoLock.ts'
import { Pill } from './ui.tsx'
import { startFrameLoop } from '../Panafall/frameLoop.ts'
import { carrierShift, clickTuneHz, foldPeak, nearestPeakHz, roundFilter, type PeakTrace } from './ifView.ts'

export const IF_MIN_HALF_HZ = 6000
export const IF_MAX_HALF_HZ = 24000
/** Peak hold: the trace stays this long, then falls this fast (dB/s). */
const PEAK_HOLD_MS = 1000
const PEAK_DECAY_DB_S = 30

/** Half width of the IF window for an RX filter (baseband Hz, signed): ±6 kHz,
 *  or the filter edge plus 500 Hz rounded up to 1 kHz (the server's rule). */
export function ifHalfSpan(low: number, high: number): number {
  const edge = Math.max(Math.abs(low), Math.abs(high))
  return Math.min(IF_MAX_HALF_HZ, Math.max(IF_MIN_HALF_HZ, Math.ceil((edge + 500) / 1000) * 1000))
}

/** Half width of the window on screen (one IF spectrum per page). */
let viewHalf = IF_MIN_HALF_HZ
const EDGE_GRAB_PX = 6
/** A press that moves less than this is a click. */
const CLICK_PX = 3
/** CW click: the strongest bin within this many bins of the pointer. */
const CW_SNAP_BINS = 4

/** 7101500 → "7.101.500" */
function fmtRf(hz: number): string {
  const v = Math.round(hz)
  const mhz = Math.floor(v / 1e6)
  const khz = Math.floor(v / 1e3) % 1000
  return `${mhz}.${String(khz).padStart(3, '0')}.${String(v % 1000).padStart(3, '0')}`
}

function hzToX(hz: number, w: number): number {
  return ((hz + viewHalf) / (2 * viewHalf)) * w
}

function xToHz(x: number, w: number): number {
  return -viewHalf + (x / Math.max(1, w)) * 2 * viewHalf
}

type DragState =
  | { kind: 'edge-lo' }
  | { kind: 'edge-hi' }
  | { kind: 'pbt'; startX: number; origLo: number; origHi: number }
  | { kind: 'notch'; index: number }
  | { kind: 'tune'; startX: number; vfo0: number; moved: boolean } // the passband: drag tunes VFO A
  | { kind: 'click'; startX: number; moved: boolean } // outside it: a click tunes

export default function IfSpectrum({ toolbar }: { toolbar?: ReactNode } = {}) {
  const canvasRef = useRef<HTMLCanvasElement>(null)
  const [addNotchMode, setAddNotchMode] = useState(false)
  const addNotchRef = useRef(false)
  addNotchRef.current = addNotchMode

  const notchCount = useRadio((s) => s.server?.notches?.length ?? 0)
  const notchesEnabled = useRadio((s) => s.rx?.NotchesEnabled ?? true)
  const mode = useRadio((s) => s.mode)
  const filterLow = useRadio((s) => s.filterLow)
  const filterHigh = useRadio((s) => s.filterHigh)
  const bwHz = Math.max(0, Math.round(filterHigh - filterLow))

  const rt = useRef({
    frame: ifSpectrumBus.last as SpectrumFrame | null,
    dbm: new Float32Array(0),
    frameCarrier: 0, // RF carrier of the frame's IQ
    peak: null as PeakTrace | null, // peak-hold trace (dBm), RF aligned
    lastFrameAt: 0,
    tune: null as { hz: number; until: number } | null, // VFO A sent, not yet echoed
    anchor: null as number | null, // view carrier held while the passband is dragged
    dirty: true,
    cursor: null as { x: number; y: number } | null,
    drag: null as DragState | null,
    pendingFilter: null as { lo: number; hi: number; until: number } | null,
    pendingNotches: null as { list: Notch[]; until: number } | null,
    devW: 0,
    devH: 0,
    dpr: 1,
    grad: null as CanvasGradient | null,
  })

  /** VFO A as last sent from here, or as the server has it. */
  const vfoNow = (): number => {
    const t = rt.current.tune
    if (t && performance.now() < t.until) return t.hz
    return useRadio.getState().vfoA
  }

  /** The RX carrier (VFO A + RIT), the 0 Hz of the passband. */
  const carrierNow = (): number => {
    const s = useRadio.getState()
    return vfoNow() + (s.ritOn ? s.ritHz : 0)
  }

  /** The carrier the view is drawn around: held during a passband drag so the
   *  signals stay put and the passband moves onto them. */
  const viewCarrier = (): number => rt.current.anchor ?? carrierNow()

  const sendTune = (hz: number) => {
    const f = Math.round(Math.max(10_000, Math.min(60_000_000, hz)))
    rt.current.tune = { hz: f, until: performance.now() + 800 }
    rt.current.dirty = true
    sendCoalesced('vfo', 'set_freq', { vfo: 'a', hz: f }, 20)
  }

  /** Click at x (CSS px): VFO A there; in CW onto the strongest signal nearby
   *  (from the peak-hold trace: a keyed signal may be off at the click), at
   *  the pitch. */
  const clickTune = (x: number, w: number) => {
    if (tuneBlocked()) return
    const r = rt.current
    const s = useRadio.getState()
    let a = xToHz(x, w)
    const pk = r.peak
    if ((s.mode === 'CWU' || s.mode === 'CWL') && pk && pk.db.length > 1) {
      const off = carrierShift(pk.carrierHz, viewCarrier())
      a = nearestPeakHz(pk.db, pk.spanHz / 2, a - off, CW_SNAP_BINS) + off
    }
    sendTune(clickTuneHz(s.mode, vfoNow(), a, currentBand()))
  }

  const currentNotches = (): Notch[] => {
    const r = rt.current
    if (r.pendingNotches && performance.now() < r.pendingNotches.until) return r.pendingNotches.list
    return useRadio.getState().server?.notches ?? []
  }

  const currentBand = (): { lo: number; hi: number } => {
    const r = rt.current
    if (r.pendingFilter && performance.now() < r.pendingFilter.until) {
      return { lo: r.pendingFilter.lo, hi: r.pendingFilter.hi }
    }
    const s = useRadio.getState()
    return { lo: s.filterLow, hi: s.filterHigh }
  }

  const sendFilterBand = (lo: number, hi: number) => {
    // dragging an edge past the window widens it (up to ±24 kHz)
    const cLo = Math.max(-IF_MAX_HALF_HZ, Math.min(IF_MAX_HALF_HZ - 50, lo))
    const cHi = Math.max(cLo + 50, Math.min(IF_MAX_HALF_HZ, hi))
    rt.current.pendingFilter = { lo: cLo, hi: cHi, until: performance.now() + 800 }
    rt.current.dirty = true
    sendDebounced('filter', 'set_filter', roundFilter(cLo, cHi), 35)
  }

  const sendNotches = (list: Notch[], debounced = false) => {
    rt.current.pendingNotches = { list, until: performance.now() + 800 }
    rt.current.dirty = true
    if (debounced) sendDebounced('notch', 'set_notch', { notches: list }, 35)
    else sendCommand('set_notch', { notches: list })
  }

  useEffect(() => {
    const canvas = canvasRef.current
    if (!canvas) return
    const ctx = canvas.getContext('2d')
    if (!ctx) return
    const r = rt.current

    const syncSize = () => {
      const dpr = window.devicePixelRatio || 1
      const w = canvas.clientWidth
      const h = canvas.clientHeight
      if (!w || !h) return
      const W = Math.max(1, Math.round(w * dpr))
      const H = Math.max(1, Math.round(h * dpr))
      if (W === r.devW && H === r.devH && dpr === r.dpr) return
      r.devW = W
      r.devH = H
      r.dpr = dpr
      canvas.width = W
      canvas.height = H
      const g = ctx.createLinearGradient(0, 0, 0, H)
      g.addColorStop(0, 'rgba(56,189,248,0.34)')
      g.addColorStop(1, 'rgba(56,189,248,0.03)')
      r.grad = g
      r.dirty = true
    }

    const onFrame = (f: SpectrumFrame) => {
      r.frame = f
      if (f.pan) {
        if (r.dbm.length !== f.width) r.dbm = new Float32Array(f.width)
        const k = (f.maxDb - f.minDb) / 255
        for (let i = 0; i < f.width; i++) r.dbm[i] = f.minDb + f.pan[i] * k
        r.frameCarrier = f.centerHz
        const now = performance.now()
        const fall = (PEAK_DECAY_DB_S * Math.min(1000, now - r.lastFrameAt)) / 1000
        // the trace moves with the tuning; the TX leak is not a peak
        r.peak = foldPeak(r.peak, r.dbm, f.centerHz, f.spanHz, now, PEAK_HOLD_MS, fall, !f.tx)
        r.lastFrameAt = now
      }
      r.dirty = true
    }

    const unsubBus = ifSpectrumBus.subscribe(onFrame)
    const unsubRadio = useRadio.subscribe((s, p) => {
      if (
        s.mode !== p.mode ||
        s.filterLow !== p.filterLow ||
        s.filterHigh !== p.filterHigh ||
        s.vfoA !== p.vfoA ||
        s.ritOn !== p.ritOn ||
        s.ritHz !== p.ritHz ||
        s.rx?.NotchesEnabled !== p.rx?.NotchesEnabled ||
        s.server?.notches !== p.server?.notches
      ) {
        r.dirty = true
      }
    })
    const unsubDisplay = useDisplay.subscribe((d, p) => {
      if (d.panLowDb !== p.panLowDb || d.panHighDb !== p.panHighDb) r.dirty = true
    })
    const ro = new ResizeObserver(syncSize)
    ro.observe(canvas)
    syncSize()

    const draw = () => {
      const w = r.devW
      const h = r.devH
      const dpr = r.dpr
      if (!w || !h) return
      const s = useRadio.getState()
      const d = useDisplay.getState()
      const band0 = currentBand()
      viewHalf = ifHalfSpan(band0.lo, band0.hi) // the window follows the filter at once
      const fh = (r.frame?.spanHz ?? 2 * viewHalf) / 2 // the frame's own window
      const view = viewCarrier()
      const offF = carrierShift(r.frameCarrier, view) // the frame, moved to the view
      const offC = carrierShift(carrierNow(), view) // the passband (≠ 0 while dragged)
      const band = { lo: band0.lo + offC, hi: band0.hi + offC }
      const maxK = Math.floor(viewHalf / 1000)
      const tickK = maxK > 12 ? 2 : 1 // grid
      const labelK = maxK > 12 ? 4 : 2
      const lowDb = d.panLowDb
      const highDb = d.panHighDb
      const range = Math.max(1, highDb - lowDb)
      const axisH = Math.round(14 * dpr)
      const plotH = Math.max(1, h - axisH)
      const yOf = (db: number) => ((highDb - db) / range) * plotH

      ctx.fillStyle = '#060a13'
      ctx.fillRect(0, 0, w, h)

      // Horizontal dB grid & vertical 1 kHz ticks
      ctx.strokeStyle = 'rgba(148,163,184,0.13)'
      ctx.lineWidth = 1
      ctx.beginPath()
      const stepDb = range > 80 ? 20 : 10
      for (let db = Math.ceil(lowDb / stepDb) * stepDb; db <= highDb; db += stepDb) {
        const y = Math.round(yOf(db)) + 0.5
        ctx.moveTo(0, y)
        ctx.lineTo(w, y)
      }
      for (let khz = -maxK + tickK; khz < maxK; khz += tickK) {
        const x = Math.round(hzToX(khz * 1000, w)) + 0.5
        ctx.moveTo(x, 0)
        ctx.lineTo(x, plotH)
      }
      ctx.stroke()

      // Emphasized 0 Hz carrier reference
      const xZero = Math.round(hzToX(offC, w)) + 0.5
      ctx.strokeStyle = 'rgba(250,204,21,0.45)'
      ctx.lineWidth = Math.max(1, dpr)
      ctx.beginPath()
      ctx.moveTo(xZero, 0)
      ctx.lineTo(xZero, plotH)
      ctx.stroke()

      // Shaded RX passband
      const xLo = hzToX(band.lo, w)
      const xHi = hzToX(band.hi, w)
      ctx.fillStyle = 'rgba(56,189,248,0.16)'
      ctx.fillRect(xLo, 0, Math.max(2, xHi - xLo), plotH)
      ctx.strokeStyle = 'rgba(125,211,252,0.8)'
      ctx.lineWidth = Math.max(1, dpr)
      ctx.beginPath()
      ctx.moveTo(Math.round(xLo) + 0.5, 0)
      ctx.lineTo(Math.round(xLo) + 0.5, plotH)
      ctx.moveTo(Math.round(xHi) + 0.5, 0)
      ctx.lineTo(Math.round(xHi) + 0.5, plotH)
      ctx.stroke()

      // Manual notches
      const nEnabled = s.rx?.NotchesEnabled ?? true
      const notches = currentNotches()
      for (const n of notches) {
        const axHz = n.FreqHz - view
        if (axHz + n.WidthHz / 2 < -viewHalf || axHz - n.WidthHz / 2 > viewHalf) continue
        const nx0 = hzToX(axHz - n.WidthHz / 2, w)
        const nx1 = hzToX(axHz + n.WidthHz / 2, w)
        const nw = Math.max(3 * dpr, nx1 - nx0)
        const nx = (nx0 + nx1) * 0.5 - nw * 0.5
        ctx.fillStyle = n.Active && nEnabled ? 'rgba(244,63,94,0.34)' : 'rgba(148,163,184,0.22)'
        ctx.fillRect(nx, 0, nw, plotH)
        ctx.fillStyle = n.Active && nEnabled ? '#fb7185' : '#94a3b8'
        ctx.fillRect(nx, 0, nw, 3 * dpr)
      }

      // Spectrum curve
      if (r.frame?.pan && r.dbm.length > 1) {
        const n = r.dbm.length
        ctx.beginPath()
        let firstX = 0
        let lastX = 0
        for (let i = 0; i < n; i++) {
          const hz = -fh + ((i + 0.5) / n) * 2 * fh + offF
          const x = hzToX(hz, w)
          const y = Math.min(plotH, Math.max(0, yOf(r.dbm[i])))
          if (i === 0) {
            firstX = x
            ctx.moveTo(x, y)
          } else {
            ctx.lineTo(x, y)
          }
          lastX = x
        }
        ctx.strokeStyle = '#7dd3fc'
        ctx.lineWidth = Math.max(1, dpr * 1.1)
        ctx.stroke()
        if (r.grad) {
          ctx.lineTo(lastX, plotH)
          ctx.lineTo(firstX, plotH)
          ctx.closePath()
          ctx.fillStyle = r.grad
          ctx.fill()
        }
        // Peak hold (amber): how far the signal reached over the last second,
        // to set the filter edges to it
        const pk = r.peak
        if (pk && pk.db.length === n) {
          const offP = carrierShift(pk.carrierHz, view)
          const ph = pk.spanHz / 2
          ctx.beginPath()
          for (let i = 0; i < n; i++) {
            const x = hzToX(-ph + ((i + 0.5) / n) * 2 * ph + offP, w)
            const y = Math.min(plotH, Math.max(0, yOf(pk.db[i])))
            if (i === 0) ctx.moveTo(x, y)
            else ctx.lineTo(x, y)
          }
          ctx.strokeStyle = 'rgba(251,191,36,0.9)'
          ctx.lineWidth = Math.max(1, dpr * 1.2)
          ctx.stroke()
        }
      }

      // Bottom frequency axis
      ctx.fillStyle = '#0b1120'
      ctx.fillRect(0, plotH, w, axisH)
      ctx.strokeStyle = 'rgba(148,163,184,0.25)'
      ctx.lineWidth = 1
      ctx.beginPath()
      ctx.moveTo(0, plotH + 0.5)
      ctx.lineTo(w, plotH + 0.5)
      ctx.stroke()
      ctx.font = `${9.5 * dpr}px ui-monospace, Consolas, monospace`
      ctx.fillStyle = 'rgba(203,213,225,0.8)'
      ctx.textBaseline = 'middle'
      for (let khz = -maxK; khz <= maxK; khz += labelK) {
        const x = hzToX(khz * 1000, w)
        ctx.textAlign = khz === -maxK ? 'left' : khz === maxK ? 'right' : 'center'
        const tx = khz === -maxK ? 3 * dpr : khz === maxK ? w - 3 * dpr : x
        ctx.fillText(khz > 0 ? `+${khz}k` : khz === 0 ? '0' : `${khz}k`, tx, plotH + axisH * 0.55)
      }

      // Hover readout
      if (r.cursor && r.cursor.y <= plotH) {
        const cx = r.cursor.x * dpr
        const cy = r.cursor.y * dpr
        ctx.strokeStyle = 'rgba(241,245,249,0.4)'
        ctx.setLineDash([3 * dpr, 3 * dpr])
        ctx.beginPath()
        ctx.moveTo(Math.round(cx) + 0.5, 0)
        ctx.lineTo(Math.round(cx) + 0.5, plotH)
        ctx.stroke()
        ctx.setLineDash([])
        const aView = xToHz(r.cursor.x, canvas.clientWidth)
        const aHz = Math.round(aView - offC) // from the carrier
        let dbTxt = ''
        if (r.dbm.length > 0) {
          const idx = Math.floor(((aView - offF + fh) / (2 * fh)) * r.dbm.length)
          if (idx >= 0 && idx < r.dbm.length) dbTxt = ` · ${r.dbm[idx].toFixed(1)} dBm`
        }
        const label = `${fmtRf(view + aView)} · ${aHz >= 0 ? '+' : ''}${aHz} Hz${dbTxt}`
        ctx.font = `${10.5 * dpr}px ui-monospace, Consolas, monospace`
        const tw = ctx.measureText(label).width + 8 * dpr
        const lx = Math.min(Math.max(4 * dpr, cx + 6 * dpr), w - tw - 4 * dpr)
        const ly = Math.max(10 * dpr, cy - 10 * dpr)
        ctx.fillStyle = 'rgba(2,6,23,0.85)'
        ctx.fillRect(lx, ly - 8 * dpr, tw, 15 * dpr)
        ctx.fillStyle = '#f8fafc'
        ctx.textAlign = 'left'
        ctx.textBaseline = 'middle'
        ctx.fillText(label, lx + 4 * dpr, ly)
      }
    }

    // same loop as the panafall: rAF, plus a stand-by timer while unfocused
    const stopLoop = startFrameLoop(() => {
      if (r.dirty) {
        r.dirty = false
        draw()
      }
    })
    return () => {
      stopLoop()
      unsubBus()
      unsubRadio()
      unsubDisplay()
      ro.disconnect()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Wheel adjusts notch width under pointer (non-passive so page stays still)
  useEffect(() => {
    const canvas = canvasRef.current
    if (!canvas) return
    const onWheel = (e: WheelEvent) => {
      const rect = canvas.getBoundingClientRect()
      const x = e.clientX - rect.left
      const axHz = xToHz(x, rect.width)
      const list = currentNotches()
      const hit = list.findIndex((n) => {
        const nAx = n.FreqHz - viewCarrier()
        return Math.abs(nAx - axHz) <= Math.max(n.WidthHz / 2, 120)
      })
      if (hit < 0) return
      e.preventDefault()
      const delta = e.deltaY < 0 ? 20 : -20
      const next = list.map((n, i) => (i === hit ? { ...n, WidthHz: Math.max(40, Math.min(1000, n.WidthHz + delta)) } : n))
      sendNotches(next, true)
    }
    canvas.addEventListener('wheel', onWheel, { passive: false })
    return () => canvas.removeEventListener('wheel', onWheel)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const hitTest = (xCss: number, widthCss: number) => {
    const axHz = xToHz(xCss, widthCss)
    const notches = currentNotches()
    for (let i = 0; i < notches.length; i++) {
      const n = notches[i]
      const nAx = n.FreqHz - viewCarrier()
      const nx = hzToX(nAx, widthCss)
      const nwPx = Math.max(10, (n.WidthHz / (2 * viewHalf)) * widthCss)
      if (Math.abs(xCss - nx) <= nwPx * 0.5 + 3) {
        return { type: 'notch' as const, index: i }
      }
    }
    const band = currentBand()
    const xLo = hzToX(band.lo, widthCss)
    const xHi = hzToX(band.hi, widthCss)
    if (Math.abs(xCss - xLo) <= EDGE_GRAB_PX) return { type: 'edge-lo' as const }
    if (Math.abs(xCss - xHi) <= EDGE_GRAB_PX) return { type: 'edge-hi' as const }
    if (xCss > xLo && xCss < xHi) return { type: 'pbt' as const, band }
    return { type: 'none' as const, axHz }
  }

  const addNotchAt = (axHz: number) => {
    const s = useRadio.getState()
    const clamped = Math.max(-viewHalf, Math.min(viewHalf, axHz))
    const rf = Math.round(viewCarrier() + clamped)
    const list = currentNotches()
    sendNotches([...list, { FreqHz: rf, WidthHz: 120, Active: true }], false)
    if (!s.rx?.NotchesEnabled) sendCommand('set_dsp', { NotchesEnabled: true })
  }

  const onPointerDown = (e: RPointerEvent<HTMLCanvasElement>) => {
    const canvas = canvasRef.current
    if (!canvas) return
    const rect = canvas.getBoundingClientRect()
    const x = e.clientX - rect.left
    const hit = hitTest(x, rect.width)

    if (e.button === 2) {
      if (hit.type === 'notch') {
        const next = currentNotches().filter((_, i) => i !== hit.index)
        sendNotches(next, false)
      }
      return
    }
    if (e.button !== 0) return

    if (addNotchRef.current || e.ctrlKey) {
      addNotchAt(xToHz(x, rect.width))
      if (addNotchRef.current) setAddNotchMode(false)
      return
    }

    canvas.setPointerCapture(e.pointerId)
    if (hit.type === 'notch') {
      rt.current.drag = { kind: 'notch', index: hit.index }
    } else if (hit.type === 'edge-lo' || hit.type === 'edge-hi') {
      rt.current.drag = { kind: hit.type }
    } else if (hit.type === 'pbt' && e.shiftKey) {
      rt.current.drag = { kind: 'pbt', startX: x, origLo: hit.band.lo, origHi: hit.band.hi }
    } else if (hit.type === 'pbt') {
      rt.current.drag = { kind: 'tune', startX: x, vfo0: vfoNow(), moved: false }
    } else {
      rt.current.drag = { kind: 'click', startX: x, moved: false }
    }
  }

  const onPointerMove = (e: RPointerEvent<HTMLCanvasElement>) => {
    const canvas = canvasRef.current
    if (!canvas) return
    const rect = canvas.getBoundingClientRect()
    const x = e.clientX - rect.left
    const y = e.clientY - rect.top
    const r = rt.current
    r.cursor = { x, y }
    r.dirty = true

    const d = r.drag
    if (!d) {
      if (addNotchRef.current || e.ctrlKey) {
        canvas.style.cursor = 'cell'
        return
      }
      const hit = hitTest(x, rect.width)
      canvas.style.cursor =
        hit.type === 'edge-lo' || hit.type === 'edge-hi'
          ? 'ew-resize'
          : hit.type === 'notch' || hit.type === 'pbt'
            ? 'grab'
            : 'crosshair'
      return
    }

    const axHz = Math.max(-IF_MAX_HALF_HZ, Math.min(IF_MAX_HALF_HZ, Math.round(xToHz(x, rect.width) / 10) * 10))
    if (d.kind === 'edge-lo') {
      const band = currentBand()
      sendFilterBand(Math.min(axHz, band.hi - 50), band.hi)
    } else if (d.kind === 'edge-hi') {
      const band = currentBand()
      sendFilterBand(band.lo, Math.max(axHz, band.lo + 50))
    } else if (d.kind === 'pbt') {
      const deltaHz = Math.round((((x - d.startX) / Math.max(1, rect.width)) * 2 * viewHalf) / 10) * 10
      const width = d.origHi - d.origLo
      const nLo = Math.max(-IF_MAX_HALF_HZ, Math.min(IF_MAX_HALF_HZ - width, d.origLo + deltaHz))
      sendFilterBand(nLo, nLo + width)
    } else if (d.kind === 'notch') {
      const rf = Math.round(viewCarrier() + axHz)
      const list = currentNotches()
      const next = list.map((n, i) => (i === d.index ? { ...n, FreqHz: rf } : n))
      sendNotches(next, true)
    } else if (d.kind === 'tune') {
      // the signals stay put (view held at the old carrier), the passband
      // follows the pointer and VFO A follows it
      if (!d.moved) {
        if (Math.abs(x - d.startX) < CLICK_PX) return
        if (tuneBlocked()) {
          r.drag = null
          return
        }
        d.moved = true
        r.anchor = carrierNow()
        canvas.style.cursor = 'grabbing'
      }
      const deltaHz = Math.round((((x - d.startX) / Math.max(1, rect.width)) * 2 * viewHalf) / 10) * 10
      sendTune(d.vfo0 + deltaHz)
    } else if (Math.abs(x - d.startX) >= CLICK_PX) {
      d.moved = true // a drag off the passband is not a click
    }
  }

  const endDrag = () => {
    const r = rt.current
    r.drag = null
    if (r.anchor != null) {
      r.anchor = null // the view centres on the new carrier
      r.dirty = true
    }
  }

  const onPointerUp = (e: RPointerEvent<HTMLCanvasElement>) => {
    const d = rt.current.drag
    const canvas = canvasRef.current
    if (canvas && (d?.kind === 'click' || d?.kind === 'tune') && !d.moved) {
      const rect = canvas.getBoundingClientRect()
      clickTune(e.clientX - rect.left, rect.width)
    }
    endDrag()
    if (canvas?.hasPointerCapture(e.pointerId)) canvas.releasePointerCapture(e.pointerId)
  }

  return (
    <div className="flex min-w-0 flex-col rounded-lg border border-slate-800 bg-slate-950/70 p-1.5" data-testid="if-spectrum">
      <div className="mb-1 flex flex-wrap items-center gap-1 text-[11px]">
        <span className="font-mono text-slate-400">
          IF {mode} · BW {bwHz >= 1000 ? `${(bwHz / 1000).toFixed(1)}k` : `${bwHz} Hz`}
        </span>
        {toolbar}
        <Pill
          on={addNotchMode}
          tone="amber"
          onClick={() => setAddNotchMode(!addNotchMode)}
          className="ml-auto px-1.5 py-0.5 text-[10px]"
          title="Click the spectrum (or Ctrl+click it) to add a manual notch"
          testId="if-add-notch"
        >
          + Notch
        </Pill>
        <Pill
          on={notchesEnabled}
          tone="rose"
          onClick={() => sendCommand('set_dsp', { NotchesEnabled: !notchesEnabled })}
          className="px-1.5 py-0.5 text-[10px]"
          title="Notch filters on / off"
          testId="if-notch-toggle"
        >
          Notch ({notchCount})
        </Pill>
        {notchCount > 0 && (
          <Pill
            onClick={() => sendNotches([], false)}
            className="px-1.5 py-0.5 text-[10px]"
            title="Remove all manual notches"
            testId="if-notch-clear"
          >
            Clear
          </Pill>
        )}
      </div>
      <canvas
        ref={canvasRef}
        className="h-[140px] w-full touch-none select-none rounded border border-slate-800/80"
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerUp}
        onPointerCancel={endDrag}
        onPointerLeave={() => {
          rt.current.cursor = null
          rt.current.dirty = true
        }}
        onContextMenu={(e) => e.preventDefault()}
        title="Click = tune VFO A there (CW: onto the signal, at the pitch) · drag the passband = tune · Shift+drag = shift the passband (PBT) · drag an edge = width · Ctrl+click = add a notch · wheel on a notch = its width · right click = remove the notch"
        data-testid="if-canvas"
      />
    </div>
  )
}
