// SPDX-License-Identifier: GPL-2.0-or-later
// Settings → Radio: the radio power switch over MQTT (config.json
// "power_switch"). The server switches the radio ON when somebody opens the
// station and OFF a while after the last one left.
import { useEffect, useState, type ReactNode } from 'react'
import { NumericInput, Pill } from './ui.tsx'

export interface PowerSwitchConfig {
  enabled?: boolean
  broker?: string
  username?: string
  password?: string
  client_id?: string
  topic?: string
  payload_on?: string
  payload_off?: string
  retain?: boolean
  qos?: number
  /** seconds the radio stays on after the last client left (none = 600) */
  hold_on_s?: number
  /** seconds the radio stays off at least before it is switched on again (none = 60) */
  min_off_s?: number
}

export interface PowerSwitchStatus {
  enabled: boolean
  connected: boolean
  broker?: string
  topic?: string
  on?: boolean
  sent?: string
  sent_at_ms?: number
  error?: string
}

const input = 'w-full rounded border border-slate-700 bg-slate-950 px-1.5 py-1 font-mono text-xs text-slate-100 outline-none focus:border-sky-500'

function Row({ label, children, hint }: { label: string; children: ReactNode; hint?: string }) {
  return (
    <label className="mb-2 grid grid-cols-[160px_1fr] items-center gap-2 text-xs text-slate-400">
      <span title={hint}>{label}</span>
      {children}
    </label>
  )
}

/** The status line under the settings (from /api/health). */
export function powerStatusText(s: PowerSwitchStatus | undefined): { text: string; tone: 'ok' | 'warn' | 'off' } {
  if (!s || !s.enabled) return { text: 'not active (saved settings apply on Save)', tone: 'off' }
  if (!s.connected) return { text: `not connected to ${s.broker ?? 'the broker'}${s.error ? `: ${s.error}` : ''}`, tone: 'warn' }
  const last = s.sent ? ` · last sent “${s.sent}”${s.sent_at_ms ? ` at ${new Date(s.sent_at_ms).toLocaleTimeString()}` : ''}` : ''
  return { text: `connected to ${s.broker} · radio ${s.on === false ? 'OFF' : 'ON'}${last}${s.error ? ` · ${s.error}` : ''}`, tone: s.error ? 'warn' : 'ok' }
}

export default function PowerSwitchSettings({ value, onChange }: { value: PowerSwitchConfig | undefined; onChange: (v: PowerSwitchConfig) => void }) {
  const p = value ?? {}
  const set = (patch: Partial<PowerSwitchConfig>) => onChange({ ...p, ...patch })
  const [status, setStatus] = useState<PowerSwitchStatus | undefined>()
  useEffect(() => {
    let live = true
    const load = () =>
      fetch('/api/health', { credentials: 'same-origin' })
        .then((r) => (r.ok ? r.json() : null))
        .then((h) => live && setStatus(h?.power_switch))
        .catch(() => {})
    void load()
    const t = setInterval(load, 3000)
    return () => {
      live = false
      clearInterval(t)
    }
  }, [])
  const st = powerStatusText(status)
  return (
    <div data-testid="power-switch-settings">
      <h3 className="mb-2 mt-5 text-xs font-semibold uppercase tracking-wide text-slate-400">Radio power switch (MQTT)</h3>
      <p className="mb-3 text-xs text-slate-500">
        A relay (smart plug, Tasmota / Shelly, home automation) that powers the radio. The server publishes the ON payload when it starts and when somebody opens the
        station (or connects CAT / TCI), and the OFF payload once nobody has used it for the time below and the transmitter is idle. Once off, the radio stays off at
        least the minimum off time, so the relay does not flap: a page opened sooner shows when the radio comes on. Applied on Save.
      </p>
      <div className="mb-3 flex gap-2">
        <Pill on={!!p.enabled} tone="emerald" onClick={() => set({ enabled: !p.enabled })} testId="power-enabled">
          Enabled
        </Pill>
        <Pill on={!!p.retain} onClick={() => set({ retain: !p.retain })} testId="power-retain">
          Retained
        </Pill>
      </div>
      <Row label="Broker" hint="empty = MQTT_BROKER from the server environment">
        <input className={input} placeholder="tcp://127.0.0.1:1883" value={p.broker ?? ''} onChange={(e) => set({ broker: e.target.value })} data-testid="power-broker" />
      </Row>
      <Row label="User">
        <input className={input} value={p.username ?? ''} onChange={(e) => set({ username: e.target.value })} />
      </Row>
      <Row label="Password">
        <input className={input} type="password" value={p.password ?? ''} onChange={(e) => set({ password: e.target.value })} />
      </Row>
      <Row label="Topic" hint="the relay's command topic, e.g. cmnd/hl2-relay/POWER (Tasmota) or shellies/hl2/relay/0/command (Shelly)">
        <input className={input} placeholder="cmnd/hl2-relay/POWER" value={p.topic ?? ''} onChange={(e) => set({ topic: e.target.value })} data-testid="power-topic" />
      </Row>
      <Row label="Payload: radio on">
        <input className={input} placeholder="ON" value={p.payload_on ?? ''} onChange={(e) => set({ payload_on: e.target.value })} data-testid="power-payload-on" />
      </Row>
      <Row label="Payload: radio off">
        <input className={input} placeholder="OFF" value={p.payload_off ?? ''} onChange={(e) => set({ payload_off: e.target.value })} data-testid="power-payload-off" />
      </Row>
      <Row label="Keep on after use (min)" hint="the radio stays on this long after the last browser / CAT / TCI client left (empty = 10 min)">
        <NumericInput
          className={input}
          min={0}
          max={1440}
          step={1}
          allowEmpty
          testId="power-hold-min"
          value={p.hold_on_s == null ? 10 : Math.round((p.hold_on_s / 60) * 10) / 10}
          onCommit={(v) => set({ hold_on_s: v == null ? undefined : Math.max(0, Math.round(v * 60)) })}
        />
      </Row>
      <Row label="Minimum off time (s)" hint="after switching off, the radio is not switched on again sooner than this (empty = 60 s)">
        <NumericInput
          className={input}
          min={0}
          max={3600}
          step={5}
          allowEmpty
          testId="power-min-off-s"
          value={p.min_off_s ?? 60}
          onCommit={(v) => set({ min_off_s: v == null ? undefined : Math.max(0, Math.round(v)) })}
        />
      </Row>
      <p className={`text-xs ${st.tone === 'ok' ? 'text-emerald-400' : st.tone === 'warn' ? 'text-amber-400' : 'text-slate-500'}`} data-testid="power-status">
        {st.text}
      </p>
    </div>
  )
}
