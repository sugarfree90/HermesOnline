// SPDX-License-Identifier: GPL-2.0-or-later
// HL2 EP4 wideband bandscope (T10C): the whole HF range from the raw ADC,
// ham bands shaded, VFO A marked; click to tune VFO A there.
// Subscribes imperatively to widebandBus + ResizeObserver so 20 Hz frames and
// hover never re-render React.
import { useEffect, useRef, useState } from 'react'
import { sendCommand } from '../../net/session.ts'
import { useRadio } from '../../store/radioStore.ts'
import { tuneBlocked } from '../../store/vfoLock.ts'
import { allocationsForRegion } from '../Panafall/bandplan.ts'
import { binDbm, hzToX, tuneTarget, WB_MAX_HZ, widebandBus, xToHz } from './wideband.ts'

const H = 110

export default function WidebandStrip() {
  const ref = useRef<HTMLCanvasElement>(null)
  const hoverRef = useRef<{ x: number; hz: number } | null>(null)
  const [hasData, setHasData] = useState(() => widebandBus.last != null)

  useEffect(() => {
    const c = ref.current
    if (!c) return
    const ctx = c.getContext('2d')
    if (!ctx) return

    const draw = () => {
      const frame = widebandBus.last
      const st = useRadio.getState()
      const vfoA = st.vfoA
      const region = st.bandplan?.region ?? 1
      const dpr = window.devicePixelRatio || 1
      const w = c.clientWidth
      if (!w) return
      const devW = Math.max(1, Math.round(w * dpr))
      const devH = Math.max(1, Math.round(H * dpr))
      if (c.width !== devW || c.height !== devH) {
        c.width = devW
        c.height = devH
      }
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
      ctx.fillStyle = '#020617'
      ctx.fillRect(0, 0, w, H)
      ctx.font = '10px ui-monospace, monospace'
      for (const b of allocationsForRegion(region)) {
        if (b.hi > WB_MAX_HZ) continue
        const x0 = hzToX(b.lo, w)
        const x1 = Math.max(x0 + 2, hzToX(b.hi, w))
        ctx.fillStyle = 'rgba(56,189,248,0.10)'
        ctx.fillRect(x0, 0, x1 - x0, H)
        ctx.fillStyle = 'rgba(148,163,184,0.7)'
        ctx.fillText(b.band.replace('m', ''), x0 + 1, 10)
      }
      for (let mhz = 5; mhz < WB_MAX_HZ / 1e6; mhz += 5) {
        const x = hzToX(mhz * 1e6, w)
        ctx.fillStyle = 'rgba(100,116,139,0.35)'
        ctx.fillRect(x, 0, 1, H)
        ctx.fillStyle = 'rgba(100,116,139,0.9)'
        ctx.fillText(`${mhz}`, x + 2, H - 3)
      }
      if (frame && frame.maxDbm > frame.minDbm) {
        const span = frame.maxDbm - frame.minDbm
        const n = Math.min(frame.bins.length, Math.ceil(WB_MAX_HZ / frame.binHz))
        ctx.beginPath()
        let px = -1
        let pk = -Infinity
        for (let i = 1; i < n; i++) {
          const x = Math.floor(hzToX(i * frame.binHz, w))
          const v = binDbm(frame, i)
          if (x !== px && px >= 0) {
            const y = H - ((pk - frame.minDbm) / span) * H
            ctx.lineTo(px, y)
            pk = -Infinity
          }
          px = x
          pk = Math.max(pk, v)
        }
        if (px >= 0 && Number.isFinite(pk)) {
          ctx.lineTo(px, H - ((pk - frame.minDbm) / span) * H)
        }
        ctx.strokeStyle = '#facc15'
        ctx.lineWidth = 1
        ctx.stroke()
      }
      const vx = hzToX(vfoA, w)
      ctx.fillStyle = '#f43f5e'
      ctx.fillRect(vx, 0, 1.5, H)
      const hover = hoverRef.current
      if (hover) {
        ctx.fillStyle = 'rgba(226,232,240,0.5)'
        ctx.fillRect(hover.x, 0, 1, H)
        let lvl = ''
        if (frame) {
          const i = Math.round(hover.hz / frame.binHz)
          if (i > 0 && i < frame.bins.length) lvl = ` ${binDbm(frame, i).toFixed(0)} dBm`
        }
        const label = `${(hover.hz / 1e6).toFixed(3)} MHz${lvl}`
        ctx.fillStyle = '#e2e8f0'
        ctx.fillText(label, Math.min(hover.x + 4, w - 7 * label.length), 22)
      }
    }

    const unsubBus = widebandBus.subscribe((v) => {
      setHasData(v != null)
      draw()
    })
    const unsubRadio = useRadio.subscribe((s, p) => {
      if (s.vfoA !== p.vfoA || s.bandplan !== p.bandplan) draw()
    })
    const ro = new ResizeObserver(() => draw())
    ro.observe(c)
    draw()
    return () => {
      unsubBus()
      unsubRadio()
      ro.disconnect()
    }
  }, [])

  return (
    <div className="relative rounded-md border border-slate-800 bg-slate-950" data-testid="wideband">
      <canvas
        ref={ref}
        style={{ width: '100%', height: H }}
        className="block cursor-crosshair"
        data-testid="wideband-canvas"
        onMouseMove={(e) => {
          const r = e.currentTarget.getBoundingClientRect()
          const x = e.clientX - r.left
          hoverRef.current = { x, hz: xToHz(x, r.width) }
          widebandBus.last && widebandBus.publish(widebandBus.last)
        }}
        onMouseLeave={() => {
          hoverRef.current = null
          widebandBus.last && widebandBus.publish(widebandBus.last)
        }}
        onClick={(e) => {
          if (tuneBlocked()) return
          const r = e.currentTarget.getBoundingClientRect()
          sendCommand('set_freq', { vfo: 'a', hz: tuneTarget(e.clientX - r.left, r.width) })
        }}
      />
      {!hasData && <div className="pointer-events-none absolute inset-0 flex items-center justify-center text-xs text-slate-500">waiting for bandscope data…</div>}
    </div>
  )
}
