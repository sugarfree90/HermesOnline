// SPDX-License-Identifier: GPL-2.0-or-later
// Card B: TX audio, power and compression. Everyday use needs the three
// big sliders and the presets; CFC / EQ / leveler / gate live under
// "Advanced DSP".
import PureSignalSection from './PureSignalSection.tsx'
import { memo, useCallback, useEffect, useRef, useState } from 'react'
import type { ModeName, TxSettings } from '../../api/types.ts'
import { micLiveEnabled, setMicLiveEnabled } from '../../net/micLevel.ts'
import { getSession, selectedMicId, sendCommand, sendDebounced, setSelectedMicId } from '../../net/session.ts'
import { useRadio } from '../../store/radioStore.ts'
import MicTest from '../MicTest.tsx'
import { inBandplan } from '../Panafall/bandplan.ts'
import CwxPanel from './CwxPanel.tsx'
import TxKeys from './TxKeys.tsx'
import { BUILTIN_TX_PRESETS, compressionPatch, presetMatches, tuneLevelToPower, txFilterError, txFilterPresets } from './logic.ts'
import { BandSliders, Card, Collapsible, LevelBar, Pill, Slider } from './ui.tsx'

interface SavedPreset {
  id: string
  name: string
  mode?: string
  tx: Partial<TxSettings>
}

const EQ_BANDS = ['32', '63', '125', '250', '500', '1k', '2k', '4k', '8k', '16k']
const CFC_BANDS = ['100', '200', '400', '600', '800', '1k', '1.5k', '2k', '2.5k', '3k']
/** Fields a saved preset captures. */
const PRESET_KEYS: (keyof TxSettings)[] = [
  'MicGainDb', 'PhaseRotator', 'Leveler', 'LevelerTopDb', 'CFC', 'CFCPreset', 'CFCCustom', 'CFCPrecompDb',
  'Compressor', 'CompressorDb', 'CESSB', 'EQEnabled', 'EQ', 'GateEnabled', 'GateThresholdDb',
]

function tx(patch: Partial<TxSettings>) {
  sendCommand('set_tx_audio', patch)
}

/** Isolated TX meters: only subscribes to 20 Hz meters while actually transmitting. */
const TxLiveMeters = memo(function TxLiveMeters({ transmitting }: { transmitting: boolean }) {
  const mic = useRadio((s) => (transmitting ? s.meters?.tx_mic_db ?? null : null))
  const comp = useRadio((s) => (transmitting ? s.meters?.tx_comp_gr_db ?? null : null))
  const alc = useRadio((s) => (transmitting ? Math.abs(s.meters?.tx_alc_db ?? 0) : null))
  return (
    <div className="mb-2" data-testid="tx-meters">
      <LevelBar label="MIC (aim −6…0)" value={mic} min={-40} max={5} warnAt={0} critAt={3} unit=" dBFS" testId="meter-mic" />
      <LevelBar label="COMP" value={comp} min={0} max={20} warnAt={15} critAt={18} testId="meter-comp" />
      <LevelBar label="ALC (≈0…3 dB)" value={alc} min={0} max={10} warnAt={3} critAt={6} unit=" dB" testId="meter-alc" />
    </div>
  )
})

/** Browsers give the microphone only to HTTPS (or localhost) pages. */
function InsecureMicHint() {
  const [port, setPort] = useState<string | null>(null)
  const secure = typeof window === 'undefined' || window.isSecureContext
  useEffect(() => {
    if (secure) return
    fetch('/api/health')
      .then((r) => r.json())
      .then((h: { https_port?: string }) => setPort(h.https_port ?? null))
      .catch(() => setPort(null))
  }, [secure])
  if (secure) return null
  const url = port ? `https://${location.hostname}:${port}${location.pathname}` : null
  return (
    <div className="mb-2 rounded border border-amber-600/60 bg-amber-950/40 px-2 py-1 text-[11px] text-amber-200" data-testid="mic-insecure">
      The microphone needs HTTPS: the browser blocks it on an http:// page.{' '}
      {url ? (
        <>
          Open{' '}
          <a className="font-semibold underline" href={url}>
            {url}
          </a>
          . The first time, install the{' '}
          <a className="underline" href="/hermes-ca.crt">
            station CA certificate
          </a>{' '}
          (Windows: Local Computer → Trusted Root Certification Authorities) and restart the browser.
        </>
      ) : (
        'Enable HTTPS on the server (HTTPS_ADDR) or open the page through a proxy with a certificate.'
      )}
    </div>
  )
}

