// SPDX-License-Identifier: GPL-2.0-or-later
// Settings: Radio & IARU Bandplan, HL2 Filter Board (J16 OC), WebRTC stream,
// operator preferences, CAT rigctl, Amplifier field-mapping editor and the
// station access (password).
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import type { BandplanConfig, HL2Config } from '../../api/types.ts'
import { getSession } from '../../net/session.ts'
import { useDisplay } from '../../store/displayStore.ts'
import { usePanelConfig } from '../../store/panelConfigStore.ts'
import { operatorLabel, useOperator } from '../../store/operatorStore.ts'
import AccessSettings from './AccessSettings.tsx'
import { normalizeAmpPanelConfig, type AmpPanelConfig } from './ampPanelModel.ts'
import Hl2SettingsTab from './Hl2SettingsTab.tsx'
import PanelSourcesEditor from './PanelSourcesEditor.tsx'
import PowerSwitchSettings, { type PowerSwitchConfig } from './PowerSwitchSettings.tsx'
import {
  formatStateMap,
  jsonLeafPaths,
  parseStateMap,
  sleepMinutes,
  sleepSeconds,
  TOT_DEFAULT_S,
  TOT_MAX_S,
  TOT_MIN_S,
  TUNING_STEPS,
  txTimeoutText,
} from './logic.ts'
import { NumericInput, Pill } from './ui.tsx'

interface FieldMap {
  path: string
  scale?: number
  offset?: number
  warn_above?: number
  crit_above?: number
}
interface CustomField extends FieldMap {
  key: string
  label: string
  unit?: string
  precision?: number
}
interface CommandSpec {
  mqtt_payload?: string
  http_url?: string
  http_body?: string
}
interface AmpConfig {
  enabled: boolean
  source: string
  stale_timeout_sec?: number
  fields?: Record<string, FieldMap>
  state_map?: Record<string, string>
  custom_fields?: CustomField[]
  interlock_enabled: boolean
  fail_safe_on_disconnect?: boolean
  power_in_meter?: boolean
  power_meter_max_w?: number
  mqtt?: { broker?: string; username?: string; password?: string; client_id?: string; telemetry_topic?: string; command_topic?: string; band_publish_topic?: string; band_payload?: string; band_retain?: boolean }
  poll?: { url?: string; interval_ms?: number; timeout_ms?: number }
  push_token?: string
  commands?: Record<string, CommandSpec>
}
interface Config {
  hl2?: HL2Config
  ioboard?: { control?: boolean; atu_auto?: boolean }
  bandplan?: BandplanConfig
  webrtc?: { bitrate?: number; target_fps?: number }
  cat?: { enabled?: boolean; listen?: string; allow_ptt?: boolean }
  tci?: { enabled?: boolean; listen?: string; allow_ptt?: boolean }
  power_switch?: PowerSwitchConfig
  ext_cat?: {
    enabled?: boolean
    transport?: 'tcp' | 'serial'
    address?: string
    baud?: number
    poll_interval_ms?: number
    interlock_on_trip?: boolean
    follow_freq?: boolean
    follow_ant?: boolean
  }
  safety?: {
    max_drive?: number
    swr_limit?: number
    temp_limit_c?: number
    tot_s?: number
    tot_off?: boolean
    swr_protection?: boolean
    swr_wind_back?: boolean
    swr_tune_ignore_w?: number
  }
  amp?: AmpConfig
  amp_panel?: AmpPanelConfig
  [k: string]: unknown
}
interface RawSample {
  received_unix_ms: number
  source: string
  body: unknown
}

const STD_FIELDS: [string, string][] = [
  ['fwd_w', 'Forward power (W)'],
  ['ref_w', 'Reflected power (W)'],
  ['swr', 'SWR'],
  ['temp_c', 'Temperature (°C)'],
  ['voltage_v', 'Voltage (V)'],
  ['current_a', 'Current (A)'],
  ['band', 'Band'],
  ['state', 'State'],
  ['fault_reason', 'Fault reason'],
]
const TABS = ['Radio', 'HL2 / IO', 'Stream', 'Operator', 'CAT', 'AMP/ATU data', 'Access'] as const
type Tab = (typeof TABS)[number]

export type SettingsTab = (typeof TABS)[number]

const input = 'w-full rounded border border-slate-700 bg-slate-950 px-1.5 py-1 font-mono text-xs text-slate-100 outline-none focus:border-sky-500'

function Row({ label, children, hint }: { label: string; children: ReactNode; hint?: string }) {
  return (
    <label className="mb-2 grid grid-cols-[160px_1fr] items-center gap-2 text-xs text-slate-400">
      <span title={hint}>{label}</span>
      {children}
    </label>
  )
}

