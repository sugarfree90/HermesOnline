// SPDX-License-Identifier: GPL-2.0-or-later
// RX2 (T10A): second receiver on VFO B, own mode / filter / AGC / AF, and
// the stereo placement of both receivers (RX1 left, RX2 right by default).
import type { ModeName, RxSettings } from '../../api/types.ts'
import { sendCommand, sendDebounced } from '../../net/session.ts'
import { useRadio } from '../../store/radioStore.ts'
import { activeFilterPreset, filterPresets } from './logic.ts'
import { Pill, Slider } from './ui.tsx'

const RX2_MODES: ModeName[] = ['LSB', 'USB', 'CWU', 'AM', 'FM', 'DIGU']
const AGC = [
  { v: 4, l: 'FAST' },
  { v: 3, l: 'MED' },
  { v: 2, l: 'SLOW' },
]

function dsp2(patch: Partial<RxSettings>) {
  sendCommand('set_rx2_dsp', patch)
}

function Rx2SMeter() {
  const s2 = useRadio((s) => s.meters?.s2_dbm)
  const s2u = useRadio((s) => s.meters?.s2_units)
  return (
    <span className="ml-auto font-mono tabular-nums text-[11px] text-slate-300" data-testid="s2">
      {s2u ?? '—'} {s2 !== undefined ? `${s2.toFixed(0)} dBm` : ''}
    </span>
  )
}

export default function Rx2Section() {
  const on = useRadio((s) => s.server?.rx2_enabled ?? false)
  const rx2 = useRadio((s) => s.server?.rx2)
  const mode = useRadio((s) => s.server?.rx2_mode ?? 'USB')
  const pan1 = useRadio((s) => s.rx?.Pan ?? 0)
  const rx1Out = useRadio((s) => s.rx?.Out ?? '')
  const vfoB = useRadio((s) => s.vfoB)

  return (
    <div className="mb-2 mt-3 rounded border border-orange-400/20 bg-orange-400/[0.03] p-2" data-testid="rx2">
      <div className="mb-1 flex items-center gap-2">
        <Pill on={on} tone="amber" onClick={() => sendCommand('set_rx2', { on: !on })} testId="rx2-toggle" title="second receiver on VFO B (stereo: RX1 left, RX2 right)">
          RX2
        </Pill>
        <span className="font-mono text-[11px] text-orange-300/80">VFO B {(vfoB / 1e6).toFixed(3)} MHz</span>
        {on && <Rx2SMeter />}
      </div>
      {on && rx2 && (
        <>
          <div className="mb-1 flex flex-wrap gap-1" data-testid="rx2-modes">
            {RX2_MODES.map((m) => (
              <Pill key={m} on={mode === m} onClick={() => sendCommand('set_rx2_mode', { mode: m })} testId={`rx2-mode-${m}`}>
                {m}
              </Pill>
            ))}
          </div>
          <Rx2Filters mode={mode} rx2={rx2} />
          <div className="mb-1 flex flex-wrap gap-1">
            {AGC.map((a) => (
              <Pill key={a.l} on={rx2.AGC === a.v} onClick={() => dsp2({ AGC: a.v })} testId={`rx2-agc-${a.l}`}>
                {a.l}
              </Pill>
            ))}
            <Pill on={rx2.NR === 2} onClick={() => dsp2({ NR: rx2.NR === 2 ? 0 : 2 })} testId="rx2-nr2">
              NR2
            </Pill>
            <Pill on={rx2.NB} onClick={() => dsp2({ NB: !rx2.NB })} testId="rx2-nb">
              NB
            </Pill>
          </div>
          <div className="mb-1 flex items-center gap-2 text-[11px] text-slate-500">
            <span className="flex-1">VFO B level and A/B L/R routing sit above with AF Gain. Pan sliders apply until L / L+R / R is selected.</span>
            <Pill on={!rx1Out && !rx2.Out} onClick={() => { sendCommand('set_dsp', { Out: '' }); dsp2({ Out: '' }) }} testId="use-pan" title="Back to the pan sliders for both receivers">
              PAN
            </Pill>
          </div>
          <Slider label="Pan RX1" value={Math.round(pan1 * 100)} min={0} max={100} unit="" testId="pan-rx1" onChange={(v) => sendDebounced('pan1', 'set_dsp', { Pan: v / 100 })} />
          <Slider label="Pan RX2" value={Math.round((rx2.Pan ?? 1) * 100)} min={0} max={100} unit="" testId="pan-rx2" onChange={(v) => sendDebounced('pan2', 'set_rx2_dsp', { Pan: v / 100 })} />
        </>
      )}
    </div>
  )
}

function Rx2Filters({ mode, rx2 }: { mode: ModeName; rx2: RxSettings }) {
  const presets = filterPresets(mode, rx2.CWPitch || 600)
  const act = activeFilterPreset(presets, rx2.FilterLow, rx2.FilterHigh)
  return (
    <div className="mb-1 flex flex-wrap gap-1" data-testid="rx2-filters">
      {presets.map((p, i) => (
        <Pill key={p.label} on={i === act} onClick={() => sendCommand('set_rx2_filter', { low: p.low, high: p.high })} testId={`rx2-filter-${i + 1}`}>
          {p.label}
        </Pill>
      ))}
    </div>
  )
}