function MicPicker() {
  const [devs, setDevs] = useState<MediaDeviceInfo[]>([])
  const [sel, setSel] = useState(selectedMicId() ?? '')
  const [open, setOpen] = useState(false)
  const [live, setLive] = useState(micLiveEnabled)
  const [loading, setLoading] = useState(false)
  const busy = useRef(false)
  // re-read the device list whenever the list is opened (a headset plugged in
  // since) and when the browser reports a change; a spinner shows meanwhile
  const refresh = useCallback(() => {
    const md = navigator.mediaDevices
    if (!md || busy.current) return
    busy.current = true
    setLoading(true)
    void md
      .enumerateDevices()
      .then((d) => setDevs(d.filter((x) => x.kind === 'audioinput')))
      .catch(() => undefined)
      .finally(() => {
        busy.current = false
        setLoading(false)
      })
  }, [])
  useEffect(() => {
    refresh()
    const md = navigator.mediaDevices
    md?.addEventListener?.('devicechange', refresh)
    return () => md?.removeEventListener?.('devicechange', refresh)
  }, [refresh, open])
  return (
    <div className="mb-2">
      <InsecureMicHint />
      <div className="flex items-center gap-2">
        <select
          value={sel}
          onPointerDown={refresh}
          onFocus={refresh}
          data-testid="mic-select"
          onChange={(e) => {
            setSel(e.target.value)
            setSelectedMicId(e.target.value)
            void getSession()?.openMic(e.target.value || undefined)
          }}
          className="min-w-0 flex-1 rounded bg-slate-800 px-1 py-1 text-xs text-slate-200"
          title="microphone (browser processing is always off)"
        >
          <option value="">Default microphone</option>
          {devs.map((d) => (
            <option key={d.deviceId} value={d.deviceId}>
              {d.label || `mic ${d.deviceId.slice(0, 6)}`}
            </option>
          ))}
        </select>
        <span className={`inline-block h-3.5 w-3.5 shrink-0 rounded-full border-2 border-slate-600 border-t-sky-400 ${loading ? 'animate-spin' : 'invisible'}`} title="refreshing the microphone list" data-testid="mic-refreshing" />
        <Pill on={open} onClick={() => setOpen(!open)} testId="mic-test">
          Test Mic
        </Pill>
        <Pill
          on={live}
          onClick={() => {
            const v = !live
            setLive(v)
            const s = getSession()
            if (s) s.setMicLive(v)
            else setMicLiveEnabled(v)
          }}
          testId="mic-live"
          title="Live mic level in the MOX button, also while receiving: the microphone stays open (nothing is sent until you transmit). Turn it off if a Bluetooth headset switches to its hands-free (mono) sound; the level then shows only while you talk."
        >
          Live
        </Pill>
      </div>
      {open && (
        <div className="mt-2 rounded-lg border border-slate-800 p-2">
          <MicTest deviceId={sel || undefined} />
        </div>
      )}
    </div>
  )
}

/** A number field committed on Enter / blur only (no command per keystroke); Esc reverts. */
function HzInput({ value, onCommit, testId }: { value: number; onCommit: (v: number) => void; testId?: string }) {
  const [draft, setDraft] = useState<string | null>(null)
  const cancel = useRef(false)
  return (
    <input
      inputMode="numeric"
      value={draft ?? String(Math.round(value))}
      onFocus={(e) => {
        cancel.current = false
        setDraft(String(Math.round(value)))
        e.currentTarget.select()
      }}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={() => {
        const n = Number((draft ?? '').replace(',', '.'))
        if (!cancel.current && draft != null && draft.trim() !== '' && Number.isFinite(n) && Math.round(n) !== Math.round(value)) onCommit(Math.round(n))
        setDraft(null)
      }}
      onKeyDown={(e) => {
        if (e.key === 'Enter') e.currentTarget.blur()
        if (e.key === 'Escape') {
          cancel.current = true
          e.currentTarget.blur()
        }
      }}
      className="w-14 rounded border border-slate-700 bg-slate-950 px-1 text-right font-mono text-xs text-slate-100 outline-none focus:border-sky-500"
      data-testid={testId}
    />
  )
}

