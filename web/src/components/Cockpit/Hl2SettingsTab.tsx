// SPDX-License-Identifier: GPL-2.0-or-later
// Thetis-style Hermes-Lite 2 hardware & J16 Open-Collector filter-board tab.
import type { BandOC, HL2Config } from '../../api/types.ts'
import { useRadio } from '../../store/radioStore.ts'
import IOBoardConfigSection from './IOBoardConfigSection.tsx'
import { NumericInput, Pill } from './ui.tsx'

const OC_BAND_LIST: { key: string; label: string; n2adrMask: number }[] = [
  { key: '160m', label: '160m', n2adrMask: 0x01 },
  { key: '80m', label: '80m', n2adrMask: 0x42 },
  { key: '60m', label: '60m', n2adrMask: 0x44 },
  { key: '40m', label: '40m', n2adrMask: 0x44 },
  { key: '30m', label: '30m', n2adrMask: 0x48 },
  { key: '20m', label: '20m', n2adrMask: 0x48 },
  { key: '17m', label: '17m', n2adrMask: 0x50 },
  { key: '15m', label: '15m', n2adrMask: 0x50 },
  { key: '12m', label: '12m', n2adrMask: 0x60 },
  { key: '10m', label: '10m', n2adrMask: 0x60 },
  { key: '6m', label: '6m', n2adrMask: 0x00 },
  { key: 'gen', label: 'GEN', n2adrMask: 0x00 },
]

const PINS = [0, 1, 2, 3, 4, 5, 6]

function BitRow({
  mask,
  onToggle,
  activeTone = 'sky',
}: {
  mask: number
  onToggle: (bit: number) => void
  activeTone?: 'sky' | 'rose'
}) {
  return (
    <div className="flex gap-0.5">
      {PINS.map((bit) => {
        const on = (mask & (1 << bit)) !== 0
        return (
          <button
            key={bit}
            type="button"
            onClick={() => onToggle(bit)}
            className={`h-5 w-5 rounded border font-mono text-[10px] transition-colors ${
              on
                ? activeTone === 'rose'
                  ? 'border-rose-500 bg-rose-600 text-white'
                  : 'border-sky-500 bg-sky-600 text-white'
                : 'border-slate-700 bg-slate-900 text-slate-500 hover:bg-slate-800'
            }`}
            title={`J16 OC${bit + 1}${bit === 6 ? ' (N2ADR HPF 2.6 MHz)' : ''}`}
          >
            {bit + 1}
          </button>
        )
      })}
    </div>
  )
}

