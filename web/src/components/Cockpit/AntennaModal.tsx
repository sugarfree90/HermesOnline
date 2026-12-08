// SPDX-License-Identifier: GPL-2.0-or-later
// Thetis-style Hermes-Lite 2 Antenna Selection Window: live RX/TX IO-board
// switching, HL2 RF1 / Alt-RX / PureSignal input routing (Pico reg 11),
// per-band RX/TX antenna matrix (160m..6m + GEN), Block-TX locks, custom port
// names and ATU trigger.
import { useEffect, useState } from 'react'
import type { BandAntennas, BandOC, HL2Config } from '../../api/types.ts'
import { sendCommand } from '../../net/session.ts'
import { useRadio } from '../../store/radioStore.ts'
import { Pill } from './ui.tsx'

export const ANT_BANDS = ['160m', '80m', '60m', '40m', '30m', '20m', '17m', '15m', '12m', '10m', '6m', 'gen'] as const

const RF_INPUTS: { id: 0 | 1 | 2; short: string; label: string; tip: string }[] = [
  { id: 0, short: 'RF1+PS', label: 'RF1 (Standard + PureSignal)', tip: 'the standard HL2 RF1 input; PureSignal feedback active' },
  { id: 1, short: 'AltRX', label: 'Alt RX (RX Only)', tip: 'the auxiliary RX input (no PureSignal)' },
  { id: 2, short: 'Alt+PS', label: 'Alt RX + PureSignal TX', tip: 'receive on Alt RX, PureSignal while transmitting' },
]

export function defaultAntLabel(port: number, names?: string[]): string {
  const n = names?.[port]?.trim()
  return n ? n : `ANT ${port + 1}`
}

export function isPortBlocked(blocked: number[] | undefined, port: number): boolean {
  return !!blocked?.includes(port)
}

function formatOcMask(mask: number): string {
  const pins: number[] = []
  for (let i = 0; i < 7; i++) {
    if ((mask & (1 << i)) !== 0) pins.push(i + 1)
  }
  return pins.length ? pins.map((p) => `OC${p}`).join(' ') : '—'
}

interface RawConfig {
  hl2?: HL2Config
  [k: string]: unknown
}