/** TX passband: presets for the mode family plus exact edges; remembered per family by the server. */
export function TxFilterRow({ t, mode }: { t: TxSettings; mode: ModeName }) {
  const presets = txFilterPresets(mode)
  if (presets.length === 0) return null // CW: the keyer shapes the carrier
  const digital = mode === 'DIGU' || mode === 'DIGL'
  const commit = (low: number, high: number) => {
    const err = txFilterError(low, high)
    if (err) {
      useRadio.getState().pushAlert('cmd', err)
      return
    }
    sendCommand('set_tx_filter', { low, high })
  }
  return (
    <div className="mb-2 flex flex-wrap items-center gap-1 text-xs text-slate-400" data-testid="tx-filter">
      <span className="mr-1" title={`Transmitter passband (audio Hz). Remembered separately for ${digital ? 'digital modes (DIGU / DIGL)' : 'voice'}.`}>
        TX filter
      </span>
      {presets.map((p) => (
        <Pill key={p.label} on={t.FilterLow === p.low && t.FilterHigh === p.high} onClick={() => commit(p.low, p.high)} testId={`tx-filter-${p.label}`} title={`${p.low}–${p.high} Hz`}>
          {p.label}
        </Pill>
      ))}
      <HzInput value={t.FilterLow} onCommit={(v) => commit(v, t.FilterHigh)} testId="tx-filter-low" />
      <span>–</span>
      <HzInput value={t.FilterHigh} onCommit={(v) => commit(t.FilterLow, v)} testId="tx-filter-high" />
      <span>Hz</span>
    </div>
  )
}

/** HL2 with its PA delivers about 5 W at full drive (drive = power fraction). */
export const HL2_FULL_W = 5

/** Estimated HL2 output (W) for drive % (power) and, for TUNE, the carrier level %. */
export function estimateOutputW(pa: boolean, drivePct: number, levelPct = 100): number {
  if (!pa) return 0
  return (HL2_FULL_W * drivePct * levelPct) / 10000
}

function fmtW(w: number): string {
  return w >= 1 ? `${w.toFixed(1)} W` : `${Math.round(w * 1000)} mW`
}

/** Why the transmitter may put out (almost) nothing: PA off, drive capped. */
function OutputHint({ pa, drivePct, maxDrivePct, tunePct }: { pa: boolean; drivePct: number; maxDrivePct: number; tunePct: number }) {
  if (!pa) {
    return (
      <div className="mb-2 rounded border border-amber-600/60 bg-amber-950/40 px-2 py-1 text-[11px] text-amber-200" data-testid="tx-output-hint">
        HL2 PA is off: only a few mW at the output (the meter shows 0 W). Turn on <b>PA 5W</b> in Settings → HL2 / IO to transmit.
      </div>
    )
  }
  return (
    <div className="mb-2 text-[11px] text-slate-400" data-testid="tx-output-hint">
      Est. HL2 output: <span className="font-mono text-slate-200">~{fmtW(estimateOutputW(pa, drivePct))}</span>, TUNE{' '}
      <span className="font-mono text-slate-200">~{fmtW(estimateOutputW(pa, drivePct, tunePct))}</span>
      {maxDrivePct < 100 && (
        <span className="text-amber-300" title="Settings → Radio → TX safety limits → Max drive">
          {' '}· limit drive {maxDrivePct}% (Settings → Radio)
        </span>
      )}
    </div>
  )
}

