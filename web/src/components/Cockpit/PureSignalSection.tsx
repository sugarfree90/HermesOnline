// SPDX-License-Identifier: GPL-2.0-or-later
// PureSignal (T10B): arm / PS-A / single calibration, the two-tone test
// signal it calibrates on, and calcc's status. Arming switches the HL2 to
// four receivers; it never transmits by itself.
import { useState } from 'react'
import type { PSSettings } from '../../api/types.ts'
import { getSession, sendCommand, sendDebounced } from '../../net/session.ts'
import { useRadio } from '../../store/radioStore.ts'
import { inBandplan } from '../Panafall/bandplan.ts'
import PsAmpView from './PsAmpView.tsx'
import { Pill, Slider } from './ui.tsx'

function setPS(patch: Partial<PSSettings> & { TxLNADb?: number }) {
  sendCommand('set_ps', patch)
}

/** WDSP feedback level: ~150 ideal; below ~90 or above ~200 calcc struggles. */
export function feedbackTone(fb: number): string {
  if (fb <= 0) return 'text-slate-500'
  if (fb < 90 || fb > 200) return 'text-rose-400'
  if (fb < 128 || fb > 181) return 'text-amber-300'
  return 'text-emerald-400'
}

function PSLiveStatus() {
  const info = useRadio((s) => s.meters?.ps)
  if (!info) return null
  return (
    <span className="ml-auto font-mono tabular-nums text-[11px]" data-testid="ps-status">
      <span className={info.correcting ? 'text-emerald-400' : 'text-slate-400'}>{info.correcting ? 'CORR' : info.state}</span>{' '}
      <span className={feedbackTone(info.feedback)} title="feedback level (≈150 ideal)">
        FB {info.feedback}
      </span>{' '}
      <span className="text-slate-500" title="successful / attempted calibrations">
        {info.cal_ok}/{info.cal_tries}
      </span>
    </span>
  )
}

function PSFeedbackExtra({ lna, hwPeak, txDelayNs }: { lna: number; hwPeak: number; txDelayNs: number }) {
  const info = useRadio((s) => s.meters?.ps)
  return (
    <>
      {info && info.check !== 0 && (
        <div className="mb-1 text-[11px] text-amber-300" data-testid="ps-check">
          {info.check & 2 ? 'Envelope buckets not filled: drive the two-tone up to the HW peak (or lower the HW peak). ' : ''}
          {info.check & 1 ? 'Solution rejected (differs too much from the previous one).' : ''}
        </div>
      )}
      <Slider
        label={`HW peak${info && info.ref_peak > 0 ? ` (TX peak seen ${info.ref_peak.toFixed(3)})` : ''}`}
        value={hwPeak}
        min={0.1}
        max={0.6}
        step={0.001}
        digits={3}
        unit=""
        testId="ps-hwpeak"
        onChange={(v) => sendDebounced('pshw', 'set_ps', { HWPeak: v })}
      />
      <Slider label="TX PGA (feedback level)" value={lna} min={-12} max={12} unit=" dB" testId="ps-txlna" onChange={(v) => sendDebounced('pslna', 'set_ps', { TxLNADb: v })} />
      <Slider label="Feedback delay" value={txDelayNs} min={0} max={1000} step={10} unit=" ns" testId="ps-delay" onChange={(v) => sendDebounced('psdel', 'set_ps', { TxDelayNs: v })} />
    </>
  )
}

export default function PureSignalSection() {
  const [ampViewOpen, setAmpViewOpen] = useState(false)
  const ps = useRadio((s) => s.server?.ps)
  const lna = useRadio((s) => s.server?.ps_tx_lna_db ?? -12)
  const tune = useRadio((s) => s.tune)
  const mine = useRadio((s) => s.txMine)
  const twoTone = useRadio((s) => s.txAudio?.TwoTone ?? false)
  const keyed = useRadio((s) => s.mox || s.tune)
  const bandplan = useRadio((s) => s.bandplan)
  const txFreq = useRadio((s) => (s.split ? s.vfoB : s.vfoA))
  if (!ps) return null
  const on = ps.Enabled
  const tt = tune && mine && twoTone
  const outOfBand = !tt && bandplan.block_tx_outside && !inBandplan(bandplan.region, txFreq)
  return (
    <div className="mb-2 rounded border border-sky-400/20 bg-sky-400/[0.03] p-2" data-testid="ps">
      <div className="mb-1 flex flex-wrap items-center gap-1">
        <Pill on={on} tone="amber" onClick={() => setPS({ Enabled: !on })} testId="ps-toggle" title={keyed ? 'unkey first' : 'arm PureSignal (HL2 switches to 4 receivers)'}>
          PS
        </Pill>
        <Pill on={on && ps.Auto} onClick={() => setPS({ Auto: !ps.Auto })} testId="ps-auto" title="PS-A: re-calibrate continuously while transmitting (off: hold the last correction)">
          PS-A
        </Pill>
        {on && !ps.Auto && (
          <Pill onClick={() => sendCommand('ps_cal', {})} testId="ps-cal" title="one calibration at the next transmission">
            CAL
          </Pill>
        )}
        {on && (
          <Pill onClick={() => sendCommand('ps_reset', {})} testId="ps-reset" title="drop the correction and start over">
            RESET
          </Pill>
        )}
        {on && (
          <Pill on={ampViewOpen} tone="sky" onClick={() => setAmpViewOpen(true)} testId="ps-ampview" title="PureSignal linearity chart (gain / magnitude and phase, AmpView)">
            AmpView
          </Pill>
        )}
        <Pill
          on={tt}
          tone="rose"
          disabled={outOfBand}
          onClick={() => void getSession()?.ptt(!tt, true, true).catch(() => undefined)}
          testId="two-tone"
          title={outOfBand ? `Outside the IARU R${bandplan.region} band plan` : 'transmit the two-tone test signal (700 + 1900 Hz) at the current drive'}
        >
          2-TONE
        </Pill>
        {on && <PSLiveStatus />}
      </div>
      {on && <PSFeedbackExtra lna={lna} hwPeak={ps.HWPeak} txDelayNs={ps.TxDelayNs} />}
      {ampViewOpen && <PsAmpView onClose={() => setAmpViewOpen(false)} />}
    </div>
  )
}
