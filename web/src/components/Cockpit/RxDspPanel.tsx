// SPDX-License-Identifier: GPL-2.0-or-later
// Card A: receive and DSP with filter presets on the left and interactive
// -2..+7 kHz IF/audio spectrum on the right.
import { useEffect, useRef, useState, type ReactNode } from 'react'
import type { RxSettings } from '../../api/types.ts'
import { sendCommand, sendDebounced } from '../../net/session.ts'
import { useRadio } from '../../store/radioStore.ts'
import { activeFilterPreset, filterPresets, speakerChannel } from './logic.ts'
import { BandSliders, Card, Collapsible, NumericInput, Pill, Slider } from './ui.tsx'
import IfSpectrum from './IfSpectrum.tsx'
import Rx2Section from './Rx2Section.tsx'

const AGC = [
  { v: 0, l: 'OFF' },
  { v: 4, l: 'FAST' },
  { v: 3, l: 'MED' },
  { v: 2, l: 'SLOW' },
  { v: 1, l: 'LONG' },
]
const NR = [
  { v: 1, l: 'NR1' },
  { v: 2, l: 'NR2' },
  { v: 3, l: 'NR3' },
  { v: 4, l: 'NR4' },
  { v: 5, l: 'NNR' },
]
const EQ_BANDS = ['32', '63', '125', '250', '500', '1k', '2k', '4k', '8k', '16k']

function dsp(patch: Partial<RxSettings>) {
  sendCommand('set_dsp', patch)
}

function useLocalSlider(serverVal: number, key: string, cmd: string, field: string) {
  const [local, setLocal] = useState<number | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useEffect(
    () => () => {
      if (timer.current) clearTimeout(timer.current)
    },
    [],
  )
  const value = local ?? serverVal
  const onChange = (v: number) => {
    setLocal(v)
    sendDebounced(key, cmd, { [field]: v })
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(() => setLocal(null), 600)
  }
  return { value, onChange }
}

const CHANNELS: { id: 'L' | 'LR' | 'R'; label: string; tip: string }[] = [
  { id: 'L', label: 'L', tip: 'left speaker only' },
  { id: 'LR', label: 'L+R', tip: 'both speakers' },
  { id: 'R', label: 'R', tip: 'right speaker only' },
]

/** One receiver's own mute (under the master MUTE): lit red while it is silent. */
function VfoMute({ on, onClick, vfo }: { on: boolean; onClick: () => void; vfo: 'A' | 'B' }) {
  return (
    <button
      type="button"
      onClick={onClick}
      data-testid={`vfo-${vfo.toLowerCase()}-mute`}
      data-on={on ? 'true' : 'false'}
      title={on ? `VFO ${vfo} is muted: click to hear it` : `Mute VFO ${vfo} only`}
      className={`shrink-0 rounded border px-1.5 py-0.5 font-mono text-[10px] font-bold leading-none ${
        on ? 'animate-pulse border-rose-500 bg-rose-600 text-white' : 'border-slate-700 text-slate-400 hover:bg-slate-800'
      }`}
    >
      {on ? 'MUTED' : 'M'}
    </button>
  )
}

function ChannelGroup({
  tag,
  tone,
  active,
  dimmed,
  onSelect,
  testPrefix,
}: {
  tag: ReactNode
  tone: 'sky' | 'amber'
  active: 'L' | 'R' | 'LR'
  dimmed?: boolean
  onSelect: (ch: 'L' | 'LR' | 'R') => void
  testPrefix: string
}) {
  return (
    <div className={`inline-flex items-center gap-0.5 rounded border border-slate-800 bg-slate-950/70 px-1 py-0.5 ${dimmed ? 'opacity-60' : ''}`}>
      <span className={`mr-0.5 font-mono text-[10px] font-bold ${tone === 'amber' ? 'text-amber-400' : 'text-sky-400'}`}>{tag}</span>
      {CHANNELS.map((c) => {
        const on = active === c.id
        return (
          <button
            key={c.id}
            type="button"
            onClick={() => onSelect(c.id)}
            data-testid={`${testPrefix}-${c.id}`}
            title={`${testPrefix.toUpperCase()}: ${c.tip}`}
            className={`rounded px-1.5 py-0.5 font-mono text-[10px] leading-none transition-colors ${
              on
                ? tone === 'amber'
                  ? 'bg-amber-600 text-slate-950 font-semibold'
                  : 'bg-sky-600 text-white font-semibold'
                : 'text-slate-400 hover:bg-slate-800 hover:text-slate-200'
            }`}
          >
            {c.label}
          </button>
        )
      })}
    </div>
  )
}

