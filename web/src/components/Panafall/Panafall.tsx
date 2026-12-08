// SPDX-License-Identifier: GPL-2.0-or-later
// Panadapter (Canvas 2D) + waterfall (WebGL2) with Thetis-style mouse
// handling. Spectrum frames never pass through React state: they queue
// on spectrumBus, upload to WebGL inside dirty-gated requestAnimationFrame,
// and draw directly using cached 2D contexts & gradients.

import { useEffect, useRef, useState, type PointerEvent as RPointerEvent } from 'react'
import { spectrumBus, type SpectrumFrame } from '../../net/spectrum.ts'
import { sendCoalesced, sendCommand, sendDebounced } from '../../net/session.ts'
import { useRadio, type RadioStore } from '../../store/radioStore.ts'
import { DEFAULT_SPLIT, useDisplay } from '../../store/displayStore.ts'
import { AXIS_CSS_PX, PeakHold, RULER_CSS_PX, drawPanadapter, drawWaterfallOverlay, type Cursor, type Marks, type SpectrumLine } from './draw.ts'
import { NoiseFloorEstimator, autoWaterfallRange } from './noiseFloor.ts'
import { MAX_ZOOM, clampSpectrum, freqToX, hzPerPx, snapHz, viewFor, xToFreq, zoomAround, type FreqView } from './scale.ts'
import { WaterfallGL } from './WaterfallGL.ts'
import { FramePacer } from './pacer.ts'
import { startFrameLoop } from './frameLoop.ts'
import { RowCombiner, TraceAverager } from './averaging.ts'
import { tuneBlocked } from '../../store/vfoLock.ts'
import PanafallToolbar, { type PanafallFps } from './PanafallToolbar.tsx'

const SPLIT_CSS_PX = 6
const EDGE_GRAB_CSS_PX = 6
const LSB_MODES = new Set(['LSB', 'CWL', 'DIGL'])
const NF_TX_HOLD_MS = 1500
const JANK_MS = 50

type DragMode =
  | { kind: 'pending'; x0: number; y0: number; button: number }
  | { kind: 'drag'; lastX: number }
  | { kind: 'filter'; edge: 'lo' | 'hi' }
  | { kind: 'axis-shift'; lastY: number }
  | { kind: 'axis-stretch'; lastY: number }
  | { kind: 'split' }

interface Pending<T> {
  v: T
  until: number
}

interface QueuedFrame {
  frame: SpectrumFrame
  timeMs: number // arrival (wall clock) for the waterfall time labels
}

interface Runtime {
  gl: WaterfallGL | null
  panCtx: CanvasRenderingContext2D | null
  ovCtx: CanvasRenderingContext2D | null
  fillGrad: CanvasGradient | null
  nf: NoiseFloorEstimator
  peak: PeakHold
  line: SpectrumLine | null
  lineBuf: Float32Array
  peakLine: SpectrumLine | null
  lastCenter: number
  /** No noise-floor tracking until then (TX and the T/R recovery after it). */
  nfHoldUntil: number
  cursor: Cursor | null
  drag: DragMode | null
  cssW: number
  cssH: number
  panH: number // css px
  devW: number
  devPanH: number
  devWfH: number
  dpr: number
  cols: Float32Array
  peakCols: Float32Array
  spec: Pending<{ zoom: number; panHz: number }> | null
  vfo: Pending<{ vfo: 'a' | 'b'; hz: number }> | null
  filter: Pending<{ low: number; high: number }> | null
  /** Playout buffer: frames are shown on a steady clock, not as they land. */
  pacer: FramePacer<QueuedFrame>
  /** Waterfall speed: rows built from N frames (displayStore.wfSpeed / wfAvg). */
  rows: RowCombiner
  /** Panadapter trace averaging (displayStore.panAvgMs). */
  avg: TraceAverager
  dirty: boolean
  draws: number
  frames: number
  fps: number
  dataFps: number
  lastFpsT: number
}

function live<T>(p: Pending<T> | null, now: number): T | null {
  return p && now < p.until ? p.v : null
}

