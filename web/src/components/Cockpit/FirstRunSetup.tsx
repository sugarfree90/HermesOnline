// SPDX-License-Identifier: GPL-2.0-or-later
// First start of a station: ask once whether to drive the N2ADR filter
// board and turn on the HL2 5 W PA. The answer (or "Skip") is stored as
// setup_done in config.json, so the question never comes back; both
// settings stay in Settings → HL2 / Filters.
import { useEffect, useState } from 'react'
import type { HL2Config } from '../../api/types.ts'
import { useRadio } from '../../store/radioStore.ts'

type Config = { setup_done?: boolean; hl2?: HL2Config; [k: string]: unknown }

/** The config after the first-run answer (apply = false: only mark it done). */
export function firstRunConfig(cfg: Config, apply: boolean, n2adr: boolean, pa: boolean): Config {
  if (!apply) return { ...cfg, setup_done: true }
  const hl2: HL2Config = { ...(cfg.hl2 ?? {}), pa_enabled: pa }
  if (n2adr) {
    hl2.n2adr = true
    hl2.oc_enabled = false
  } else if (!hl2.oc_enabled) {
    hl2.n2adr = false
  }
  return { ...cfg, setup_done: true, hl2 }
}

export default function FirstRunSetup() {
  const [cfg, setCfg] = useState<Config | null>(null)
  const [n2adr, setN2adr] = useState(true)
  const [pa, setPa] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const livePa = useRadio((s) => s.server?.pa)

  useEffect(() => {
    let gone = false
    fetch('/api/config', { credentials: 'same-origin' })
      .then((r) => (r.ok ? r.json() : null))
      .catch(() => null)
      .then((c: Config | null) => {
        if (gone || !c || typeof c !== 'object' || c.setup_done) return
        const hl2 = c.hl2 ?? {}
        setN2adr((hl2.n2adr ?? true) && !hl2.oc_enabled)
        setPa(hl2.pa_enabled ?? true)
        setCfg(c)
      })
    return () => {
      gone = true
    }
  }, [])

  if (!cfg) return null
  const answer = async (apply: boolean) => {
    setError(null)
    const res = await fetch('/api/config', {
      method: 'PUT',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(firstRunConfig(cfg, apply, n2adr, pa), null, 2),
    }).catch((e: Error) => ({ ok: false, status: 0, text: async () => e.message }) as const)
    if (!res.ok) {
      setError(`Saving failed: HTTP ${res.status} ${await res.text()}`)
      return
    }
    setCfg(null)
  }

  const box = (on: boolean, set: (v: boolean) => void, testId: string, title: string, text: string) => (
    <label className="flex cursor-pointer items-start gap-3 rounded-lg border border-slate-700 bg-slate-950/60 p-3 hover:border-slate-500">
      <input type="checkbox" checked={on} onChange={(e) => set(e.target.checked)} className="mt-1 h-4 w-4 accent-sky-500" data-testid={testId} />
      <span>
        <span className="block text-sm font-semibold text-slate-100">{title}</span>
        <span className="block text-xs text-slate-400">{text}</span>
      </span>
    </label>
  )

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4" data-testid="first-run">
      <div className="w-full max-w-lg rounded-2xl border border-slate-700 bg-slate-900 p-5 shadow-2xl">
        <h2 className="mb-1 text-lg font-bold text-slate-100">Welcome to HermesOnline</h2>
        <p className="mb-4 text-xs text-slate-400">First start of this station: set up the Hermes-Lite 2 hardware. Both can be changed later in Settings → HL2 / IO.</p>
        <div className="space-y-2">
          {box(n2adr, setN2adr, 'first-run-n2adr', 'N2ADR filter board', 'Select the N2ADR low-pass filters (J16 pins) automatically for each band, with the 2.6 MHz high-pass on 80 m and up.')}
          {box(
            pa,
            setPa,
            'first-run-pa',
            'HL2 5 W power amplifier',
            `Turn on the internal PA: needed for normal output and for the SWR bridge reading. Now ${livePa ? 'on' : 'off'}. Nothing is transmitted by this.`,
          )}
        </div>
        {error && <p className="mt-3 text-xs text-rose-400">{error}</p>}
        <div className="mt-5 flex justify-end gap-2">
          <button type="button" onClick={() => void answer(false)} className="rounded-lg border border-slate-700 bg-slate-800 px-4 py-1.5 text-sm text-slate-300 hover:bg-slate-700" data-testid="first-run-skip">
            Skip
          </button>
          <button type="button" onClick={() => void answer(true)} className="rounded-lg border border-sky-500 bg-sky-600 px-4 py-1.5 text-sm font-semibold text-white hover:bg-sky-500" data-testid="first-run-apply">
            Apply
          </button>
        </div>
      </div>
    </div>
  )
}