export default function SettingsModal({
  onClose,
  initialTab = 'Radio',
  onAccessChange,
  onLogout,
}: {
  onClose: () => void
  initialTab?: SettingsTab
  /** Settings → Access changed the password (the app re-reads the login state) */
  onAccessChange?: () => void
  /** signs this browser out (only when the station has a password) */
  onLogout?: () => void
}) {
  const [tab, setTab] = useState<Tab>(initialTab)
  const [cfg, setCfg] = useState<Config | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState(false)
  const [raw, setRaw] = useState<RawSample | null>(null)
  const [stateMapText, setStateMapText] = useState('')
  const prefs = useDisplay()
  const identity = useOperator((s) => s.identity)
  const setOpEditing = useOperator((s) => s.setEditing)
  const target = useRef<((path: string) => void) | null>(null)

  useEffect(() => {
    fetch('/api/config', { credentials: 'same-origin' })
      .then((r) => (r.ok ? r.json() : Promise.reject(new Error(`HTTP ${r.status}`))))
      .then((c: Config) => {
        const conf = c && typeof c === 'object' ? c : {}
        conf.amp ??= { enabled: false, source: 'mqtt', interlock_enabled: true }
        conf.hl2 ??= {}
        conf.bandplan = {
          region: conf.bandplan?.region === 2 ? 2 : conf.bandplan?.region === 3 ? 3 : 1,
          block_tx_outside: conf.bandplan?.block_tx_outside ?? true,
        }
        setCfg(conf)
        setStateMapText(formatStateMap(conf.amp.state_map))
      })
      .catch((e: Error) => setError(e.message))
  }, [])

  const loadRaw = () =>
    fetch('/api/amp/raw', { credentials: 'same-origin' })
      .then((r) => (r.ok ? r.json() : null))
      .then((s: RawSample | null) => setRaw(s))
      .catch(() => setRaw(null))
  useEffect(() => {
    if (tab === 'AMP/ATU data') void loadRaw()
  }, [tab])
  const leaves = useMemo(() => (raw?.body != null ? jsonLeafPaths(raw.body) : []), [raw])
  // every hook before the early return below (React needs the same hooks on each render)
  const ampPanel = useMemo(() => normalizeAmpPanelConfig(cfg?.amp_panel), [cfg?.amp_panel])

  if (!cfg) {
    return (
      <Modal onClose={onClose}>
        <p className="p-6 text-sm text-slate-400">{error ? `Cannot load configuration: ${error}` : 'Loading…'}</p>
      </Modal>
    )
  }
  const amp = cfg.amp!
  const bandplan = cfg.bandplan ?? { region: 1 as const, block_tx_outside: true }
  const setAmp = (p: Partial<AmpConfig>) => setCfg({ ...cfg, amp: { ...amp, ...p } })
  const setField = (k: string, p: Partial<FieldMap>) => {
    const fields = { ...(amp.fields ?? {}) }
    const next = { ...(fields[k] ?? { path: '' }), ...p }
    if (!next.path) delete fields[k]
    else fields[k] = next
    setAmp({ fields })
  }
  const setCustom = (i: number, p: Partial<CustomField>) => {
    const list = [...(amp.custom_fields ?? [])]
    list[i] = { ...list[i], ...p }
    setAmp({ custom_fields: list })
  }
  const setCmd = (name: string, p: Partial<CommandSpec>) => setAmp({ commands: { ...(amp.commands ?? {}), [name]: { ...(amp.commands?.[name] ?? {}), ...p } } })
  const pathInput = (value: string, onChange: (v: string) => void, placeholder = 'path') => (
    <input
      className={input}
      value={value}
      placeholder={placeholder}
      onFocus={() => (target.current = onChange)}
      onChange={(e) => onChange(e.target.value)}
    />
  )

  const save = async () => {
    setError(null)
    // Auto-sync any JSON-path panel data sources into amp.custom_fields so Go extracts them live.
    const mergedCustoms = [...(amp.custom_fields ?? [])]
    for (const s of ampPanel.sources) {
      if (s.kind === 'amp_custom' && s.json_path && s.json_path.trim() !== '') {
        const idx = mergedCustoms.findIndex((c) => c.key === s.target)
        const spec: CustomField = {
          key: s.target,
          label: s.label,
          path: s.json_path.trim(),
          unit: s.unit,
          precision: s.precision ?? 1,
          scale: s.scale,
          offset: s.offset,
          warn_above: s.warn_above,
          crit_above: s.crit_above,
        }
        if (idx >= 0) mergedCustoms[idx] = { ...mergedCustoms[idx], ...spec }
        else mergedCustoms.push(spec)
      }
    }
    const body: Config = {
      ...cfg,
      bandplan,
      hl2: cfg.hl2 ?? {},
      amp: { ...amp, custom_fields: mergedCustoms, state_map: parseStateMap(stateMapText) },
      amp_panel: ampPanel,
    }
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
    usePanelConfig.getState().setPanel(ampPanel, false)
    getSession()?.setStream(body.webrtc?.bitrate, body.webrtc?.target_fps)
    setSaved(true)
    setTimeout(() => setSaved(false), 2000)
  }

  return (
    <Modal onClose={onClose}>
      <div className="flex flex-wrap items-center gap-1 border-b border-slate-800 px-3 py-2">
        {TABS.map((t) => (
          <Pill key={t} on={tab === t} onClick={() => setTab(t)} testId={`settings-tab-${t}`}>
            {t}
          </Pill>
        ))}
        <span className="ml-auto flex items-center gap-2">
          {saved && <span className="text-xs text-emerald-400">saved</span>}
          {error && <span className="max-w-xs truncate text-xs text-rose-400" title={error}>{error}</span>}
          <Pill tone="emerald" on onClick={() => void save()} testId="settings-save">Save</Pill>
          <Pill onClick={onClose}>Close</Pill>
        </span>
      </div>
      <div className="max-h-[75vh] overflow-y-auto p-4">
        {tab === 'Radio' && (
          <div className="max-w-lg">
            <p className="mb-3 text-xs text-slate-400">
              S-meter and SWR calibration, radio sleep, the IARU band plan, the HL2 filters and the safety limits apply <b className="text-slate-200">as soon as you click Save</b>. The HL2 IP address and the sample rate need a container restart.
            </p>
            <Row label="HL2 address" hint="empty = broadcast discovery">
              <input className={input} placeholder="auto-discovery" value={cfg.hl2?.addr ?? ''} onChange={(e) => setCfg({ ...cfg, hl2: { ...cfg.hl2, addr: e.target.value } })} />
            </Row>
            <Row label="Sample rate">
              <select className={input} value={cfg.hl2?.sample_rate ?? 192000} onChange={(e) => setCfg({ ...cfg, hl2: { ...cfg.hl2, sample_rate: Number(e.target.value) } })}>
                {[48000, 96000, 192000, 384000].map((r) => (
                  <option key={r} value={r}>{r / 1000} kHz</option>
                ))}
              </select>
            </Row>
            <Row label="S-meter calibration (dB)" hint="offset added live to the S-meter and the spectrum">
              <NumericInput className={input} step={0.5} allowEmpty value={cfg.hl2?.smeter_cal_db ?? 0} onCommit={(v) => setCfg({ ...cfg, hl2: { ...cfg.hl2, smeter_cal_db: v ?? 0 } })} />
            </Row>
            <Row label="SWR bridge volt" hint="HL2 SWR bridge calibration (default 1.5)">
              <NumericInput className={input} step={0.01} min={0.1} allowEmpty value={cfg.hl2?.bridge_volt ?? 1.5} onCommit={(v) => setCfg({ ...cfg, hl2: { ...cfg.hl2, bridge_volt: v } })} />
            </Row>
            <Row label="Radio sleep (min)" hint="After this many minutes with no browser and no CAT / TCI client the server stops the HL2 stream: radio and server stop exchanging packets. Opening the page or a CAT / TCI connection wakes the radio in a fraction of a second. 0 = never, empty = 10 min.">
              <NumericInput
                className={input}
                min={0}
                max={1440}
                step={1}
                allowEmpty
                testId="hl2-sleep-min"
                value={sleepMinutes(cfg.hl2?.sleep_after_s)}
                onCommit={(v) => setCfg({ ...cfg, hl2: { ...cfg.hl2, sleep_after_s: sleepSeconds(v) } })}
              />
            </Row>
            <PowerSwitchSettings value={cfg.power_switch} onChange={(power_switch) => setCfg({ ...cfg, power_switch })} />

            <h3 className="mb-2 mt-5 text-xs font-semibold uppercase tracking-wide text-slate-400">Bandplan IARU</h3>
            <Row label="Region IARU">
              <select
                className={input}
                value={bandplan.region}
                data-testid="bandplan-region"
                onChange={(e) => setCfg({ ...cfg, bandplan: { ...bandplan, region: Number(e.target.value) as 1 | 2 | 3 } })}
              >
                <option value={1}>Region 1 (Europe / Africa / North Asia)</option>
                <option value={2}>Region 2 (Americas)</option>
                <option value={3}>Region 3 (South Asia / Pacific)</option>
              </select>
            </Row>
            <Row label="Block TX outside the band plan">
              <div>
                <Pill
                  on={bandplan.block_tx_outside}
                  tone="rose"
                  onClick={() => setCfg({ ...cfg, bandplan: { ...bandplan, block_tx_outside: !bandplan.block_tx_outside } })}
                  testId="bandplan-lock"
                >
                  {bandplan.block_tx_outside ? 'On (safe TX)' : 'Off'}
                </Pill>
              </div>
            </Row>

            <h3 className="mb-2 mt-5 text-xs font-semibold uppercase tracking-wide text-slate-400">TX safety limits</h3>
            <p className="mb-3 text-xs text-slate-500">
              Drive, SWR and temperature limits can only be stricter than the built-in ones (100 %, SWR 2.5, 55 °C); looser values are ignored. 0 / empty = built-in. The TX timeout can be
              any length, or off.
            </p>
            <Row label="Max drive (%)" hint="caps the Drive slider, TUNE, presets and CAT">
              <NumericInput className={input} min={0} max={100} step={1} allowEmpty testId="safety-max-drive" value={Math.round((cfg.safety?.max_drive ?? 0) * 100)} onCommit={(v) => setCfg({ ...cfg, safety: { ...cfg.safety, max_drive: (v ?? 0) / 100 } })} />
            </Row>
            <Row label="SWR limit" hint="1.2 … 2.5">
              <NumericInput className={input} min={0} max={2.5} step={0.1} allowEmpty value={cfg.safety?.swr_limit ?? 0} onCommit={(v) => setCfg({ ...cfg, safety: { ...cfg.safety, swr_limit: v } })} />
            </Row>
            <Row label="PA temperature limit (°C)" hint="30 … 55">
              <NumericInput className={input} min={0} max={55} step={1} allowEmpty value={cfg.safety?.temp_limit_c ?? 0} onCommit={(v) => setCfg({ ...cfg, safety: { ...cfg.safety, temp_limit_c: v } })} />
            </Row>
            {/* not a <Row>: that is a <label>, and a click on its text would flip the switch */}
            <div className="mb-2 grid grid-cols-[160px_1fr] items-center gap-2 text-xs text-slate-400">
              <span title="cuts off one transmission that lasts longer than this">TX timeout (TOT)</span>
              <div className="flex items-center gap-2">
                <Pill
                  on={!cfg.safety?.tot_off}
                  tone="emerald"
                  onClick={() => setCfg({ ...cfg, safety: { ...cfg.safety, tot_off: !cfg.safety?.tot_off } })}
                  testId="safety-tot"
                >
                  {cfg.safety?.tot_off ? 'Off (no limit)' : 'On'}
                </Pill>
                {!cfg.safety?.tot_off && (
                  <span className="flex items-center gap-1">
                    <NumericInput
                      className={`${input} w-20`}
                      min={TOT_MIN_S}
                      max={TOT_MAX_S}
                      step={30}
                      allowEmpty
                      placeholder={String(TOT_DEFAULT_S)}
                      testId="safety-tot-s"
                      value={cfg.safety?.tot_s || null}
                      onCommit={(v) => setCfg({ ...cfg, safety: { ...cfg.safety, tot_s: Math.round(v ?? 0) } })}
                    />
                    s (10 … 86400, empty = {TOT_DEFAULT_S})
                  </span>
                )}
              </div>
            </div>
            <p className={`-mt-1 mb-2 pl-[168px] text-xs ${cfg.safety?.tot_off ? 'text-amber-300/90' : 'text-slate-500'}`} data-testid="safety-tot-text">
              {txTimeoutText(cfg.safety)}
            </p>
            <Row label="SWR protection (shut-down)" hint="drops TX above the SWR limit or on an open antenna">
              <div className="flex items-center gap-2">
                <Pill
                  on={cfg.safety?.swr_protection !== false}
                  tone={cfg.safety?.swr_protection !== false ? 'emerald' : 'rose'}
                  onClick={() => setCfg({ ...cfg, safety: { ...cfg.safety, swr_protection: cfg.safety?.swr_protection === false } })}
                  testId="safety-swr-prot"
                >
                  {cfg.safety?.swr_protection !== false ? 'Enabled (recommended)' : 'OFF (dangerous!)'}
                </Pill>
              </div>
            </Row>
            <Row label="Auto SWR Power Wind-Back" hint="lowers the drive instead of dropping PTT at once">
              <div>
                <Pill
                  on={Boolean(cfg.safety?.swr_wind_back)}
                  tone="amber"
                  onClick={() => setCfg({ ...cfg, safety: { ...cfg.safety, swr_wind_back: !cfg.safety?.swr_wind_back } })}
                  testId="safety-swr-windback"
                >
                  {cfg.safety?.swr_wind_back ? 'On (foldback)' : 'Off'}
                </Pill>
              </div>
            </Row>
            <Row label="TUNE SWR ignore (W)" hint="0 … 5 W: ignores SWR spikes while an ATU tunes at low power (0 = off)">
              <NumericInput className={input} min={0} max={5} step={0.25} allowEmpty testId="safety-swr-tune-ignore" value={cfg.safety?.swr_tune_ignore_w ?? 0} onCommit={(v) => setCfg({ ...cfg, safety: { ...cfg.safety, swr_tune_ignore_w: v ?? 0 } })} />
            </Row>
          </div>
        )}
        {tab === 'HL2 / IO' && (
          <Hl2SettingsTab
            hl2={cfg.hl2 ?? {}}
            onChange={(hl2) => setCfg({ ...cfg, hl2 })}
            ioboard={cfg.ioboard}
            onChangeIO={(ioboard) => setCfg({ ...cfg, ioboard })}
          />
        )}
        {tab === 'Stream' && (
          <div className="max-w-lg">
            <p className="mb-3 text-xs text-slate-500">Applied to this browser on Save (the WebRTC session is renegotiated).</p>
            <Row label="Opus bitrate">
              <select className={input} value={cfg.webrtc?.bitrate ?? 48000} onChange={(e) => setCfg({ ...cfg, webrtc: { ...cfg.webrtc, bitrate: Number(e.target.value) } })}>
                {[24000, 32000, 48000, 64000, 96000, 128000].map((b) => (
                  <option key={b} value={b}>{b / 1000} kbps</option>
                ))}
              </select>
            </Row>
            <Row label="Spectrum target FPS">
              <select className={input} value={cfg.webrtc?.target_fps ?? 30} onChange={(e) => setCfg({ ...cfg, webrtc: { ...cfg.webrtc, target_fps: Number(e.target.value) } })}>
                {[10, 15, 20, 30, 45, 60].map((f) => (
                  <option key={f} value={f}>{f} fps</option>
                ))}
              </select>
            </Row>
          </div>
        )}
        {tab === 'Operator' && (
          <div className="max-w-lg">
            <p className="mb-3 text-xs text-slate-500">Stored in this browser only.</p>
            <Row label="Call sign / computer" hint="shown to the other operators of this station">
              <span className="flex items-center gap-2">
                <span className="font-mono text-sm text-amber-200">{operatorLabel(identity)}</span>
                <Pill onClick={() => setOpEditing(true)} testId="settings-operator-edit">Edit…</Pill>
              </span>
            </Row>
            <Row label="Space bar PTT">
              <select className={input} value={prefs.pttMode} onChange={(e) => prefs.set({ pttMode: e.target.value as 'hold' | 'toggle' })}>
                <option value="hold">Hold to talk</option>
                <option value="toggle">Press to toggle</option>
              </select>
            </Row>
            <Row label="Tuning step">
              <select className={input} value={prefs.stepHz} onChange={(e) => prefs.set({ stepHz: Number(e.target.value) })} data-testid="step-select">
              {TUNING_STEPS.map((s) => (
                  <option key={s} value={s}>
                    {s >= 1000 ? `${s / 1000} kHz` : `${s} Hz`}
                  </option>
                ))}
              </select>
            </Row>
            <p className="text-xs text-slate-500">Esc always drops MOX / TUNE. M mutes RX, ↑/↓ tune by the step, 1–6 select the filter width (up to 5 kHz).</p>
          </div>
        )}
        {tab === 'CAT' && (
          <div className="max-w-lg">
            <p className="mb-3 text-xs text-slate-500">
              Hamlib <b className="text-slate-300">NET rigctl</b> server for WSJT-X, JTDX, fldigi and loggers: choose rig “Hamlib NET rigctl”, network server{' '}
              <code className="text-slate-300">{'<server>'}:4532</code>. Applied on Save.
            </p>
            <div className="mb-3 flex gap-2">
              <Pill on={!!cfg.cat?.enabled} tone="emerald" onClick={() => setCfg({ ...cfg, cat: { ...cfg.cat, enabled: !cfg.cat?.enabled } })} testId="cat-enabled">
                Enabled
              </Pill>
              <Pill on={!!cfg.cat?.allow_ptt} tone="rose" onClick={() => setCfg({ ...cfg, cat: { ...cfg.cat, allow_ptt: !cfg.cat?.allow_ptt } })} testId="cat-ptt">
                Allow CAT PTT
              </Pill>
            </div>
            <Row label="Listen address">
              <input className={input} placeholder="0.0.0.0:4532" value={cfg.cat?.listen ?? ''} onChange={(e) => setCfg({ ...cfg, cat: { ...cfg.cat, listen: e.target.value } })} />
            </Row>
            <p className="text-xs text-slate-500">
              CAT PTT keys TX for the active browser operator: that browser must stay open — it supplies the TX audio (select the virtual audio cable of the
              digital-mode program as the microphone) and the safety heartbeat. Without a connected browser, CAT PTT is refused. The CAT port has no password: expose it only on
              the LAN / VPN.
            </p>
            <h3 className="mb-2 mt-6 text-sm font-semibold text-slate-300">TCI</h3>
            <p className="mb-3 text-xs text-slate-500">
              ExpertSDR <b className="text-slate-300">TCI</b> (WebSocket) for loggers, SDC, N1MM+, Log4OM and band-following programs: address{' '}
              <code className="text-slate-300">ws://{'<server>'}:40001</code>. Frequencies, mode, filter, split, drive, S-meter and PTT; no audio or IQ over TCI. Applied on Save.
            </p>
            <div className="mb-3 flex gap-2">
              <Pill on={!!cfg.tci?.enabled} tone="emerald" onClick={() => setCfg({ ...cfg, tci: { ...cfg.tci, enabled: !cfg.tci?.enabled } })} testId="tci-enabled">
                Enabled
              </Pill>
              <Pill on={!!cfg.tci?.allow_ptt} tone="rose" onClick={() => setCfg({ ...cfg, tci: { ...cfg.tci, allow_ptt: !cfg.tci?.allow_ptt } })} testId="tci-ptt">
                Allow TCI PTT
              </Pill>
            </div>
            <Row label="Listen address">
              <input className={input} placeholder="0.0.0.0:40001" value={cfg.tci?.listen ?? ''} onChange={(e) => setCfg({ ...cfg, tci: { ...cfg.tci, listen: e.target.value } })} />
            </Row>
            <p className="text-xs text-slate-500">
              TCI PTT follows the CAT rules: it keys TX for the active browser operator, whose browser supplies the audio and the heartbeat. PTT with audio over TCI
              (“trx:0,true,tci”, as WSJT-X in TCI mode sends) is refused: use Hamlib NET rigctl for WSJT-X. No password: LAN / VPN only.
            </p>

            <h3 className="mb-2 mt-6 text-sm font-semibold text-slate-300">External ATU / PA (Serial / TCP-CAT · Aries / Ganymede ZZ*)</h3>
            <p className="mb-3 text-xs text-slate-500">
              Control an external antenna tuner or amplifier over a serial port (<code>/dev/ttyUSB0</code>) or TCP CAT (<code>host:port</code>)
              with the Thetis / Kenwood commands <code>ZZFT</code>, <code>ZZOC/ZZOZ</code>, <code>ZZTU</code>, <code>ZZZS</code>, <code>ZZZA</code>.
            </p>
            <div className="mb-3 flex flex-wrap gap-2">
              <Pill on={!!cfg.ext_cat?.enabled} tone="emerald" onClick={() => setCfg({ ...cfg, ext_cat: { ...cfg.ext_cat, enabled: !cfg.ext_cat?.enabled } })} testId="extcat-enabled">
                Enabled
              </Pill>
              <Pill on={cfg.ext_cat?.follow_freq ?? true} onClick={() => setCfg({ ...cfg, ext_cat: { ...cfg.ext_cat, follow_freq: !(cfg.ext_cat?.follow_freq ?? true) } })}>
                Follow Freq (ZZFT)
              </Pill>
              <Pill on={cfg.ext_cat?.follow_ant ?? true} onClick={() => setCfg({ ...cfg, ext_cat: { ...cfg.ext_cat, follow_ant: !(cfg.ext_cat?.follow_ant ?? true) } })}>
                Follow Ant (ZZOC/OZ)
              </Pill>
              <Pill on={cfg.ext_cat?.interlock_on_trip ?? true} tone="rose" onClick={() => setCfg({ ...cfg, ext_cat: { ...cfg.ext_cat, interlock_on_trip: !(cfg.ext_cat?.interlock_on_trip ?? true) } })}>
                Trip Interlock (ZZZA)
              </Pill>
            </div>
            <Row label="Transport">
              <select className={input} value={cfg.ext_cat?.transport ?? 'tcp'} onChange={(e) => setCfg({ ...cfg, ext_cat: { ...cfg.ext_cat, transport: e.target.value as 'tcp' | 'serial' } })}>
                <option value="tcp">TCP Client (host:port)</option>
                <option value="serial">Serial (/dev/ttyUSB0)</option>
              </select>
            </Row>
            <Row label={cfg.ext_cat?.transport === 'serial' ? 'Serial device' : 'TCP address (host:port)'}>
              <input
                className={input}
                placeholder={cfg.ext_cat?.transport === 'serial' ? '/dev/ttyUSB0' : '127.0.0.1:5000'}
                value={cfg.ext_cat?.address ?? ''}
                onChange={(e) => setCfg({ ...cfg, ext_cat: { ...cfg.ext_cat, address: e.target.value } })}
                data-testid="extcat-addr"
              />
            </Row>
            {cfg.ext_cat?.transport === 'serial' && (
              <Row label="Baud rate">
                <select className={input} value={cfg.ext_cat?.baud ?? 38400} onChange={(e) => setCfg({ ...cfg, ext_cat: { ...cfg.ext_cat, baud: Number(e.target.value) } })}>
                  {[4800, 9600, 19200, 38400, 57600, 115200].map((b) => (
                    <option key={b} value={b}>{b}</option>
                  ))}
                </select>
              </Row>
            )}
            <Row label="Poll interval (ms)" hint="ZZZA/ZZZS status (min. 200 ms)">
              <NumericInput className={input} min={200} max={10000} step={100} allowEmpty value={cfg.ext_cat?.poll_interval_ms ?? 1000} onCommit={(v) => setCfg({ ...cfg, ext_cat: { ...cfg.ext_cat, poll_interval_ms: Math.round(v ?? 1000) } })} />
            </Row>
          </div>
        )}
        {tab === 'AMP/ATU data' && (
          <div className="grid gap-4 lg:grid-cols-[1fr_340px]">
            <div>
              <div className="mb-3 flex flex-wrap items-center gap-2">
                <Pill on={amp.enabled} tone="emerald" onClick={() => setAmp({ enabled: !amp.enabled })} testId="amp-enabled">Enabled</Pill>
                <Pill on={amp.interlock_enabled} tone="rose" onClick={() => setAmp({ interlock_enabled: !amp.interlock_enabled })} title="drop TX on FAULT / critical values">Interlock</Pill>
                <Pill on={!!amp.fail_safe_on_disconnect} onClick={() => setAmp({ fail_safe_on_disconnect: !amp.fail_safe_on_disconnect })} title="drop TX when telemetry goes stale while transmitting">Fail-safe on stale</Pill>
                <select className="rounded border border-slate-700 bg-slate-950 px-1.5 py-1 text-xs text-slate-100" value={amp.source} onChange={(e) => setAmp({ source: e.target.value })} data-testid="amp-source-select">
                  <option value="mqtt">MQTT</option>
                  <option value="http_push">HTTP push</option>
                  <option value="http_poll">HTTP poll</option>
                </select>
                <label className="flex items-center gap-1 text-xs text-slate-400">
                  stale after
                  <NumericInput className={`${input} w-14`} allowEmpty value={amp.stale_timeout_sec ?? 5} onCommit={(v) => setAmp({ stale_timeout_sec: v })} /> s
                </label>
              </div>
              {amp.source === 'mqtt' && (
                <div className="mb-3 grid grid-cols-2 gap-x-3">
                  <Row label="Broker"><input className={input} placeholder="tcp://127.0.0.1:1883" value={amp.mqtt?.broker ?? ''} onChange={(e) => setAmp({ mqtt: { ...amp.mqtt, broker: e.target.value } })} /></Row>
                  <Row label="Telemetry topic"><input className={input} value={amp.mqtt?.telemetry_topic ?? ''} onChange={(e) => setAmp({ mqtt: { ...amp.mqtt, telemetry_topic: e.target.value } })} /></Row>
                  <Row label="User"><input className={input} value={amp.mqtt?.username ?? ''} onChange={(e) => setAmp({ mqtt: { ...amp.mqtt, username: e.target.value } })} /></Row>
                  <Row label="Password"><input className={input} type="password" value={amp.mqtt?.password ?? ''} onChange={(e) => setAmp({ mqtt: { ...amp.mqtt, password: e.target.value } })} /></Row>
                  <Row label="Command topic"><input className={input} value={amp.mqtt?.command_topic ?? ''} onChange={(e) => setAmp({ mqtt: { ...amp.mqtt, command_topic: e.target.value } })} /></Row>
                  <Row label="Band publish topic"><input className={input} value={amp.mqtt?.band_publish_topic ?? ''} onChange={(e) => setAmp({ mqtt: { ...amp.mqtt, band_publish_topic: e.target.value } })} /></Row>
                </div>
              )}
              {amp.source === 'http_poll' && (
                <div className="mb-3">
                  <Row label="Poll URL"><input className={input} placeholder="http://amp.local/status.json" value={amp.poll?.url ?? ''} onChange={(e) => setAmp({ poll: { ...amp.poll, url: e.target.value } })} /></Row>
                  <Row label="Interval (ms)"><NumericInput className={input} allowEmpty value={amp.poll?.interval_ms ?? 1000} onCommit={(v) => setAmp({ poll: { ...amp.poll, interval_ms: v } })} /></Row>
                </div>
              )}
              {amp.source === 'http_push' && (
                <div className="mb-3">
                  <Row label="Push token" hint="required in the X-Amp-Token header"><input className={input} value={amp.push_token ?? ''} onChange={(e) => setAmp({ push_token: e.target.value })} /></Row>
                  <p className="text-xs text-slate-500">POST JSON to <code className="text-slate-300">/api/amp/telemetry</code> with header <code className="text-slate-300">X-Amp-Token</code>.</p>
                </div>
              )}

              <h3 className="mb-1 mt-2 text-xs font-semibold uppercase tracking-wider text-slate-400">Standard fields</h3>
              <label className="mb-2 flex items-center gap-2 text-xs text-slate-300" title="needs the fwd_w field mapped">
                <input type="checkbox" checked={!!amp.power_in_meter} onChange={(e) => setAmp({ power_in_meter: e.target.checked })} data-testid="amp-power-in-meter" />
                Show the amplifier power (fwd_w) in place of the S-meter while transmitting, with a 1 s peak hold
              </label>
              {amp.power_in_meter && (
                <div className="mb-2 flex items-center gap-2 text-xs text-slate-300">
                  <span>Meter full scale</span>
                  <NumericInput className={`${input} w-24`} allowEmpty value={amp.power_meter_max_w ?? 0} min={0} max={10000}
                    onCommit={(v) => setAmp({ power_meter_max_w: v != null && v > 0 ? v : undefined })} testId="amp-power-meter-max" />
                  <span className="text-slate-500">W (0 = automatic: 10, 25, 50, 100 … W from the peak seen)</span>
                </div>
              )}
              <table className="mb-3 w-full text-xs" data-testid="amp-field-map">
                <thead className="text-left text-slate-500">
                  <tr><th className="pr-2">Field</th><th>JSON path</th><th className="w-16">scale</th><th className="w-16">offset</th><th className="w-16">warn &gt;</th><th className="w-16">crit &gt;</th></tr>
                </thead>
                <tbody>
                  {STD_FIELDS.map(([k, label]) => {
                    const f = amp.fields?.[k]
                    const numeric = !['band', 'state', 'fault_reason'].includes(k)
                    return (
                      <tr key={k}>
                        <td className="pr-2 text-slate-400">{label}</td>
                        <td>{pathInput(f?.path ?? '', (v) => setField(k, { path: v }))}</td>
                        {numeric ? (
                          <>
                            <td><NumericInput className={input} allowEmpty placeholder="1" value={f?.scale} onCommit={(v) => setField(k, { scale: v })} /></td>
                            <td><NumericInput className={input} allowEmpty placeholder="0" value={f?.offset} onCommit={(v) => setField(k, { offset: v })} /></td>
                            <td><NumericInput className={input} allowEmpty value={f?.warn_above} onCommit={(v) => setField(k, { warn_above: v })} /></td>
                            <td><NumericInput className={input} allowEmpty value={f?.crit_above} onCommit={(v) => setField(k, { crit_above: v })} /></td>
                          </>
                        ) : (
                          <td colSpan={4} />
                        )}
                      </tr>
                    )
                  })}
                </tbody>
              </table>

              <h3 className="mb-1 text-xs font-semibold uppercase tracking-wider text-slate-400">State mapping</h3>
              <textarea className={`${input} mb-3 h-16`} placeholder={'1=OPERATE\n0=STANDBY\nerr=FAULT'} value={stateMapText} onChange={(e) => setStateMapText(e.target.value)} />

              <div className="mb-1 flex items-center justify-between">
                <h3 className="text-xs font-semibold uppercase tracking-wider text-slate-400">Custom fields</h3>
                <Pill onClick={() => setAmp({ custom_fields: [...(amp.custom_fields ?? []), { key: `field${(amp.custom_fields?.length ?? 0) + 1}`, label: '', path: '' }] })} testId="custom-add">
                  + Add
                </Pill>
              </div>
              <table className="mb-3 w-full text-xs" data-testid="amp-custom-map">
                <thead className="text-left text-slate-500">
                  <tr><th>key</th><th>label</th><th>path</th><th className="w-12">unit</th><th className="w-12">prec</th><th className="w-14">scale</th><th className="w-14">warn&gt;</th><th className="w-14">crit&gt;</th><th /></tr>
                </thead>
                <tbody>
                  {(amp.custom_fields ?? []).map((f, i) => (
                    <tr key={i}>
                      <td><input className={input} value={f.key} onChange={(e) => setCustom(i, { key: e.target.value })} /></td>
                      <td><input className={input} value={f.label} onChange={(e) => setCustom(i, { label: e.target.value })} /></td>
                      <td>{pathInput(f.path, (v) => setCustom(i, { path: v }))}</td>
                      <td><input className={input} value={f.unit ?? ''} onChange={(e) => setCustom(i, { unit: e.target.value })} /></td>
                      <td><NumericInput className={input} allowEmpty value={f.precision ?? 0} onCommit={(v) => setCustom(i, { precision: v })} /></td>
                      <td><NumericInput className={input} allowEmpty placeholder="1" value={f.scale} onCommit={(v) => setCustom(i, { scale: v })} /></td>
                      <td><NumericInput className={input} allowEmpty value={f.warn_above} onCommit={(v) => setCustom(i, { warn_above: v })} /></td>
                      <td><NumericInput className={input} allowEmpty value={f.crit_above} onCommit={(v) => setCustom(i, { crit_above: v })} /></td>
                      <td>
                        <button type="button" className="px-1 text-slate-500 hover:text-rose-400" onClick={() => setAmp({ custom_fields: (amp.custom_fields ?? []).filter((_, j) => j !== i) })} title="remove">×</button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>

              <h3 className="mb-1 text-xs font-semibold uppercase tracking-wider text-slate-400">Commands</h3>
              {['operate', 'standby', 'reset_fault'].map((c) => (
                <div key={c} className="mb-1 grid grid-cols-[90px_1fr_1fr] items-center gap-2 text-xs">
                  <span className="text-slate-400">{c}</span>
                  {amp.source === 'mqtt' ? (
                    <input className={`${input} col-span-2`} placeholder='MQTT payload, e.g. {"cmd":"operate"}' value={amp.commands?.[c]?.mqtt_payload ?? ''} onChange={(e) => setCmd(c, { mqtt_payload: e.target.value })} />
                  ) : (
                    <>
                      <input className={input} placeholder="HTTP URL" value={amp.commands?.[c]?.http_url ?? ''} onChange={(e) => setCmd(c, { http_url: e.target.value })} />
                      <input className={input} placeholder="body (optional)" value={amp.commands?.[c]?.http_body ?? ''} onChange={(e) => setCmd(c, { http_body: e.target.value })} />
                    </>
                  )}
                </div>
              ))}

              <PanelSourcesEditor
                panel={ampPanel}
                onChange={(next) => setCfg({ ...cfg, amp_panel: next })}
                onFocusPathInput={(fn) => (target.current = fn)}
              />
            </div>

            <aside className="rounded-lg border border-slate-800 bg-slate-950/60 p-2" data-testid="amp-raw">
              <div className="mb-1 flex items-center justify-between">
                <h3 className="text-xs font-semibold uppercase tracking-wider text-slate-400">Last received JSON</h3>
                <Pill onClick={() => void loadRaw()}>Refresh</Pill>
              </div>
              {raw?.body != null ? (
                <>
                  <p className="mb-1 text-[11px] text-slate-500">
                    {raw.source} · {new Date(raw.received_unix_ms).toLocaleTimeString()} — click a path to put it in the focused path field
                  </p>
                  <ul className="max-h-[50vh] overflow-y-auto font-mono text-[11px]">
                    {leaves.map((l) => (
                      <li key={l.path}>
                        <button type="button" onClick={() => target.current?.(l.path)} className="flex w-full justify-between gap-2 rounded px-1 text-left hover:bg-sky-900/40" data-testid={`raw-path-${l.path}`}>
                          <span className="text-sky-300">{l.path}</span>
                          <span className="truncate text-slate-400">{JSON.stringify(l.value)}</span>
                        </button>
                      </li>
                    ))}
                  </ul>
                </>
              ) : (
                <p className="text-xs text-slate-500">Nothing received yet. Push or publish one telemetry document, then Refresh.</p>
              )}
            </aside>
          </div>
        )}
        {tab === 'Access' && <AccessSettings onChanged={onAccessChange} onSignOut={onLogout} />}
      </div>
    </Modal>
  )
}

function Modal({ children, onClose }: { children: ReactNode; onClose: () => void }) {
  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center bg-black/60 p-4 pt-[6vh]" onMouseDown={(e) => e.target === e.currentTarget && onClose()} data-testid="settings-modal">
      <div className="w-full max-w-5xl rounded-xl border border-slate-700 bg-slate-900 shadow-2xl">{children}</div>
    </div>
  )
}