export default function Panafall() {
  const areaRef = useRef<HTMLDivElement>(null)
  const panRef = useRef<HTMLCanvasElement>(null)
  const glRef = useRef<HTMLCanvasElement>(null)
  const ovRef = useRef<HTMLCanvasElement>(null)
  const splitRef = useRef<HTMLDivElement>(null)
  const wfBoxRef = useRef<HTMLDivElement>(null)
  const [glError, setGlError] = useState<string | null>(null)
  const [fps, setFps] = useState<PanafallFps>({ draw: 0, data: 0, gapMs: 0, janks: 0, drawMs: 0, timer: 0, focused: true, pacer: null })
  const rt = useRef<Runtime>({
    gl: null,
    panCtx: null,
    ovCtx: null,
    fillGrad: null,
    nf: new NoiseFloorEstimator(),
    peak: new PeakHold(),
    line: null,
    lineBuf: new Float32Array(0),
    peakLine: null,
    lastCenter: Number.NaN,
    nfHoldUntil: 0,
    cursor: null,
    drag: null,
    cssW: 0,
    cssH: 0,
    panH: 0,
    devW: 0,
    devPanH: 0,
    devWfH: 0,
    dpr: 1,
    cols: new Float32Array(1),
    peakCols: new Float32Array(1),
    spec: null,
    vfo: null,
    filter: null,
    pacer: new FramePacer<QueuedFrame>(),
    rows: new RowCombiner(),
    avg: new TraceAverager(),
    dirty: true,
    draws: 0,
    frames: 0,
    fps: 0,
    dataFps: 0,
    lastFpsT: 0,
  })

  // ---- view / marks derived from the stores (called per animation frame) ----

  const currentView = (s: RadioStore, now: number): FreqView | null => {
    const st = s.server
    if (!st) return null
    const r = rt.current
    const full = st.full_span_hz || r.line?.spanHz || 192000
    const sp = live(r.spec, now) ?? { zoom: st.spectrum?.zoom ?? 1, panHz: st.spectrum?.pan_hz ?? 0 }
    let nco = st.center_hz
    const pv = live(r.vfo, now)
    if (pv && !st.ctun && pv.vfo === 'a') nco = pv.hz // non-CTUN: the NCO follows VFO A
    // The view follows the VFO at once; every row and trace carries the
    // frequency of its own IQ, and the server sends no waterfall row smeared
    // by a retune, so old signals shift exactly with the tuning.
    return viewFor(nco, full, sp.zoom, sp.panHz)
  }

  const currentMarks = (s: RadioStore, now: number): Marks => {
    const r = rt.current
    const pv = live(r.vfo, now)
    const pf = live(r.filter, now)
    const tx = s.txAudio
    const lsb = LSB_MODES.has(s.mode)
    const tl = tx ? tx.FilterLow : 150
    const th = tx ? tx.FilterHigh : 2850
    return {
      vfoA: pv?.vfo === 'a' ? pv.hz : s.vfoA,
      vfoB: pv?.vfo === 'b' ? pv.hz : s.vfoB,
      split: s.split,
      rx2: s.server?.rx2_enabled && s.server.rx2 ? { low: s.server.rx2.FilterLow, high: s.server.rx2.FilterHigh } : null,
      ctun: s.ctun,
      rxLow: pf?.low ?? s.filterLow,
      rxHigh: pf?.high ?? s.filterHigh,
      txLow: lsb ? -th : tl,
      txHigh: lsb ? -tl : th,
      mox: s.mox || s.tune,
      notches: s.server?.notches ?? [],
      rit: s.ritOn ? s.ritHz : 0,
      xit: s.xitOn ? s.xitHz : 0,
    }
  }

  // ---- commands ----

  const activeVfo = (): 'a' | 'b' => (useRadio.getState().activeVfo === 'B' ? 'b' : 'a')

  const vfoHz = (vfo: 'a' | 'b'): number => {
    const pv = live(rt.current.vfo, performance.now())
    if (pv && pv.vfo === vfo) return pv.hz
    const s = useRadio.getState()
    return vfo === 'a' ? s.vfoA : s.vfoB
  }

  const setSpectrum = (zoom: number, panHz: number) => {
    const s = useRadio.getState()
    const full = s.server?.full_span_hz ?? 0
    if (!full) return
    const c = clampSpectrum(full, zoom, panHz)
    rt.current.spec = { v: c, until: performance.now() + 1500 }
    rt.current.dirty = true
    sendDebounced('spectrum', 'set_spectrum', { zoom: c.zoom, pan_hz: c.panHz }, 50)
  }

  const tuneTo = (hz: number) => {
    if (tuneBlocked()) return
    const vfo = activeVfo()
    const f = Math.round(Math.max(10_000, Math.min(60_000_000, hz)))
    rt.current.vfo = { v: { vfo, hz: f }, until: performance.now() + 800 }
    rt.current.dirty = true
    sendCoalesced('vfo', 'set_freq', { vfo, hz: f }, 20)
    // CTUN + zoom: keep the tuned VFO inside the window
    const s = useRadio.getState()
    const st = s.server
    if (st && st.ctun && vfo === 'a') {
      const now = performance.now()
      const v = currentView(s, now)
      const sp = live(rt.current.spec, now) ?? { zoom: st.spectrum.zoom, panHz: st.spectrum.pan_hz }
      if (v && sp.zoom > 1) {
        const margin = v.spanHz * 0.05
        if (f < v.centerHz - v.spanHz / 2 + margin || f > v.centerHz + v.spanHz / 2 - margin) {
          setSpectrum(sp.zoom, f - st.center_hz)
        }
      }
    }
  }

  const setFilter = (low: number, high: number) => {
    rt.current.filter = { v: { low, high }, until: performance.now() + 800 }
    rt.current.dirty = true
    sendDebounced('filter', 'set_filter', { low, high }, 40)
  }

  const zoomTo = (targetZoom: number, cursorHz?: number, cursorFrac?: number) => {
    const s = useRadio.getState()
    const st = s.server
    if (!st) return
    const now = performance.now()
    const v = currentView(s, now)
    if (!v) return
    const z = Math.min(MAX_ZOOM, Math.max(1, targetZoom))
    if (z <= 1.0001) {
      setSpectrum(1, 0)
      return
    }
    const target = cursorHz ?? (Math.abs(s.vfoA - v.centerHz) < v.spanHz / 2 ? s.vfoA : v.centerHz)
    const frac = cursorFrac ?? (target - (v.centerHz - v.spanHz / 2)) / v.spanHz
    const n = zoomAround(st.center_hz, st.full_span_hz, z, target, frac)
    setSpectrum(n.zoom, n.panHz)
  }

  const zoomBy = (factor: number, cursorHz?: number, cursorFrac?: number) => {
    const s = useRadio.getState()
    const st = s.server
    if (!st) return
    const now = performance.now()
    const sp = live(rt.current.spec, now) ?? { zoom: st.spectrum.zoom, panHz: st.spectrum.pan_hz }
    zoomTo(sp.zoom * factor, cursorHz, cursorFrac)
  }

  // ---- layout ----

  const layout = () => {
    const area = areaRef.current
    const pan = panRef.current
    const gl = glRef.current
    const ov = ovRef.current
    const split = splitRef.current
    const box = wfBoxRef.current
    if (!area || !pan || !gl || !ov || !split || !box) return
    const r = rt.current
    const dpr = window.devicePixelRatio || 1
    const w = area.clientWidth
    const h = area.clientHeight
    const frac = Math.min(0.9, Math.max(0.1, useDisplay.getState().splitFrac))
    const panH = Math.round((h - SPLIT_CSS_PX) * frac)
    const wfH = Math.max(0, h - SPLIT_CSS_PX - panH)
    const W = Math.max(1, Math.round(w * dpr))
    const devPanH = Math.max(1, Math.round(panH * dpr))
    const devWfH = Math.max(1, Math.round(wfH * dpr))
    if (W === r.devW && devPanH === r.devPanH && devWfH === r.devWfH && dpr === r.dpr && panH === r.panH) {
      return
    }
    r.cssW = w
    r.cssH = h
    r.panH = panH
    r.dpr = dpr
    r.devW = W
    r.devPanH = devPanH
    r.devWfH = devWfH
    pan.style.height = `${panH}px`
    split.style.top = `${panH}px`
    box.style.top = `${panH + SPLIT_CSS_PX}px`
    box.style.height = `${wfH}px`
    pan.width = W
    pan.height = devPanH
    gl.width = W
    gl.height = devWfH
    ov.width = W
    ov.height = devWfH
    r.cols = new Float32Array(W)
    r.peakCols = new Float32Array(W)
    if (!r.panCtx) r.panCtx = pan.getContext('2d')
    if (!r.ovCtx) r.ovCtx = ov.getContext('2d')
    if (r.panCtx) {
      const plotH = Math.max(1, devPanH - Math.round(RULER_CSS_PX * dpr))
      const grad = r.panCtx.createLinearGradient(0, 0, 0, plotH)
      grad.addColorStop(0, 'rgba(56,189,248,0.38)')
      grad.addColorStop(1, 'rgba(56,189,248,0.02)')
      r.fillGrad = grad
    }
    r.dirty = true
  }

  // ---- mount: renderer, frame subscription, rAF loop ----

  useEffect(() => {
    const r = rt.current
    try {
      r.gl = new WaterfallGL(glRef.current!, 1024)
      r.gl.setPalette(useDisplay.getState().palette)
    } catch (e) {
      setGlError((e as Error).message)
    }
    r.panCtx = panRef.current?.getContext('2d') ?? null
    r.ovCtx = ovRef.current?.getContext('2d') ?? null
    let dbmBuf = new Float32Array(0)

    // every waterfall frame goes through the row combiner (speed / averaging)
    const pushRow = (f: SpectrumFrame, timeMs: number) => {
      const d = useDisplay.getState()
      r.rows.configure(d.wfSpeed, d.wfAvg)
      const row = r.rows.add(f, timeMs)
      if (row) r.gl?.push(row.frame, row.timeMs)
    }
    const onFrame = (f: SpectrumFrame) => {
      r.frames++
      if (document.visibilityState === 'hidden') {
        // nothing is painted and timers are throttled while hidden: write
        // the rows as they land so the history has no holes when it returns
        if (f.wf) pushRow(f, Date.now())
        show(f)
        return
      }
      r.pacer.push({ frame: f, timeMs: Date.now() }, performance.now()) // keep !f.wf frames ordered too
    }
    const onVisibility = () => {
      if (document.visibilityState === 'hidden') {
        for (const q of r.pacer.drain()) pushRow(q.frame, q.timeMs)
      }
      r.dirty = true
    }
    document.addEventListener('visibilitychange', onVisibility)
    // show updates the trace / noise floor for a frame as it is displayed, so
    // the panadapter and the waterfall row move together
    const show = (f: SpectrumFrame) => {
      const now = Date.now()
      r.dirty = true
      if (!f.pan) return
      if (dbmBuf.length !== f.width) dbmBuf = new Float32Array(f.width)
      const k = (f.maxDb - f.minDb) / 255
      for (let i = 0; i < f.width; i++) dbmBuf[i] = f.minDb + f.pan[i] * k
      if (Number.isFinite(r.lastCenter) && Math.abs(f.centerHz - r.lastCenter) > 50_000) r.nf.triggerFastAttack(now)
      r.lastCenter = f.centerHz
      const raw = { dbm: dbmBuf, centerHz: f.centerHz, spanHz: f.spanHz }
      // like Thetis: no noise-floor tracking on TX, nor right after it while
      // the T/R relays (HL2, external amplifier) settle: a dip there would
      // pull the floor down and wash the waterfall out for seconds
      if (f.tx) r.nfHoldUntil = now + NF_TX_HOLD_MS
      // The trace and the peak hold follow every frame, also while the
      // panorama is dragged (frames without a waterfall row: their FFT window
      // spans the retune, signals look wider). Only the noise floor waits for
      // clean frames, so a drag does not pull the waterfall levels around.
      const clean = f.wf != null || f.tx
      if (now >= r.nfHoldUntil) {
        if (clean) r.nf.update(dbmBuf, now)
      } else r.nf.touch(now)
      const d = useDisplay.getState()
      // peak hold reads the raw frames, the trace may be averaged
      r.peakLine = d.peakHold ? r.peak.update(raw, now, d.peakHoldMs, d.peakDecayDbS) : null
      const t = r.avg.update(dbmBuf, f.centerHz, f.spanHz, f.tx, now, d.panAvgMs)
      if (r.lineBuf.length !== t.length) r.lineBuf = new Float32Array(t.length)
      r.lineBuf.set(t) // dbmBuf is reused by the next frame
      r.line = { dbm: r.lineBuf, centerHz: f.centerHz, spanHz: f.spanHz }
    }
    const unsubBus = spectrumBus.subscribe(onFrame)

    const unsubRadio = useRadio.subscribe((s, p) => {
      if (s.band !== p.band || s.lnaDb !== p.lnaDb) r.nf.triggerFastAttack(Date.now())
      if (
        s.vfoA !== p.vfoA ||
        s.vfoB !== p.vfoB ||
        s.centerHz !== p.centerHz ||
        s.mode !== p.mode ||
        s.filterLow !== p.filterLow ||
        s.filterHigh !== p.filterHigh ||
        s.split !== p.split ||
        s.rxHz !== p.rxHz ||
        s.txHz !== p.txHz ||
        s.ctun !== p.ctun ||
        s.mox !== p.mox ||
        s.tune !== p.tune ||
        s.bandplan !== p.bandplan ||
        s.server?.notches !== p.server?.notches ||
        s.server?.spectrum !== p.server?.spectrum ||
        s.server?.rx2_enabled !== p.server?.rx2_enabled ||
        s.server?.rx2 !== p.server?.rx2
      ) {
        r.dirty = true
      }
    })
    const unsubDisplay = useDisplay.subscribe((d, p) => {
      if (d.palette !== p.palette) r.gl?.setPalette(d.palette)
      if (d.splitFrac !== p.splitFrac) layout()
      r.dirty = true
    })

    const ro = new ResizeObserver(() => layout())
    ro.observe(areaRef.current!)
    layout()

    // requestAnimationFrame drives the loop; a stand-by timer covers rAF
    // stalls while the window is visible but unfocused (frameLoop.ts).
    let lastTick = 0
    let maxGap = 0
    let janks = 0
    let drawCost = 0
    let drawN = 0
    let timerTicks = 0
    const tick = (now: number) => {
      if (lastTick > 0) {
        const gap = now - lastTick
        if (gap > maxGap) maxGap = gap
        if (gap > JANK_MS) janks++
      }
      lastTick = now
      const due = r.pacer.take(now)
      if (due.length > 0) {
        // every row goes into the waterfall; the trace, noise floor and peak
        // hold only need the newest frame (several are due after a stall)
        for (let i = 0; i < due.length; i++) {
          if (due[i].frame.tx) r.nfHoldUntil = Date.now() + NF_TX_HOLD_MS
          if (due[i].frame.wf) pushRow(due[i].frame, due[i].timeMs)
        }
        show(due[due.length - 1].frame)
      }
      if (r.dirty) {
        r.dirty = false
        const t0 = performance.now()
        draw(now)
        drawCost += performance.now() - t0
        drawN++
      }
      if (now - r.lastFpsT >= 1000) {
        const dt = (now - r.lastFpsT) / 1000
        r.fps = r.lastFpsT ? r.draws / dt : 0
        r.dataFps = r.lastFpsT ? r.frames / dt : 0
        r.draws = 0
        r.frames = 0
        r.lastFpsT = now
        setFps({
          draw: Math.round(r.fps),
          data: Math.round(r.dataFps),
          gapMs: Math.round(maxGap),
          janks,
          drawMs: drawN ? drawCost / drawN : 0,
          timer: timerTicks,
          focused: document.hasFocus(),
          pacer: r.pacer.stats(),
        })
        maxGap = drawCost = drawN = timerTicks = janks = 0
      }
    }
    const stopLoop = startFrameLoop((now, fromTimer) => {
      if (fromTimer) timerTicks++
      tick(now)
    })
    ;(globalThis as Record<string, unknown>).__hermesPanafall = r

    return () => {
      stopLoop()
      document.removeEventListener('visibilitychange', onVisibility)
      ro.disconnect()
      unsubBus()
      unsubRadio()
      unsubDisplay()
      r.gl?.dispose()
      r.gl = null
      r.panCtx = null
      r.ovCtx = null
      r.fillGrad = null
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const draw = (now: number) => {
    const r = rt.current
    const pan = panRef.current
    const ov = ovRef.current
    if (!pan || !ov) return
    const s = useRadio.getState()
    const d = useDisplay.getState()
    const view = currentView(s, now)
    const pctx = r.panCtx ?? (r.panCtx = pan.getContext('2d'))
    const octx = r.ovCtx ?? (r.ovCtx = ov.getContext('2d'))
    if (!pctx || !octx) return
    if (!view) {
      pctx.fillStyle = '#060a13'
      pctx.fillRect(0, 0, pan.width, pan.height)
      return
    }
    const nf = Number.isFinite(r.nf.value) ? r.nf.value : null
    const wf = d.wfAuto && nf != null ? autoWaterfallRange(nf, d.wfOffsetDb, d.wfRangeDb) : { lowDb: d.wfLowDb, highDb: d.wfHighDb }
    r.gl?.render(view, wf.lowDb, wf.highDb, [6 / 255, 10 / 255, 19 / 255])
    const marks = currentMarks(s, now)
    let cursorDbm: number | null = null
    if (r.cursor && r.line) {
      const f = xToFreq(r.cursor.x, view, pan.width)
      const n = r.line.dbm.length
      const i = Math.floor(((f - (r.line.centerHz - r.line.spanHz / 2)) / r.line.spanHz) * n)
      if (i >= 0 && i < n) cursorDbm = r.line.dbm[i]
    }
    drawPanadapter({
      ctx: pctx,
      w: pan.width,
      h: pan.height,
      dpr: r.dpr,
      view,
      lowDb: d.panLowDb,
      highDb: d.panHighDb,
      region: s.bandplan?.region ?? 1,
      fillGrad: r.fillGrad,
      line: r.line,
      peak: d.peakHold ? r.peakLine : null,
      noiseFloor: d.showNoiseFloor ? nf : null,
      marks,
      cursor: r.cursor && r.cursor.region === 'pan' ? r.cursor : r.cursor ? { ...r.cursor, region: 'wf' } : null,
      cursorDbm,
      cols: r.cols,
      peakCols: r.peakCols,
    })
    const gl = r.gl
    drawWaterfallOverlay({
      ctx: octx,
      w: ov.width,
      h: ov.height,
      dpr: r.dpr,
      view,
      marks,
      cursor: r.cursor,
      timeOfAge: gl ? (a) => gl.timeOfAge(a) : () => Number.NaN,
      rows: Math.min(gl?.history ?? 0, ov.height),
    })
    r.draws++
  }

  // ---- pointer interaction ----

  const local = (e: { clientX: number; clientY: number }) => {
    const rect = areaRef.current!.getBoundingClientRect()
    const x = e.clientX - rect.left
    const y = e.clientY - rect.top
    const r = rt.current
    const region: 'pan' | 'split' | 'wf' = y < r.panH ? 'pan' : y < r.panH + SPLIT_CSS_PX ? 'split' : 'wf'
    return { x, y, region }
  }

  const filterEdgeAt = (xCss: number): 'lo' | 'hi' | null => {
    const r = rt.current
    const now = performance.now()
    const s = useRadio.getState()
    const v = currentView(s, now)
    if (!v) return null
    const m = currentMarks(s, now)
    const rx = m.vfoA + (m.rit ?? 0) // the passband sits on the RIT frequency
    const lo = freqToX(rx + m.rxLow, v, r.cssW)
    const hi = freqToX(rx + m.rxHigh, v, r.cssW)
    if (Math.abs(xCss - lo) <= EDGE_GRAB_CSS_PX) return 'lo'
    if (Math.abs(xCss - hi) <= EDGE_GRAB_CSS_PX) return 'hi'
    return null
  }

  const freqAtCss = (xCss: number): number | null => {
    const v = currentView(useRadio.getState(), performance.now())
    return v ? xToFreq(xCss, v, rt.current.cssW) : null
  }

  const onPointerDown = (e: RPointerEvent<HTMLDivElement>) => {
    const p = local(e)
    const r = rt.current
    areaRef.current!.setPointerCapture(e.pointerId)
    if (e.button === 2 && e.ctrlKey) {
      toggleNotch(p.x)
      return
    }
    if (p.region === 'split') {
      if (e.button === 2) useDisplay.getState().set({ splitFrac: DEFAULT_SPLIT })
      else r.drag = { kind: 'split' }
      return
    }
    if (p.region === 'pan' && p.x < AXIS_CSS_PX) {
      r.drag = e.button === 2 || e.shiftKey ? { kind: 'axis-stretch', lastY: p.y } : { kind: 'axis-shift', lastY: p.y }
      return
    }
    if (e.button === 0) {
      const edge = p.region === 'pan' && p.y < r.panH - RULER_CSS_PX ? filterEdgeAt(p.x) : null
      if (edge) {
        r.drag = { kind: 'filter', edge }
        return
      }
      r.drag = { kind: 'pending', x0: p.x, y0: p.y, button: 0 }
    }
  }

  const onPointerMove = (e: RPointerEvent<HTMLDivElement>) => {
    const p = local(e)
    const r = rt.current
    const area = areaRef.current!
    r.cursor = p.region === 'split' ? null : { x: p.x * r.dpr, y: (p.region === 'pan' ? p.y : p.y - r.panH - SPLIT_CSS_PX) * r.dpr, region: p.region }
    r.dirty = true
    const d = r.drag
    if (!d) {
      area.style.cursor =
        p.region === 'split'
          ? 'row-resize'
          : p.region === 'pan' && p.x < AXIS_CSS_PX
            ? 'ns-resize'
            : p.region === 'pan' && p.y < r.panH - RULER_CSS_PX && filterEdgeAt(p.x)
              ? 'ew-resize'
              : 'crosshair'
      return
    }
    const s = useRadio.getState()
    switch (d.kind) {
      case 'pending':
        if (Math.abs(p.x - d.x0) > 4) r.drag = { kind: 'drag', lastX: p.x }
        break
      case 'drag': {
        const v = currentView(s, performance.now())
        if (!v) break
        const dHz = -(p.x - d.lastX) * hzPerPx(v, r.cssW)
        d.lastX = p.x
        const st = s.server
        const sp = live(r.spec, performance.now()) ?? { zoom: st?.spectrum.zoom ?? 1, panHz: st?.spectrum.pan_hz ?? 0 }
        if (st && st.ctun && sp.zoom > 1) setSpectrum(sp.zoom, sp.panHz + dHz)
        else tuneTo(vfoHz(activeVfo()) + dHz)
        break
      }
      case 'filter': {
        const f = freqAtCss(p.x)
        if (f == null) break
        const m = currentMarks(s, performance.now())
        const off = Math.max(-12000, Math.min(12000, Math.round((f - m.vfoA - (m.rit ?? 0)) / 10) * 10))
        if (d.edge === 'lo') setFilter(Math.min(off, m.rxHigh - 50), m.rxHigh)
        else setFilter(m.rxLow, Math.max(off, m.rxLow + 50))
        break
      }
      case 'axis-shift': {
        const dd = useDisplay.getState()
        const dy = p.y - d.lastY
        d.lastY = p.y
        const delta = (dy / Math.max(1, r.panH - RULER_CSS_PX)) * (dd.panHighDb - dd.panLowDb)
        dd.set({ panLowDb: dd.panLowDb + delta, panHighDb: dd.panHighDb + delta })
        break
      }
      case 'axis-stretch': {
        const dd = useDisplay.getState()
        const dy = p.y - d.lastY
        d.lastY = p.y
        const mid = (dd.panLowDb + dd.panHighDb) / 2
        const half = Math.max(10, Math.min(100, ((dd.panHighDb - dd.panLowDb) / 2) * Math.exp(dy * 0.01)))
        dd.set({ panLowDb: mid - half, panHighDb: mid + half })
        break
      }
      case 'split': {
        const frac = Math.min(0.9, Math.max(0.1, p.y / Math.max(1, r.cssH)))
        useDisplay.getState().set({ splitFrac: frac })
        break
      }
    }
  }

  const onPointerUp = (e: RPointerEvent<HTMLDivElement>) => {
    const r = rt.current
    const d = r.drag
    r.drag = null
    if (areaRef.current?.hasPointerCapture(e.pointerId)) areaRef.current.releasePointerCapture(e.pointerId)
    if (d?.kind === 'pending') {
      const f = freqAtCss(local(e).x)
      if (f == null) return
      const dd = useDisplay.getState()
      tuneTo(dd.snap ? snapHz(f, dd.stepHz) : f)
    }
  }

  const toggleNotch = (xCss: number) => {
    const s = useRadio.getState()
    const v = currentView(s, performance.now())
    if (!v) return
    const f = xToFreq(xCss, v, rt.current.cssW)
    const list = s.server?.notches ?? []
    const tol = Math.max(6 * hzPerPx(v, rt.current.cssW), 0)
    const hit = list.findIndex((n) => Math.abs(n.FreqHz - f) <= Math.max(n.WidthHz / 2, tol))
    const next = hit >= 0 ? list.filter((_, i) => i !== hit) : [...list, { FreqHz: Math.round(f), WidthHz: 100, Active: true }]
    sendCommand('set_notch', { notches: next })
  }

  // wheel must be non-passive to stop page scrolling
  useEffect(() => {
    const area = areaRef.current!
    const onWheel = (e: WheelEvent) => {
      e.preventDefault()
      const p = local(e)
      const dir = e.deltaY < 0 ? 1 : -1
      if (e.shiftKey) {
        const r = rt.current
        const f = freqAtCss(p.x)
        if (f != null) zoomBy(dir > 0 ? 1.25 : 0.8, f, p.x / Math.max(1, r.cssW))
        return
      }
      const step = useDisplay.getState().stepHz
      tuneTo(snapHz(vfoHz(activeVfo()) + dir * step, step))
    }
    area.addEventListener('wheel', onWheel, { passive: false })
    return () => area.removeEventListener('wheel', onWheel)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden rounded-xl border border-slate-800 bg-[#060a13]" data-testid="panafall">
      <PanafallToolbar fps={fps} onZoom={(f) => zoomBy(f)} onSetZoom={(z) => zoomTo(z)} onZoomReset={() => setSpectrum(1, 0)} />
      <div
        ref={areaRef}
        className="relative min-h-0 flex-1 touch-none select-none"
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerUp}
        onPointerCancel={() => (rt.current.drag = null)}
        onPointerLeave={() => {
          if (!rt.current.drag) {
            rt.current.cursor = null
            rt.current.dirty = true
          }
        }}
        onContextMenu={(e) => e.preventDefault()}
        onDoubleClick={(e) => {
          if (local(e).region === 'split') useDisplay.getState().set({ splitFrac: DEFAULT_SPLIT })
        }}
      >
        <canvas ref={panRef} className="absolute left-0 top-0 w-full" />
        <div ref={splitRef} className="absolute left-0 w-full bg-slate-700/70 hover:bg-sky-600/70" style={{ height: SPLIT_CSS_PX }} title="drag: resize · double / right click: reset" />
        <div ref={wfBoxRef} className="absolute left-0 w-full">
          <canvas ref={glRef} className="absolute inset-0 h-full w-full" />
          <canvas ref={ovRef} className="pointer-events-none absolute inset-0 h-full w-full" />
          {glError && <p className="absolute inset-0 flex items-center justify-center text-sm text-rose-400">Waterfall unavailable: {glError}</p>}
        </div>
      </div>
    </div>
  )
}
