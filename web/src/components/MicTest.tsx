// SPDX-License-Identifier: GPL-2.0-or-later
// Local microphone loopback test (VU + optional monitor); never transmits.
import { useEffect, useRef, useState } from 'react'
import { MicLoopback } from '../net/micTest.ts'

export default function MicTest({ deviceId }: { deviceId?: string }) {
  const loop = useRef<MicLoopback | null>(null)
  const [running, setRunning] = useState(false)
  const [monitor, setMonitor] = useState(false)
  const [level, setLevel] = useState({ rmsDb: -120, peakDb: -120, peakHoldDb: -120 })
  const [settings, setSettings] = useState<MediaTrackSettings | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    if (!running) return
    let raf = 0
    const tick = () => {
      if (loop.current) setLevel(loop.current.level())
      raf = requestAnimationFrame(tick)
    }
    raf = requestAnimationFrame(tick)
    return () => cancelAnimationFrame(raf)
  }, [running])

  useEffect(() => () => loop.current?.stop(), [])

  const toggle = async () => {
    setError(null)
    if (running) {
      loop.current?.stop()
      setRunning(false)
      setMonitor(false)
      return
    }
    try {
      loop.current ??= new MicLoopback()
      await loop.current.start(deviceId)
      setSettings(loop.current.settings())
      setRunning(true)
    } catch (e) {
      setError((e as Error).message)
    }
  }

  const pct = (db: number) => `${Math.max(0, Math.min(100, ((db + 60) / 60) * 100))}%`
  const flag = (v: unknown) => (v === false ? 'off' : v === true ? 'ON!' : '?')

  return (
    <div className="space-y-2">
      <div className="flex items-center gap-2">
        <button type="button" onClick={toggle} className="rounded-md border border-slate-700 px-3 py-1 text-sm hover:bg-slate-800">
          {running ? 'Stop mic test' : 'Test microphone'}
        </button>
        <label className="flex items-center gap-1 text-xs text-slate-400">
          <input
            type="checkbox"
            disabled={!running}
            checked={monitor}
            onChange={(e) => {
              setMonitor(e.target.checked)
              loop.current?.setMonitor(e.target.checked)
            }}
          />
          monitor (headphones)
        </label>
      </div>
      <div className="relative h-3 overflow-hidden rounded bg-slate-800" title="mic level, -60..0 dBFS">
        <div className="absolute inset-y-0 left-0 bg-emerald-500" style={{ width: pct(level.rmsDb) }} />
        <div className="absolute inset-y-0 w-0.5 bg-amber-300" style={{ left: pct(level.peakHoldDb) }} />
      </div>
      <p className="font-mono text-xs text-slate-500">
        rms {level.rmsDb.toFixed(1)} dBFS · peak {level.peakDb.toFixed(1)} dBFS
        {settings &&
          ` · EC ${flag(settings.echoCancellation)} NS ${flag(settings.noiseSuppression)} AGC ${flag(settings.autoGainControl)} · ${settings.sampleRate ?? '?'} Hz`}
      </p>
      {error && <p className="text-xs text-rose-400">{error}</p>}
    </div>
  )
}