export default function Hl2SettingsTab({
  hl2,
  onChange,
  ioboard,
  onChangeIO,
}: {
  hl2: HL2Config
  onChange: (next: HL2Config) => void
  ioboard?: { control?: boolean; atu_auto?: boolean }
  onChangeIO?: (next: { control?: boolean; atu_auto?: boolean }) => void
}) {
  const activeMask = useRadio((s) => s.hl2?.active_oc_mask ?? 0)
  const currentBand = useRadio((s) => s.band || 'gen')

  const n2adr = hl2.n2adr ?? true
  const n2adrHpf = hl2.n2adr_hpf ?? true
  const ocEnabled = hl2.oc_enabled ?? false
  const ocBands = hl2.oc_bands ?? {}

  const patch = (p: Partial<HL2Config>) => onChange({ ...hl2, ...p })

  const updateBand = (key: string, fn: (cur: BandOC) => BandOC) => {
    const cur = ocBands[key] ?? { rx: 0, tx: 0 }
    patch({ oc_bands: { ...ocBands, [key]: fn(cur) } })
  }

  const fillN2ADR = () => {
    const next: Record<string, BandOC> = {}
    for (const b of OC_BAND_LIST) {
      const m = n2adrHpf ? b.n2adrMask : b.n2adrMask & ~0x40
      next[b.key] = { rx: m, tx: m, disable_pa: ocBands[b.key]?.disable_pa ?? false }
    }
    patch({ oc_bands: next })
  }

  const copyRxToTx = () => {
    const next: Record<string, BandOC> = {}
    for (const b of OC_BAND_LIST) {
      const cur = ocBands[b.key] ?? { rx: 0, tx: 0 }
      next[b.key] = { ...cur, tx: cur.rx }
    }
    patch({ oc_bands: next })
  }

  const clearOC = () => {
    const next: Record<string, BandOC> = {}
    for (const b of OC_BAND_LIST) next[b.key] = { rx: 0, tx: 0, disable_pa: ocBands[b.key]?.disable_pa ?? false }
    patch({ oc_bands: next })
  }

  const mode = ocEnabled ? 'custom' : n2adr ? 'n2adr' : 'off'

  return (
    <div className="space-y-4">
      <p className="text-xs text-slate-400">
        The J16 filter board (N2ADR, or your own Open Collector matrix as in Thetis) and the HL2 hardware registers. Changes are stored and apply as soon as you click <b className="text-slate-200">Save</b>.
      </p>

      {/* Filter board mode & live J16 pins */}
      <div className="rounded-lg border border-slate-800 bg-slate-950/60 p-3">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-xs font-medium text-slate-300">J16 filter control:</span>
          <Pill
            on={mode === 'n2adr'}
            onClick={() => patch({ oc_enabled: false, n2adr: true })}
            testId="hl2-mode-n2adr"
          >
            Auto N2ADR
          </Pill>
          <Pill
            on={mode === 'custom'}
            tone="emerald"
            onClick={() => patch({ oc_enabled: true, n2adr: true })}
            testId="hl2-mode-custom"
          >
            Custom OC matrix
          </Pill>
          <Pill
            on={mode === 'off'}
            tone="rose"
            onClick={() => patch({ oc_enabled: false, n2adr: false })}
            testId="hl2-mode-off"
          >
            Off
          </Pill>
          {mode === 'n2adr' && (
            <Pill
              on={n2adrHpf}
              tone="amber"
              onClick={() => patch({ n2adr_hpf: !n2adrHpf })}
              title="Pin 7 (OC7): 2.6 MHz high-pass filter for 80 m and up"
              testId="hl2-hpf"
            >
              HPF 2.6 MHz (OC7)
            </Pill>
          )}
          <div className="ml-auto flex items-center gap-1" title="J16 pins OC1..OC7 currently sent to the HL2">
            <span className="text-[11px] text-slate-500">Active J16:</span>
            {PINS.map((b) => {
              const on = (activeMask & (1 << b)) !== 0
              return (
                <span
                  key={b}
                  className={`inline-flex h-5 w-5 items-center justify-center rounded font-mono text-[10px] ${
                    on ? 'bg-emerald-500/90 font-bold text-slate-950' : 'bg-slate-800 text-slate-600'
                  }`}
                >
                  {b + 1}
                </span>
              )
            })}
          </div>
        </div>
      </div>

      {/* Per-band OC matrix */}
      <div className={`rounded-lg border border-slate-800 bg-slate-950/60 p-3 ${!ocEnabled ? 'opacity-65' : ''}`}>
        <div className="mb-2 flex flex-wrap items-center gap-2">
          <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-400">
            Open collector matrix per band (J16 OC1–OC7)
          </h3>
          <div className="ml-auto flex gap-1.5">
            <Pill onClick={fillN2ADR} title="Fill in the N2ADR board defaults">
              Fill N2ADR
            </Pill>
            <Pill onClick={copyRxToTx}>RX → TX</Pill>
            <Pill onClick={clearOC}>Clear</Pill>
          </div>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead className="text-left text-[11px] text-slate-500">
              <tr>
                <th className="py-1 pr-2">Band</th>
                <th className="py-1 pr-3">RX pins (OC1–7)</th>
                <th className="py-1 pr-3">TX pins (OC1–7)</th>
                <th className="py-1">No PA</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-800/70">
              {OC_BAND_LIST.map((b) => {
                const row = ocBands[b.key] ?? { rx: 0, tx: 0 }
                const isCur = currentBand === b.key
                return (
                  <tr key={b.key} className={isCur ? 'bg-sky-950/30' : ''}>
                    <td className="py-1 pr-2 font-mono font-semibold text-slate-200">
                      {b.label} {isCur && <span className="text-sky-400">•</span>}
                    </td>
                    <td className="py-1 pr-3">
                      <BitRow
                        mask={row.rx}
                        onToggle={(bit) => updateBand(b.key, (c) => ({ ...c, rx: c.rx ^ (1 << bit) }))}
                      />
                    </td>
                    <td className="py-1 pr-3">
                      <BitRow
                        mask={row.tx}
                        activeTone="rose"
                        onToggle={(bit) => updateBand(b.key, (c) => ({ ...c, tx: c.tx ^ (1 << bit) }))}
                      />
                    </td>
                    <td className="py-1">
                      <input
                        type="checkbox"
                        checked={!!row.disable_pa}
                        onChange={(e) => updateBand(b.key, (c) => ({ ...c, disable_pa: e.target.checked }))}
                        className="accent-rose-500"
                        title={`Internal 5 W PA off on ${b.label}`}
                      />
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      </div>

      {/* Hardware registers & timing */}
      <div className="rounded-lg border border-slate-800 bg-slate-950/60 p-3">
        <h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-slate-400">
          Hermes-Lite 2 hardware options
        </h3>
        <div className="mb-3 flex flex-wrap items-center gap-2">
          <Pill
            on={!!hl2.pa_enabled}
            tone="emerald"
            onClick={() => patch({ pa_enabled: !hl2.pa_enabled })}
            title="The HL2 internal 5 W amplifier (needed for normal operation and the SWR bridge reading)"
            testId="hl2-pa-enabled"
          >
            PA 5W (default)
          </Pill>
          <Pill
            on={!!hl2.low_pwr_tr_disable}
            tone="amber"
            onClick={() => patch({ low_pwr_tr_disable: !hl2.low_pwr_tr_disable })}
            title="Reg 0x09 C2[3]: T/R relay off at low power"
          >
            Low-Pwr T/R Disable
          </Pill>
          <Pill
            on={!!hl2.band_volts_pwm}
            onClick={() => patch({ band_volts_pwm: !hl2.band_volts_pwm })}
            title="Reg 0x09 C2[2]: Band Volts PWM signal on J16"
          >
            Band Volts PWM
          </Pill>
          <div className="ml-auto flex items-center gap-1">
            <span className="text-xs text-slate-400">GPIO (0x0A):</span>
            {[0, 1, 2, 3].map((bit) => {
              const mask = hl2.user_gpio ?? 0
              const on = (mask & (1 << bit)) !== 0
              return (
                <button
                  key={bit}
                  type="button"
                  onClick={() => patch({ user_gpio: mask ^ (1 << bit) })}
                  className={`h-6 rounded border px-1.5 font-mono text-[10px] ${
                    on ? 'border-emerald-500 bg-emerald-600 text-white' : 'border-slate-700 bg-slate-900 text-slate-400'
                  }`}
                >
                  G{bit}
                </button>
              )
            })}
          </div>
        </div>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <label className="text-xs text-slate-400">
            PTT Hang (0–31 ms)
            <NumericInput
              min={0}
              max={31}
              step={1}
              value={hl2.ptt_hang_ms ?? 4}
              onCommit={(v) => patch({ ptt_hang_ms: v })}
              className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-1.5 py-1 font-mono text-xs text-slate-100 outline-none focus:border-sky-500"
            />
          </label>
          <label className="text-xs text-slate-400">
            TX Buffer Latency (0–31 ms)
            <NumericInput
              min={0}
              max={31}
              step={1}
              value={hl2.tx_latency_ms ?? 10}
              onCommit={(v) => patch({ tx_latency_ms: v })}
              className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-1.5 py-1 font-mono text-xs text-slate-100 outline-none focus:border-sky-500"
            />
          </label>
          <label className="text-xs text-slate-400">
            SWR threshold (min. W)
            <NumericInput
              min={0.05}
              max={5}
              step={0.05}
              value={hl2.swr_min_fwd_w ?? 0.25}
              onCommit={(v) => patch({ swr_min_fwd_w: v })}
              className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-1.5 py-1 font-mono text-xs text-slate-100 outline-none focus:border-sky-500"
            />
          </label>
          <label className="text-xs text-slate-400" title="Delay between switching the OC pins / antenna and asserting PTT">
            Seq: PTT Out Delay (0–250 ms)
            <NumericInput
              min={0}
              max={250}
              step={5}
              value={hl2.ptt_out_delay_ms ?? 0}
              onCommit={(v) => patch({ ptt_out_delay_ms: Math.round(v ?? 0) })}
              className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-1.5 py-1 font-mono text-xs text-slate-100 outline-none focus:border-sky-500"
            />
          </label>
          <label className="text-xs text-slate-400" title="Delay of the RF after PTT (keeps the PA relays from hot switching)">
            Seq: RF Delay (0–250 ms)
            <NumericInput
              min={0}
              max={250}
              step={5}
              value={hl2.rf_delay_ms ?? 0}
              onCommit={(v) => patch({ rf_delay_ms: Math.round(v ?? 0) })}
              className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-1.5 py-1 font-mono text-xs text-slate-100 outline-none focus:border-sky-500"
            />
          </label>
          <label className="text-xs text-slate-400" title="PTT hold after the RF ends (0 on an emergency drop)">
            Seq: Key-Up Delay (0–250 ms)
            <NumericInput
              min={0}
              max={250}
              step={5}
              value={hl2.key_up_delay_ms ?? 0}
              onCommit={(v) => patch({ key_up_delay_ms: Math.round(v ?? 0) })}
              className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-1.5 py-1 font-mono text-xs text-slate-100 outline-none focus:border-sky-500"
            />
          </label>
        </div>
      </div>

      <IOBoardConfigSection ioboard={ioboard} onChangeIO={onChangeIO} />
    </div>
  )
}