export default function RxDspPanel() {
  const rx = useRadio((s) => s.rx)
  const lna = useRadio((s) => s.lnaDb)
  const mode = useRadio((s) => s.mode)
  const low = useRadio((s) => s.filterLow)
  const high = useRadio((s) => s.filterHigh)
  const rx2On = useRadio((s) => s.server?.rx2_enabled ?? false)
  const rx2 = useRadio((s) => s.server?.rx2)
  const masterAfServer = useRadio((s) => s.server?.master_af_db ?? 0)
  const masterMute = useRadio((s) => s.server?.master_mute ?? false)

  const vfoAVol = useLocalSlider(rx?.AFGainDb ?? 0, 'af-set_dsp', 'set_dsp', 'AFGainDb')
  const vfoBVol = useLocalSlider(rx2?.AFGainDb ?? 0, 'af-set_rx2_dsp', 'set_rx2_dsp', 'AFGainDb')
  const masterAf = useLocalSlider(masterAfServer, 'af-master', 'set_master_af', 'db')

  if (!rx) return <Card title="Receive · DSP">—</Card>
  const presets = filterPresets(mode, rx.CWPitch || 600)
  const act = activeFilterPreset(presets, low, high)
  const sideA = speakerChannel(rx.Out, rx.Pan ?? 0, rx2On)
  const sideB = speakerChannel(rx2?.Out, rx2?.Pan ?? 1, true)
  const fmtDb = (v: number) => `${v > 0 ? '+' : ''}${v.toFixed(0)} dB`

  return (
    <Card title="Receive · DSP" right={<span className="font-mono text-[11px] text-slate-500">{mode} {Math.round(low)}…{Math.round(high)} Hz</span>}>
      {/* Compact VFO A & VFO B volume sliders ABOVE AF Gain */}
      <div className="mb-1.5 grid grid-cols-1 gap-2 sm:grid-cols-2" data-testid="vfo-volumes">
        <div className="flex items-center gap-1.5 text-xs">
          <span className="w-11 shrink-0 font-mono text-[11px] font-semibold text-sky-400">VFO A</span>
          <input
            type="range"
            min={-40}
            max={20}
            step={1}
            value={vfoAVol.value}
            data-testid="vfo-a-vol"
            onChange={(e) => vfoAVol.onChange(Number(e.target.value))}
            className="h-1 min-w-0 flex-1 cursor-pointer accent-sky-500"
            title="VFO A (RX A) volume (dB)"
          />
          <span className="w-11 shrink-0 text-right font-mono text-[11px] tabular-nums text-slate-300" data-testid="vfo-a-vol-value">
            {fmtDb(vfoAVol.value)}
          </span>
          <VfoMute on={rx.Mute} onClick={() => dsp({ Mute: !rx.Mute })} vfo="A" />
        </div>
        {rx2 && (
          <div className={`flex items-center gap-1.5 text-xs ${!rx2On ? 'opacity-65' : ''}`}>
            <Pill
              on={rx2On}
              tone="amber"
              onClick={() => sendCommand('set_rx2', { on: !rx2On })}
              testId="rx2-af-power"
              title="VFO B (RX2): click to switch the second receiver on / off"
            >
              VFO B
            </Pill>
            <input
              type="range"
              min={-40}
              max={20}
              step={1}
              value={vfoBVol.value}
              data-testid="vfo-b-vol"
              onChange={(e) => vfoBVol.onChange(Number(e.target.value))}
              className="h-1 min-w-0 flex-1 cursor-pointer accent-amber-500"
              title="VFO B (RX B) volume (dB)"
            />
            <span className="w-11 shrink-0 text-right font-mono text-[11px] tabular-nums text-slate-300" data-testid="vfo-b-vol-value">
              {fmtDb(vfoBVol.value)}
            </span>
            <VfoMute on={rx2.Mute} onClick={() => sendCommand('set_rx2_dsp', { Mute: !rx2.Mute })} vfo="B" />
          </div>
        )}
      </div>

      {/* Master AF Gain + inline L / L+R / R channel selector for VFO A & VFO B + MUTE */}
      <div className="mb-2 flex flex-wrap items-center gap-1.5 text-xs" data-testid="af-gain-row">
        <span className="w-12 shrink-0 text-slate-400">AF Gain</span>
        <input
          type="range"
          min={-40}
          max={20}
          step={1}
          value={masterAf.value}
          data-testid="af-gain"
          onChange={(e) => masterAf.onChange(Number(e.target.value))}
          className="h-1.5 min-w-[70px] flex-1 cursor-pointer accent-sky-500"
        />
        <span className="w-11 shrink-0 text-right font-mono tabular-nums text-slate-200" data-testid="af-gain-value">
          {fmtDb(masterAf.value)}
        </span>
        <ChannelGroup tag="A" tone="sky" active={sideA} onSelect={(Out) => dsp({ Out })} testPrefix="vfo-a-ch" />
        {rx2 && (
          <ChannelGroup
            tag="B"
            tone="amber"
            active={sideB}
            dimmed={!rx2On}
            onSelect={(Out) => sendCommand('set_rx2_dsp', { Out })}
            testPrefix="vfo-b-ch"
          />
        )}
        <Pill on={masterMute} tone="rose" onClick={() => sendCommand('set_master_af', { mute: !masterMute })} testId="mute">
          MUTE
        </Pill>
      </div>

      {/* The live IF spectrum, the full width of the card; filter presets and Lo / Hi on its bar */}
      <div className="mb-2">
        <IfSpectrum
          toolbar={
            <>
              <span className="ml-1 flex flex-wrap gap-0.5" data-testid="filters">
                {presets.map((p, i) => (
                  <Pill
                    key={p.label}
                    on={i === act}
                    onClick={() => sendCommand('set_filter', { low: p.low, high: p.high })}
                    title={`Filter ${i + 1}: ${p.low}…${p.high} Hz`}
                    testId={`filter-${i + 1}`}
                    className="px-1.5 py-0.5 text-[10px]"
                  >
                    {p.label}
                  </Pill>
                ))}
              </span>
              <label className="ml-1 flex items-center gap-0.5 text-slate-400" title="Filter low edge (Hz)">
                Lo
                <NumericInput
                  step={10}
                  min={-12000}
                  max={12000}
                  value={Math.round(low)}
                  onCommit={(v) => {
                    if (v != null) sendDebounced('flt', 'set_filter', { low: Math.min(v, high - 50), high }, 120)
                  }}
                  className="w-14 rounded border border-slate-800 bg-slate-950 px-1 py-0 font-mono text-[11px] text-slate-200 outline-none focus:border-sky-500"
                />
              </label>
              <label className="flex items-center gap-0.5 text-slate-400" title="Filter high edge (Hz)">
                Hi
                <NumericInput
                  step={10}
                  min={-12000}
                  max={12000}
                  value={Math.round(high)}
                  onCommit={(v) => {
                    if (v != null) sendDebounced('flt', 'set_filter', { low, high: Math.max(v, low + 50) }, 120)
                  }}
                  className="w-14 rounded border border-slate-800 bg-slate-950 px-1 py-0 font-mono text-[11px] text-slate-200 outline-none focus:border-sky-500"
                />
              </label>
            </>
          }
        />
      </div>

      {/* RF / LNA moved below the Filter section */}
      <Slider
        label="RF / LNA"
        value={lna}
        min={-12}
        max={48}
        unit=" dB"
        testId="lna"
        onChange={(v) => sendDebounced('lna', 'set_lna', { db: v })}
        right={
          <Pill onClick={() => sendCommand('set_lna', { db: 0 })} title="LNA 0 dB">
            0 dB
          </Pill>
        }
      />

      <div className="mb-1 text-xs text-slate-400">AGC</div>
      <div className="mb-1 flex flex-wrap gap-1" data-testid="agc">
        {AGC.map((a) => (
          <Pill key={a.l} on={rx.AGC === a.v} onClick={() => dsp({ AGC: a.v })} testId={`agc-${a.l}`}>
            {a.l}
          </Pill>
        ))}
      </div>
      {rx.AGC === 0 ? (
        <Slider
          label="AGC Fixed Gain"
          value={rx.AGCFixedGainDb}
          min={0}
          max={90}
          unit=" dB"
          testId="agc-fixed"
          onChange={(v) => sendDebounced('agcf', 'set_dsp', { AGCFixedGainDb: v })}
        />
      ) : (
        <Slider
          label="AGC-T (Max Gain)"
          value={rx.AGCMaxGainDb}
          min={30}
          max={120}
          unit=" dB"
          testId="agc-t"
          onChange={(v) => sendDebounced('agct', 'set_dsp', { AGCMaxGainDb: v })}
        />
      )}

      <div className="mb-1 text-xs text-slate-400">Noise</div>
      <div className="flex flex-wrap gap-1" data-testid="noise">
        <Pill on={rx.NB} onClick={() => dsp({ NB: !rx.NB })} testId="nb">NB</Pill>
        <Pill on={rx.NB2} onClick={() => dsp({ NB2: !rx.NB2 })} testId="nb2">NB2</Pill>
        {NR.map((n) => (
          <Pill key={n.l} on={rx.NR === n.v} onClick={() => dsp({ NR: rx.NR === n.v ? 0 : n.v })} testId={`nr-${n.l}`}>
            {n.l}
          </Pill>
        ))}
        <Pill on={rx.ANF} onClick={() => dsp({ ANF: !rx.ANF })} testId="anf">ANF</Pill>
        <Pill on={rx.SNB} onClick={() => dsp({ SNB: !rx.SNB })} testId="snb">SNB</Pill>
      </div>

      <Rx2Section />

      <Collapsible title={`RX EQ ${rx.EQEnabled ? '(on)' : '(off)'}`}>
        <div className="mb-2 flex items-center gap-2">
          <Pill on={rx.EQEnabled} onClick={() => dsp({ EQEnabled: !rx.EQEnabled })}>EQ</Pill>
          <Pill onClick={() => dsp({ EQ: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0] })}>Flat</Pill>
        </div>
        <BandSliders
          labels={EQ_BANDS}
          values={rx.EQ.slice(1)}
          min={-12}
          max={12}
          onChange={(i, v) => {
            const eq = [...rx.EQ]
            eq[i + 1] = v
            sendDebounced('rxeq', 'set_dsp', { EQ: eq }, 80)
          }}
        />
      </Collapsible>
    </Card>
  )
}