export default function TxAudioPanel() {
  const t = useRadio((s) => s.txAudio)
  const drive = useRadio((s) => s.drivePct)
  const maxDrive = useRadio((s) => Math.round((s.server?.max_drive ?? 1) * 100))
  const pa = useRadio((s) => s.server?.pa ?? false)
  const mode = useRadio((s) => s.mode)
  const transmitting = useRadio((s) => s.mox && s.txMine)
  const bandplan = useRadio((s) => s.bandplan)
  const txFreq = useRadio((s) => s.txHz) // VFO A / B (split) plus XIT

  const [saved, setSaved] = useState<SavedPreset[]>([])
  const [savingPreset, setSavingPreset] = useState(false)
  const [presetName, setPresetName] = useState('')

  const loadPresets = useCallback(() => {
    fetch('/api/presets/tx', { credentials: 'same-origin' })
      .then((r) => (r.ok ? r.json() : []))
      .then((p: SavedPreset[]) => setSaved(Array.isArray(p) ? p : []))
      .catch(() => setSaved([]))
  }, [])
  useEffect(loadPresets, [loadPresets])

  if (!t) return <Card title="Transmit · Audio">—</Card>

  const outOfBand = bandplan.block_tx_outside && !inBandplan(bandplan.region, txFreq)

  const commitPreset = async () => {
    const name = presetName.trim()
    if (!name) return
    const body: Partial<TxSettings> = {}
    for (const k of PRESET_KEYS) (body as Record<string, unknown>)[k] = t[k]
    await fetch('/api/presets/tx', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name, mode, tx: body }),
    })
    setPresetName('')
    setSavingPreset(false)
    loadPresets()
  }
  const deletePreset = async (id: string) => {
    await fetch(`/api/presets/tx/${encodeURIComponent(id)}`, { method: 'DELETE', credentials: 'same-origin' })
    loadPresets()
  }

  const compDb = t.Compressor ? t.CompressorDb : 0
  return (
    <Card title="Transmit · Audio" right={<span className={`text-[11px] font-semibold ${transmitting ? 'text-rose-400' : outOfBand ? 'text-amber-300' : 'text-slate-500'}`}>{transmitting ? 'ON AIR' : outOfBand ? 'OUT OF BAND' : ''}</span>}>
      <TxKeys outOfBand={outOfBand} region={bandplan.region} />
      <OutputHint pa={pa} drivePct={drive} maxDrivePct={maxDrive} tunePct={tuneLevelToPower(t.TuneLevel)} />
      {(mode === 'CWU' || mode === 'CWL') && <CwxPanel />}
      {t.Monitor &&<Slider label="Monitor" value={Math.round(t.MonitorGain * 100)} min={0} max={100} unit="%" onChange={(v) => sendDebounced('mon', 'set_tx_audio', { MonitorGain: v / 100 })} />}

      <Slider label={maxDrive < 100 ? `Drive / Power (max ${maxDrive} %)` : 'Drive / Power'} value={drive} min={0} max={maxDrive} unit="%" testId="drive" onChange={(v) => sendDebounced('drive', 'set_drive', { power: v / 100 })} />
      <Slider label="Mic gain" value={t.MicGainDb} min={-10} max={25} unit=" dB" testId="mic-gain" onChange={(v) => sendDebounced('mic', 'set_tx_audio', { MicGainDb: v })} />
      <Slider label="Compression (COMP + CESSB)" value={compDb} min={0} max={20} unit=" dB" testId="compression" onChange={(v) => sendDebounced('comp', 'set_tx_audio', compressionPatch(v))} />
      <TxFilterRow t={t} mode={mode} />

      <div className="mb-2 flex flex-wrap items-center gap-1" data-testid="tx-presets">
        {BUILTIN_TX_PRESETS.map((p) => (
          <Pill key={p.id} on={presetMatches(t, p.tx)} onClick={() => tx(p.tx)} testId={`preset-${p.id}`}>
            {p.name}
          </Pill>
        ))}
        {saved.map((p) => (
          <span key={p.id} className="flex">
            <Pill on={presetMatches(t, p.tx)} onClick={() => tx(p.tx)} className="rounded-r-none" title={p.mode ? `saved for ${p.mode}` : undefined}>
              {p.name}
            </Pill>
            <button type="button" onClick={() => void deletePreset(p.id)} className="rounded-r-md border border-l-0 border-slate-700 bg-slate-800 px-1 text-xs text-slate-500 hover:text-rose-400" title="delete preset">
              ×
            </button>
          </span>
        ))}
        {savingPreset ? (
          <form
            className="flex items-center gap-1"
            onSubmit={(e) => {
              e.preventDefault()
              void commitPreset()
            }}
          >
            <input
              autoFocus
              value={presetName}
              onChange={(e) => setPresetName(e.target.value)}
              placeholder="Preset name"
              className="w-28 rounded border border-sky-500 bg-slate-950 px-1.5 py-0.5 text-xs text-slate-100 outline-none"
            />
            <Pill on tone="emerald" onClick={() => void commitPreset()}>OK</Pill>
            <Pill onClick={() => { setSavingPreset(false); setPresetName('') }}>×</Pill>
          </form>
        ) : (
          <Pill onClick={() => setSavingPreset(true)} title="save the current TX audio as a preset">
            + Save
          </Pill>
        )}
      </div>

      <TxLiveMeters transmitting={transmitting} />

      <PureSignalSection />

      <MicPicker />

      <Collapsible title="Advanced DSP (CFC / EQ)" testId="tx-advanced">
        <div className="mb-2 flex flex-wrap gap-1">
          <Pill on={t.Leveler} onClick={() => tx({ Leveler: !t.Leveler })}>Leveler</Pill>
          <Pill on={t.PhaseRotator} onClick={() => tx({ PhaseRotator: !t.PhaseRotator })}>Phase rot.</Pill>
          <Pill on={t.GateEnabled} onClick={() => tx({ GateEnabled: !t.GateEnabled })}>Gate</Pill>
          <Pill on={t.CESSB} onClick={() => tx({ CESSB: !t.CESSB })} title="controlled-envelope SSB (with the compressor)">CESSB</Pill>
        </div>
        {t.GateEnabled && <Slider label="Gate threshold" value={t.GateThresholdDb} min={-80} max={-10} unit=" dBFS" onChange={(v) => sendDebounced('gate', 'set_tx_audio', { GateThresholdDb: v })} />}
        {t.Leveler && <Slider label="Leveler max gain" value={t.LevelerTopDb} min={0} max={15} unit=" dB" onChange={(v) => sendDebounced('lvl', 'set_tx_audio', { LevelerTopDb: v })} />}

        <div className="mb-1 mt-2 flex items-center gap-2 text-xs text-slate-400">
          <Pill on={t.CFC} onClick={() => tx({ CFC: !t.CFC })}>CFC</Pill>
          <select value={t.CFCPreset} onChange={(e) => tx({ CFCPreset: e.target.value as TxSettings['CFCPreset'] })} className="rounded bg-slate-800 px-1 py-0.5 text-xs text-slate-200">
            <option value="natural">Natural</option>
            <option value="dx_punch">DX Punch</option>
            <option value="contest">Contest</option>
            <option value="custom">Custom</option>
          </select>
          <span>compression per band (dB)</span>
        </div>
        {t.CFCPreset === 'custom' && (
          <BandSliders
            labels={CFC_BANDS}
            values={t.CFCCustom.G.map((g) => Math.round(g))}
            min={0}
            max={15}
            onChange={(i, v) => {
              const G = [...t.CFCCustom.G]
              G[i] = v
              sendDebounced('cfc', 'set_tx_audio', { CFCPreset: 'custom', CFCCustom: { ...t.CFCCustom, G } }, 80)
            }}
          />
        )}

        <div className="mb-1 mt-3 flex items-center gap-2 text-xs text-slate-400">
          <Pill on={t.EQEnabled} onClick={() => tx({ EQEnabled: !t.EQEnabled })}>TX EQ</Pill>
          <Pill onClick={() => tx({ EQ: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0] })}>Flat</Pill>
        </div>
        <BandSliders
          labels={EQ_BANDS}
          values={t.EQ.slice(1)}
          min={-12}
          max={12}
          onChange={(i, v) => {
            const eq = [...t.EQ]
            eq[i + 1] = v
            sendDebounced('txeq', 'set_tx_audio', { EQ: eq }, 80)
          }}
        />
      </Collapsible>
    </Card>
  )
}