export default function AntennaModal({
  onClose,
  onOpenHl2Settings,
}: {
  onClose: () => void
  onOpenHl2Settings?: () => void
}) {
  const band = useRadio((s) => s.band || 'gen')
  const vfoA = useRadio((s) => s.vfoA)
  const keyed = useRadio((s) => s.mox || s.tune)
  const io = useRadio((s) => s.server?.ioboard)
  const hl2Live = useRadio((s) => s.hl2)

  const [rawCfg, setRawCfg] = useState<RawConfig | null>(null)
  const [hl2, setHl2] = useState<HL2Config>(hl2Live ?? {})
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState(false)

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  useEffect(() => {
    fetch('/api/config', { credentials: 'same-origin' })
      .then((r) => (r.ok ? r.json() : Promise.reject(new Error(`HTTP ${r.status}`))))
      .then((c: RawConfig) => {
        const conf = c && typeof c === 'object' ? c : {}
        setRawCfg(conf)
        setHl2(conf.hl2 ?? hl2Live ?? {})
      })
      .catch((e: Error) => {
        setError(e.message)
        setRawCfg({})
      })
  }, [hl2Live])

  const ext = !!hl2.ant_ext_ports
  const portCount = ext ? 16 : 4
  const ports = Array.from({ length: portCount }, (_, i) => i)
  const names = hl2.ant_names ?? []
  const blocked = hl2.block_tx_ants ?? []
  const bands = hl2.ant_bands ?? {}
  const ocBands: Record<string, BandOC> = hl2.oc_bands ?? {}
  const curKey = ANT_BANDS.includes(band as (typeof ANT_BANDS)[number]) ? band : 'gen'

  const rxAnt = io?.rx_ant ?? 0
  const txAnt = io?.tx_ant ?? 0
  const rfInput = io?.rf_input ?? 0
  const canControl = !!io?.present && !!io?.control
  const tuning = io?.atu === 'tuning'

  const patchHl2 = (p: Partial<HL2Config>) => setHl2((prev) => ({ ...prev, ...p }))

  const setBandEntry = (b: string, p: Partial<BandAntennas>) => {
    const cur = bands[b] ?? { rx_ant: 0, tx_ant: 0, rf_input: 0 }
    patchHl2({ ant_bands: { ...bands, [b]: { ...cur, ...p } } })
  }

  const toggleBlockPort = (port: number) => {
    const has = blocked.includes(port)
    const next = has ? blocked.filter((p) => p !== port) : [...blocked, port].sort((a, b) => a - b)
    const updatedBands = { ...bands }
    if (!has) {
      const safePort = ports.find((p) => !next.includes(p)) ?? 0
      for (const b of ANT_BANDS) {
        if (updatedBands[b]?.tx_ant === port) {
          updatedBands[b] = { ...updatedBands[b], tx_ant: safePort }
        }
      }
    }
    patchHl2({ block_tx_ants: next, ant_bands: updatedBands })
  }

  const setPortName = (port: number, label: string) => {
    const next = [...names]
    while (next.length <= port) next.push('')
    next[port] = label
    patchHl2({ ant_names: next })
  }

  const syncAllRxToTx = () => {
    const next: Record<string, BandAntennas> = {}
    for (const b of ANT_BANDS) {
      const cur = bands[b] ?? { rx_ant: rxAnt, tx_ant: txAnt, rf_input: rfInput }
      next[b] = { ...cur, rx_ant: cur.tx_ant }
    }
    patchHl2({ ant_bands: next })
  }

  const copyCurrentToAll = () => {
    const cur = bands[curKey] ?? { rx_ant: rxAnt, tx_ant: txAnt, rf_input: rfInput }
    const next: Record<string, BandAntennas> = {}
    for (const b of ANT_BANDS) next[b] = { ...cur }
    patchHl2({ ant_bands: next })
  }

  const setLiveIo = (next: { rx_ant?: number; tx_ant?: number; rf_input?: number }) => {
    if (!canControl || keyed) return
    sendCommand('set_ioboard', next)
  }

  const save = async () => {
    setError(null)
    const body: RawConfig = { ...(rawCfg ?? {}), hl2 }
    const res = await fetch('/api/config', {
      method: 'PUT',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body, null, 2),
    })
    if (!res.ok) {
      setError(`save failed: HTTP ${res.status} ${await res.text()}`)
      return
    }
    setSaved(true)
    setTimeout(() => setSaved(false), 2000)
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-black/60 p-4 pt-[5vh]"
      onMouseDown={(e) => e.target === e.currentTarget && onClose()}
      data-testid="antenna-modal"
    >
      <div className="w-full max-w-5xl rounded-xl border border-slate-700 bg-slate-900 shadow-2xl">
        {/* Header */}
        <div className="flex flex-wrap items-center gap-2 border-b border-slate-800 px-3 py-2">
          <h2 className="text-sm font-semibold text-slate-100">HL2 Antennas · Thetis Matrix</h2>
          <span className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[11px] text-sky-300">
            {curKey.toUpperCase()} · {(vfoA / 1e6).toFixed(3)} MHz
          </span>
          {io?.present ? (
            <span className="rounded bg-emerald-950/70 px-1.5 py-0.5 font-mono text-[11px] text-emerald-300">
              IO Board fw {io.fw || '?'} · in 0x{io.inputs.toString(16).padStart(2, '0')} · {io.control ? 'control' : 'read-only'}
            </span>
          ) : (
            <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[11px] text-slate-400">
              {io?.checked ? `IO Board not detected${io.error ? ` (${io.error})` : ''}` : 'IO Board checking…'}
            </span>
          )}
          <span className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[11px] text-slate-300" title="Active J16 Open-Collector pin mask">
            J16 OC 0x{(hl2Live?.active_oc_mask ?? 0).toString(16).padStart(2, '0')}
          </span>
          <span className="ml-auto flex items-center gap-2">
            {saved && <span className="text-xs text-emerald-400">saved</span>}
            {error && (
              <span className="max-w-xs truncate text-xs text-rose-400" title={error}>
                {error}
              </span>
            )}
            <Pill tone="emerald" on onClick={() => void save()} testId="ant-save">
              Save &amp; Apply
            </Pill>
            <button type="button" onClick={onClose} className="rounded px-2 py-0.5 text-slate-400 hover:bg-slate-800 hover:text-white">
              ×
            </button>
          </span>
        </div>

        <div className="max-h-[78vh] space-y-3 overflow-y-auto p-3 text-xs">
          {/* Quick Active Selector */}
          <div className="rounded-lg border border-slate-800 bg-slate-950/60 p-2.5">
            <div className="mb-2 flex flex-wrap items-center gap-2">
              <span className="font-semibold uppercase tracking-wide text-slate-400">Live Antenna Routing</span>
              {keyed && <span className="rounded bg-rose-900/70 px-1.5 py-0.5 text-[11px] font-semibold text-rose-200">TX Active — antenna switch locked</span>}
              {io?.present && !io.control && (
                <span className="text-[11px] text-amber-300">
                  IO board control (<code>ioboard.control</code>) is off — turn it on in{' '}
                  {onOpenHl2Settings ? (
                    <button type="button" onClick={onOpenHl2Settings} className="underline hover:text-amber-100">
                      Settings → HL2 / IO
                    </button>
                  ) : (
                    'Settings → HL2 / IO'
                  )}
                </span>
              )}
              {io?.fault ? <span className="rounded bg-rose-950 px-1.5 py-0.5 font-mono text-rose-400">Fault 0x{io.fault.toString(16)}</span> : null}
              {canControl && (
                <span className="ml-auto flex items-center gap-1.5">
                  <Pill
                    on={Boolean(io?.atu_auto)}
                    tone="sky"
                    onClick={() => sendCommand('set_ioboard', { atu_auto: !io?.atu_auto })}
                    testId="ant-atu-auto"
                    title="ATU Auto: TUNE starts an ATU tuning cycle and drops the carrier when it is done"
                  >
                    ATU Auto
                  </Pill>
                  <Pill
                    on={tuning}
                    tone="amber"
                    disabled={keyed && !tuning}
                    onClick={() => sendCommand('ioboard_tune', { on: !tuning })}
                    testId="ant-atu-tune"
                    title="ATU Tune: sends a tuning carrier through the IO board (15 s at most)"
                  >
                    ATU Tune {io?.atu && io.atu !== 'idle' ? `· ${io.atu}` : ''}
                  </Pill>
                </span>
              )}
            </div>

            <div className="grid grid-cols-1 gap-2 md:grid-cols-3">
              {/* RX Ant quick bar */}
              <div className="flex flex-wrap items-center gap-1 rounded border border-slate-800/80 bg-slate-900/60 p-1.5">
                <span className="mr-1 font-semibold text-sky-400">RX Ant</span>
                {ext ? (
                  <select
                    value={rxAnt}
                    disabled={!canControl || keyed}
                    onChange={(e) => setLiveIo({ rx_ant: Number(e.target.value) })}
                    className="rounded border border-slate-700 bg-slate-950 px-1.5 py-0.5 font-mono text-xs text-slate-100"
                    data-testid="ant-live-rx-select"
                  >
                    {ports.map((p) => (
                      <option key={p} value={p}>
                        {defaultAntLabel(p, names)} (#{p})
                      </option>
                    ))}
                  </select>
                ) : (
                  ports.map((p) => (
                    <Pill key={p} on={rxAnt === p} disabled={!canControl || keyed} onClick={() => setLiveIo({ rx_ant: p })} testId={`ant-live-rx-${p}`}>
                      {defaultAntLabel(p, names)}
                    </Pill>
                  ))
                )}
                <Pill on={rxAnt === txAnt} disabled={!canControl || keyed} onClick={() => setLiveIo({ rx_ant: txAnt })} title="Set RX = TX">
                  RX=TX
                </Pill>
              </div>

              {/* TX Ant quick bar */}
              <div className="flex flex-wrap items-center gap-1 rounded border border-slate-800/80 bg-slate-900/60 p-1.5">
                <span className="mr-1 font-semibold text-rose-400">TX Ant</span>
                {ext ? (
                  <select
                    value={txAnt}
                    disabled={!canControl || keyed}
                    onChange={(e) => setLiveIo({ tx_ant: Number(e.target.value) })}
                    className="rounded border border-slate-700 bg-slate-950 px-1.5 py-0.5 font-mono text-xs text-slate-100"
                    data-testid="ant-live-tx-select"
                  >
                    {ports.map((p) => (
                      <option key={p} value={p} disabled={isPortBlocked(blocked, p)}>
                        {defaultAntLabel(p, names)} (#{p}){isPortBlocked(blocked, p) ? ' [TX LOCKED]' : ''}
                      </option>
                    ))}
                  </select>
                ) : (
                  ports.map((p) => {
                    const blk = isPortBlocked(blocked, p)
                    return (
                      <Pill
                        key={p}
                        on={txAnt === p}
                        tone="rose"
                        disabled={!canControl || keyed || blk}
                        onClick={() => setLiveIo({ tx_ant: p })}
                        title={blk ? 'TX blocked on this port' : `TX ${defaultAntLabel(p, names)}`}
                        testId={`ant-live-tx-${p}`}
                      >
                        {defaultAntLabel(p, names)}
                        {blk ? ' ⊘' : ''}
                      </Pill>
                    )
                  })
                )}
              </div>

              {/* HL2 RF Input / PureSignal Routing */}
              <div className="flex flex-wrap items-center gap-1 rounded border border-slate-800/80 bg-slate-900/60 p-1.5">
                <span className="mr-1 font-semibold text-emerald-400">HL2 Input</span>
                {RF_INPUTS.map((m) => (
                  <Pill
                    key={m.id}
                    on={rfInput === m.id}
                    tone="emerald"
                    disabled={!canControl || keyed}
                    onClick={() => setLiveIo({ rf_input: m.id })}
                    title={m.tip}
                    testId={`ant-live-rfin-${m.id}`}
                  >
                    {m.short}
                  </Pill>
                ))}
              </div>
            </div>
          </div>

          {/* Per-Band Antenna Table (Thetis Setup -> Antenna) */}
          <div className="rounded-lg border border-slate-800 bg-slate-950/60 p-2.5">
            <div className="mb-2 flex flex-wrap items-center gap-2">
              <span className="font-semibold uppercase tracking-wide text-slate-400">Per-Band Antenna Matrix (160m–6m)</span>
              <Pill onClick={syncAllRxToTx} title="RX antenna = TX antenna on every band">
                RX = TX (All Bands)
              </Pill>
              <Pill onClick={copyCurrentToAll} title="Copy this band's settings to every band">
                Copy {curKey.toUpperCase()} to All
              </Pill>
              {onOpenHl2Settings && (
                <Pill onClick={onOpenHl2Settings} className="ml-auto" title="The J16 OC / LPF relay matrix">
                  J16 OC Filter Matrix…
                </Pill>
              )}
            </div>

            <div className="overflow-x-auto">
              <table className="w-full text-xs" data-testid="ant-band-matrix">
                <thead className="border-b border-slate-800 text-left text-slate-500">
                  <tr>
                    <th className="py-1 pr-2">Band</th>
                    <th className="py-1 pr-3 text-sky-400">RX Antenna</th>
                    <th className="py-1 pr-3 text-rose-400">TX Antenna</th>
                    <th className="py-1 pr-3 text-emerald-400">RF Input / PureSignal</th>
                    <th className="py-1">J16 OC (RX / TX)</th>
                  </tr>
                </thead>
                <tbody>
                  {ANT_BANDS.map((b) => {
                    const row = bands[b] ?? { rx_ant: 0, tx_ant: 0, rf_input: 0 }
                    const isCur = b === curKey
                    const oc = ocBands[b]
                    return (
                      <tr key={b} className={`border-b border-slate-900/80 ${isCur ? 'bg-sky-950/30' : 'hover:bg-slate-900/40'}`}>
                        <td className="py-1 pr-2 font-mono font-semibold text-slate-200">
                          {b === 'gen' ? 'GEN' : b}
                          {isCur && <span className="ml-1 text-[10px] text-sky-400">●</span>}
                        </td>
                        <td className="py-1 pr-3">
                          {ext ? (
                            <select
                              value={row.rx_ant}
                              onChange={(e) => setBandEntry(b, { rx_ant: Number(e.target.value) })}
                              className="rounded border border-slate-700 bg-slate-950 px-1.5 py-0.5 font-mono text-xs text-slate-100"
                            >
                              {ports.map((p) => (
                                <option key={p} value={p}>
                                  {defaultAntLabel(p, names)} (#{p})
                                </option>
                              ))}
                            </select>
                          ) : (
                            <div className="flex flex-wrap gap-1">
                              {ports.map((p) => (
                                <button
                                  key={p}
                                  type="button"
                                  onClick={() => setBandEntry(b, { rx_ant: p })}
                                  className={`rounded border px-1.5 py-0.5 font-mono text-[10px] ${
                                    row.rx_ant === p ? 'border-sky-500 bg-sky-600 text-white' : 'border-slate-700 bg-slate-900 text-slate-400 hover:bg-slate-800'
                                  }`}
                                >
                                  {defaultAntLabel(p, names)}
                                </button>
                              ))}
                            </div>
                          )}
                        </td>
                        <td className="py-1 pr-3">
                          {ext ? (
                            <select
                              value={row.tx_ant}
                              onChange={(e) => setBandEntry(b, { tx_ant: Number(e.target.value) })}
                              className="rounded border border-slate-700 bg-slate-950 px-1.5 py-0.5 font-mono text-xs text-slate-100"
                            >
                              {ports.map((p) => (
                                <option key={p} value={p} disabled={isPortBlocked(blocked, p)}>
                                  {defaultAntLabel(p, names)} (#{p}){isPortBlocked(blocked, p) ? ' [LOCKED]' : ''}
                                </option>
                              ))}
                            </select>
                          ) : (
                            <div className="flex flex-wrap gap-1">
                              {ports.map((p) => {
                                const blk = isPortBlocked(blocked, p)
                                return (
                                  <button
                                    key={p}
                                    type="button"
                                    disabled={blk}
                                    onClick={() => setBandEntry(b, { tx_ant: p })}
                                    className={`rounded border px-1.5 py-0.5 font-mono text-[10px] disabled:cursor-not-allowed disabled:opacity-40 ${
                                      row.tx_ant === p ? 'border-rose-500 bg-rose-600 text-white' : 'border-slate-700 bg-slate-900 text-slate-400 hover:bg-slate-800'
                                    }`}
                                    title={blk ? 'TX blocked on this port (Block TX)' : undefined}
                                  >
                                    {defaultAntLabel(p, names)}
                                  </button>
                                )
                              })}
                            </div>
                          )}
                        </td>
                        <td className="py-1 pr-3">
                          <div className="flex gap-1">
                            {RF_INPUTS.map((m) => (
                              <button
                                key={m.id}
                                type="button"
                                onClick={() => setBandEntry(b, { rf_input: m.id })}
                                title={m.label}
                                className={`rounded border px-1.5 py-0.5 font-mono text-[10px] ${
                                  (row.rf_input ?? 0) === m.id
                                    ? 'border-emerald-500 bg-emerald-600 text-white'
                                    : 'border-slate-700 bg-slate-900 text-slate-400 hover:bg-slate-800'
                                }`}
                              >
                                {m.short}
                              </button>
                            ))}
                          </div>
                        </td>
                        <td className="py-1 font-mono text-[10px] text-slate-400">
                          {oc ? `RX:${formatOcMask(oc.rx)} / TX:${formatOcMask(oc.tx)}` : 'Auto (N2ADR)'}
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          </div>

          {/* Port Names, TX Safety Locks & Extended Ports */}
          <div className="rounded-lg border border-slate-800 bg-slate-950/60 p-2.5">
            <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
              <span className="font-semibold uppercase tracking-wide text-slate-400">Port Labels &amp; TX Interlock (Thetis Block TX)</span>
              <label className="flex cursor-pointer items-center gap-1.5 text-slate-300">
                <input
                  type="checkbox"
                  checked={ext}
                  onChange={(e) => patchHl2({ ant_ext_ports: e.target.checked })}
                  className="accent-sky-500"
                />
                Extended HL2 IO Ports (0–15)
              </label>
            </div>
            <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
              {ports.map((p) => (
                <div key={p} className="rounded border border-slate-800 bg-slate-900/60 p-1.5">
                  <div className="mb-1 flex items-center justify-between text-[11px] text-slate-400">
                    <span className="font-mono">Port {p}</span>
                    <label className="flex cursor-pointer items-center gap-1 text-[10px] text-rose-300">
                      <input
                        type="checkbox"
                        checked={isPortBlocked(blocked, p)}
                        onChange={() => toggleBlockPort(p)}
                        data-testid={`ant-block-tx-${p}`}
                        className="accent-rose-500"
                      />
                      Block TX
                    </label>
                  </div>
                  <input
                    type="text"
                    placeholder={`ANT ${p + 1}`}
                    value={names[p] ?? ''}
                    onChange={(e) => setPortName(p, e.target.value)}
                    className="w-full rounded border border-slate-700 bg-slate-950 px-1.5 py-0.5 text-xs text-slate-100 outline-none focus:border-sky-500"
                  />
                </div>
              ))}
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
