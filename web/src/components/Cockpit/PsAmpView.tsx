// SPDX-License-Identifier: GPL-2.0-or-later
// Thetis AmpView-style PureSignal PA Linearity & Phase plot (magnitude / gain +
// phase vs normalized input drive), driven by WDSP GetPSDisp telemetry.

import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { sendCommand } from '../../net/session.ts'
import { useRadio } from '../../store/radioStore.ts'
import { Pill } from './ui.tsx'

export default function PsAmpView({ onClose }: { onClose: () => void }) {
  const ps = useRadio((s) => s.meters?.ps)
  const settings = useRadio((s) => s.server?.ps)
  const disp = ps?.disp

  const canvasRef = useRef<HTMLCanvasElement | null>(null)
  const [showGain, setShowGain] = useState(false)
  const [widePhase, setWidePhase] = useState(false) // ±180° vs ±45°
  const [showRef, setShowRef] = useState(true)
  const [showMagAmp, setShowMagAmp] = useState(true)
  const [showMagCor, setShowMagCor] = useState(true)
  const [showPhsAmp, setShowPhsAmp] = useState(true)
  const [showPhsCor, setShowPhsCor] = useState(true)

  useEffect(() => {
    const c = canvasRef.current
    if (!c) return
    const ctx = c.getContext('2d')
    if (!ctx) return
    const dpr = Math.min(window.devicePixelRatio || 1, 2)
    const cssW = c.clientWidth || 620
    const cssH = c.clientHeight || 360
    c.width = Math.round(cssW * dpr)
    c.height = Math.round(cssH * dpr)
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0)

    const padL = 44
    const padR = 48
    const padT = 18
    const padB = 28
    const pw = cssW - padL - padR
    const ph = cssH - padT - padB
    const phsMax = widePhase ? 180 : 45
    const gainMax = 2.0

    const xToPx = (x: number) => padL + Math.max(0, Math.min(1, x)) * pw
    const magToPy = (y: number) => {
      const norm = showGain ? y / gainMax : y
      return padT + ph - Math.max(0, Math.min(1.1, norm)) * ph
    }
    const phsToPy = (deg: number) => {
      const clamped = Math.max(-phsMax, Math.min(phsMax, deg))
      return padT + ph / 2 - (clamped / phsMax) * (ph / 2)
    }

    ctx.fillStyle = '#050814'
    ctx.fillRect(0, 0, cssW, cssH)

    // Grid
    ctx.strokeStyle = 'rgba(148, 163, 184, 0.16)'
    ctx.lineWidth = 1
    ctx.font = '10px ui-monospace, monospace'
    for (let i = 0; i <= 4; i++) {
      const f = i / 4
      const gx = padL + f * pw
      const gy = padT + (1 - f) * ph
      ctx.beginPath()
      ctx.moveTo(gx, padT)
      ctx.lineTo(gx, padT + ph)
      ctx.moveTo(padL, gy)
      ctx.lineTo(padL + pw, gy)
      ctx.stroke()

      ctx.fillStyle = '#64748b'
      ctx.textAlign = 'center'
      ctx.fillText(f.toFixed(2), gx, padT + ph + 14)

      const yVal = showGain ? f * gainMax : f
      ctx.fillStyle = '#f43f5e'
      ctx.textAlign = 'right'
      ctx.fillText(yVal.toFixed(2), padL - 6, gy + 3)

      const pVal = -phsMax + f * 2 * phsMax
      ctx.fillStyle = '#38bdf8'
      ctx.textAlign = 'left'
      ctx.fillText(`${pVal > 0 ? '+' : ''}${Math.round(pVal)}°`, padL + pw + 6, gy + 3)
    }

    // Ideal linear reference curves
    if (showRef) {
      ctx.save()
      ctx.setLineDash([4, 4])
      ctx.strokeStyle = 'rgba(226, 232, 240, 0.45)'
      ctx.lineWidth = 1.2
      ctx.beginPath()
      if (showGain) {
        ctx.moveTo(xToPx(0), magToPy(1))
        ctx.lineTo(xToPx(1), magToPy(1))
      } else {
        ctx.moveTo(xToPx(0), magToPy(0))
        ctx.lineTo(xToPx(1), magToPy(1))
      }
      ctx.stroke()
      ctx.strokeStyle = 'rgba(56, 189, 248, 0.3)'
      ctx.beginPath()
      ctx.moveTo(xToPx(0), phsToPy(0))
      ctx.lineTo(xToPx(1), phsToPy(0))
      ctx.stroke()
      ctx.restore()
    }

    if (!disp || (disp.amp_x?.length ?? 0) === 0) {
      ctx.fillStyle = '#94a3b8'
      ctx.textAlign = 'center'
      ctx.font = '12px sans-serif'
      ctx.fillText('Transmit a test signal (2-TONE or voice) to collect the PA curve…', padL + pw / 2, padT + ph / 2)
      return
    }

    const ax = disp.amp_x ?? []
    const aym = disp.amp_ym ?? []
    const aphs = disp.amp_phs ?? []

    // Raw Amp Magnitude / Gain samples (yellow dots)
    if (showMagAmp) {
      ctx.fillStyle = '#facc15'
      for (let i = 0; i < ax.length; i++) {
        const y = showGain ? 1 / aym[i] : ax[i] * aym[i]
        ctx.fillRect(xToPx(ax[i]) - 2, magToPy(y) - 2, 4, 4)
      }
    }

    // Raw Amp Phase samples (sky-blue dots)
    if (showPhsAmp) {
      ctx.fillStyle = '#38bdf8'
      for (let i = 0; i < ax.length; i++) {
        ctx.fillRect(xToPx(ax[i]) - 2, phsToPy(aphs[i]) - 2, 4, 4)
      }
    }

    const cx = disp.cor_x ?? []
    const cym = disp.cor_ym ?? []
    const cphs = disp.cor_phs ?? []

    // Correction Mag / Gain polyline (rose-red)
    if (showMagCor && cx.length > 1) {
      ctx.strokeStyle = '#fb7185'
      ctx.lineWidth = 2
      ctx.beginPath()
      for (let i = 0; i < cx.length; i++) {
        const y = showGain ? cym[i] : cx[i] * cym[i]
        const px = xToPx(cx[i])
        const py = magToPy(y)
        if (i === 0) ctx.moveTo(px, py)
        else ctx.lineTo(px, py)
      }
      ctx.stroke()
    }

    // Correction Phase polyline (emerald)
    if (showPhsCor && cx.length > 1) {
      ctx.strokeStyle = '#34d399'
      ctx.lineWidth = 2
      ctx.beginPath()
      for (let i = 0; i < cx.length; i++) {
        const px = xToPx(cx[i])
        const py = phsToPy(cphs[i])
        if (i === 0) ctx.moveTo(px, py)
        else ctx.lineTo(px, py)
      }
      ctx.stroke()
    }
  }, [disp, showGain, widePhase, showRef, showMagAmp, showMagCor, showPhsAmp, showPhsCor])

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4" role="dialog" aria-label="PureSignal AmpView" data-testid="ps-ampview-modal">
      <div className="w-full max-w-3xl rounded-2xl border border-slate-700 bg-slate-900 shadow-2xl">
        <div className="flex flex-wrap items-center gap-2 border-b border-slate-800 px-4 py-2.5">
          <h2 className="text-sm font-semibold text-slate-100">PureSignal · AmpView (Linearity &amp; Phase)</h2>
          <div className="ml-auto flex items-center gap-2 text-xs font-mono text-slate-400">
            <span>State: <b className="text-slate-200">{ps?.state ?? '—'}</b></span>
            <span>FB: <b className="text-slate-200">{ps?.feedback ?? 0}</b></span>
            <span>CalOK: <b className="text-emerald-300">{ps?.cal_ok ?? 0}</b></span>
            {disp && <span>Ref: <b className="text-slate-200">{disp.ref_deg.toFixed(1)}°</b></span>}
            <button type="button" onClick={onClose} className="ml-2 rounded px-2 py-0.5 text-slate-400 hover:bg-slate-800 hover:text-white">
              ×
            </button>
          </div>
        </div>

        <div className="p-3 space-y-2.5">
          <div className="flex flex-wrap items-center gap-1.5 text-xs">
            <Pill on={!showGain} tone="sky" onClick={() => setShowGain(false)} testId="ampview-mode-mag">Mag</Pill>
            <Pill on={showGain} tone="sky" onClick={() => setShowGain(true)} testId="ampview-mode-gain">Gain</Pill>
            <span className="mx-1 text-slate-700">|</span>
            <Pill on={!widePhase} onClick={() => setWidePhase(false)}>Phase ±45°</Pill>
            <Pill on={widePhase} onClick={() => setWidePhase(true)}>Phase ±180°</Pill>
            <span className="mx-1 text-slate-700">|</span>
            <Pill on={showRef} onClick={() => setShowRef((v) => !v)}>Ref</Pill>
            <Pill on={showMagAmp} tone="amber" onClick={() => setShowMagAmp((v) => !v)}>Mag Amp</Pill>
            <Pill on={showMagCor} tone="rose" onClick={() => setShowMagCor((v) => !v)}>Mag Corr</Pill>
            <Pill on={showPhsAmp} tone="sky" onClick={() => setShowPhsAmp((v) => !v)}>Phs Amp</Pill>
            <Pill on={showPhsCor} tone="emerald" onClick={() => setShowPhsCor((v) => !v)}>Phs Corr</Pill>
            {settings?.Enabled && !settings.Auto && (
              <Pill onClick={() => sendCommand('ps_cal', {})} className="ml-auto">CAL</Pill>
            )}
          </div>

          <div className="overflow-hidden rounded-xl border border-slate-800 bg-[#050814]">
            <canvas ref={canvasRef} className="h-[340px] w-full block" data-testid="ampview-canvas" />
          </div>

          <div className="flex flex-wrap items-center justify-between text-[11px] text-slate-400">
            <span>X: normalised drive (0..1) · left Y: {showGain ? 'PA gain (1/ym vs ym_corr)' : 'amplitude (y = ym·x)'} · right Y: phase (±{widePhase ? 180 : 45}°)</span>
            <span className="font-mono">{disp?.amp_x?.length ?? 0} PA points / {disp?.cor_x?.length ?? 0} spline points</span>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
