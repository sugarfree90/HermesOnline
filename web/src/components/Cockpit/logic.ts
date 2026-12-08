// SPDX-License-Identifier: GPL-2.0-or-later
// Pure helpers behind the cockpit: VFO digit stepping, filter presets,
// meter scales and TX presets (unit-tested without a DOM).

import type { BandStack, ModeName, ServerState, TxSettings } from '../../api/types.ts'

// ---- VFO digits -------------------------------------------------------------

export const VFO_MIN_HZ = 10_000
export const VFO_MAX_HZ = 60_000_000

/** Digit place values shown on the VFO display, most significant first (10 MHz .. 1 Hz). */
export const VFO_PLACES = [10_000_000, 1_000_000, 100_000, 10_000, 1_000, 100, 10, 1] as const

/** Digits of hz for VFO_PLACES (leading zero kept for the 10 MHz place). */
export function vfoDigits(hz: number): number[] {
  const v = Math.max(0, Math.round(hz))
  return VFO_PLACES.map((p) => Math.floor(v / p) % 10)
}

/**
 * Steps the frequency by one unit of `place` (carry / borrow into the
 * higher digits, like a real VFO knob), clamped to the tunable range.
 */
export function stepDigit(hz: number, place: number, dir: 1 | -1): number {
  const next = Math.round(hz) + dir * place
  return Math.min(VFO_MAX_HZ, Math.max(VFO_MIN_HZ, next))
}

/** Clicking the upper half of a digit steps up, the lower half down. */
export function digitClickDir(offsetY: number, height: number): 1 | -1 {
  return offsetY < height / 2 ? 1 : -1
}

/** Parses "14.074", "14074.5k", "7100000", "7,1" into Hz (null if invalid). */
export function parseFreqInput(s: string): number | null {
  const t = s.trim().toLowerCase().replace(',', '.').replace(/\s+/g, '')
  if (!t) return null
  const m = /^(\d+(?:\.\d*)?)(mhz|m|khz|k|hz)?$/.exec(t)
  if (!m) return null
  const v = Number(m[1])
  let hz: number
  if (m[2] === 'k' || m[2] === 'khz') hz = v * 1e3
  else if (m[2] === 'm' || m[2] === 'mhz') hz = v * 1e6
  else if (m[2] === 'hz') hz = v
  else hz = v < 100 ? v * 1e6 : v < 100_000 ? v * 1e3 : v // bare number: MHz / kHz / Hz by size
  hz = Math.round(hz)
  return hz >= VFO_MIN_HZ && hz <= VFO_MAX_HZ ? hz : null
}

// ---- filters ------------------------------------------------------------------

export interface FilterPreset {
  label: string
  low: number
  high: number
}

const LSB_LIKE = new Set<ModeName>(['LSB', 'CWL', 'DIGL'])

function fmtW(w: number): string {
  return w >= 1000 ? `${(w / 1000).toFixed(w % 1000 === 0 ? 0 : 1)}k` : String(w)
}

/** Six quick filter widths per mode up to 5 kHz (hotkeys 1..6). Signed baseband Hz. */
export function filterPresets(mode: ModeName, cwPitch = 600): FilterPreset[] {
  const mirror = (p: FilterPreset[]) => (LSB_LIKE.has(mode) ? p.map((f) => ({ label: f.label, low: -f.high, high: -f.low })) : p)
  switch (mode) {
    case 'USB':
    case 'LSB':
      return mirror([1800, 2400, 2800, 3200, 4000, 5000].map((w) => ({ label: fmtW(w), low: 100, high: 100 + w })))
    case 'CWU':
    case 'CWL':
      return mirror([100, 250, 500, 1000, 2400, 5000].map((w) => ({ label: fmtW(w), low: cwPitch - w / 2, high: cwPitch + w / 2 })))
    case 'DIGU':
    case 'DIGL':
      return mirror(
        [500, 1000, 2000, 3000, 4000, 5000].map((w) =>
          w <= 2000 ? { label: fmtW(w), low: 1500 - w / 2, high: 1500 + w / 2 } : { label: fmtW(w), low: 100, high: 100 + w },
        ),
      )
    case 'FM':
      return [8000, 10000, 12000, 16000, 20000].map((w) => ({ label: fmtW(w), low: -w / 2, high: w / 2 }))
    default: // AM, SAM, DSB
      return [5000, 6000, 8000, 10000, 12000].map((w) => ({ label: fmtW(w), low: -w / 2, high: w / 2 }))
  }
}

/** Index of the preset matching the current passband (-1 if custom). */
export function activeFilterPreset(presets: FilterPreset[], low: number, high: number): number {
  return presets.findIndex((p) => Math.abs(p.low - low) < 1 && Math.abs(p.high - high) < 1)
}

// ---- TX passband (server: station/operating.go validTxFilter) ---------------------

export const TX_FILTER_MAX_HZ = 5100
export const TX_FILTER_MIN_WIDTH = 300

/** TX passband presets (audio Hz) for the mode family: the same widths as
 *  the RX filter presets (filterPresets, upper sideband); none in CW. */
export function txFilterPresets(mode: ModeName): FilterPreset[] {
  switch (mode) {
    case 'CWU':
    case 'CWL':
      return []
    case 'DIGU':
    case 'DIGL':
      return filterPresets('DIGU')
    default:
      return filterPresets('USB')
  }
}

/** Why a TX passband would be refused by the server (null when it is fine). */
export function txFilterError(low: number, high: number): string | null {
  if (!Number.isFinite(low) || !Number.isFinite(high)) return 'TX filter: enter numbers'
  if (low < 0 || high > TX_FILTER_MAX_HZ) return `TX filter: range 0…${TX_FILTER_MAX_HZ} Hz`
  if (high - low < TX_FILTER_MIN_WIDTH) return `TX filter: at least ${TX_FILTER_MIN_WIDTH} Hz wide`
  return null
}

// ---- RIT / XIT, band stacking ---------------------------------------------------

/** RIT / XIT bound (±9.999 kHz, server ritMaxHz). */
export const OFFSET_MAX_HZ = 9999

export function clampOffset(hz: number): number {
  if (!Number.isFinite(hz)) return 0
  return Math.max(-OFFSET_MAX_HZ, Math.min(OFFSET_MAX_HZ, Math.round(hz)))
}

/** Signed offset readout: "+150", "−60", "0". */
export function formatOffset(hz: number): string {
  const n = Math.round(hz)
  return n > 0 ? `+${n}` : n < 0 ? `−${-n}` : '0'
}

function fmtMHz(hz: number): string {
  return (hz / 1e6).toFixed(4).replace(/0$/, '')
}

/** Tooltip of a band button: its registers (▸ = the one recalled) and what a click does. */
export interface RadioStatus {
  label: string
  tone: 'ok' | 'warn' | 'bad'
  title: string
}

/** Status-bar text of the HL2 link from radio.stream (sleep mode, reconnects). */
export function radioStatus(radio: ServerState['radio'] | undefined, nowMs = Date.now()): RadioStatus {
  if (!radio) return { label: '—', tone: 'bad', title: 'no state from the server' }
  if (radio.connected) {
    return { label: radio.sim ? 'Sim' : 'Online', tone: 'ok', title: `HL2 ${radio.addr} · firmware ${radio.firmware} · ${radio.sample_rate / 1000} kHz` }
  }
  if (radio.power === 'waiting') {
    return { label: `power on in ${powerOnInS(radio, nowMs)} s`, tone: 'warn', title: 'The power switch turned the radio off a moment ago; it stays off for the minimum off time, then comes on by itself.' }
  }
  if (radio.power === 'off') {
    return radio.power_manual
      ? { label: 'radio off', tone: 'warn', title: 'Switched off with the power button (⏻): it stays off until someone switches it on.' }
      : { label: 'radio off', tone: 'warn', title: 'The power switch has turned the radio off (nobody used the station). Opening the page switches it on.' }
  }
  if (radio.power === 'on' && radio.stream === 'starting') {
    return { label: 'booting…', tone: 'warn', title: 'The power switch has turned the radio on: waiting for the HL2 to boot and stream' }
  }
  if (radio.stream === 'sleeping') {
    return { label: 'asleep', tone: 'warn', title: 'Radio asleep: with no browser and no CAT / TCI client the server stops the HL2 stream. This page is waking it now.' }
  }
  if (radio.stream === 'starting') {
    return { label: 'connecting…', tone: 'warn', title: 'Starting the HL2 stream (after sleep or a lost link to the radio)' }
  }
  return { label: 'offline', tone: 'bad', title: 'No stream from the HL2' }
}

/** Whole seconds until a waiting power switch turns the radio on (0 when due). */
export function powerOnInS(radio: ServerState['radio'] | undefined, nowMs = Date.now()): number {
  return radio?.power_on_at_ms ? Math.max(0, Math.ceil((radio.power_on_at_ms - nowMs) / 1000)) : 0
}

/** What a click on the radio power button asks for (set_radio_power). */
export interface RadioPowerAction {
  on: boolean
  /** switching off needs a second click */
  confirm: boolean
  state: 'on' | 'off' | 'waiting'
  title: string
}

/** The radio power button, or null without a power switch (no radio.power). */
export function radioPowerAction(radio: ServerState['radio'] | undefined, nowMs = Date.now()): RadioPowerAction | null {
  switch (radio?.power) {
    case 'on':
      return { on: false, confirm: true, state: 'on', title: 'Radio power on. Click twice to switch the radio off: it stays off until it is switched on here.' }
    case 'waiting':
      return { on: false, confirm: false, state: 'waiting', title: `The radio comes on in ${powerOnInS(radio, nowMs)} s (minimum off time). Click to keep it off.` }
    case 'off':
      return {
        on: true,
        confirm: false,
        state: 'off',
        title: radio.power_manual ? 'Radio switched off here. Click to switch it on.' : 'Radio off (nobody used the station). Click to switch it on.',
      }
  }
  return null
}

/** hl2.sleep_after_s in minutes for the settings field (no value = the server default, 10 min). */
export function sleepMinutes(seconds: number | undefined): number {
  return seconds == null ? 10 : Math.round((seconds / 60) * 10) / 10
}

/** Minutes from the settings field to hl2.sleep_after_s (empty = default, 0 = never sleep). */
export function sleepSeconds(minutes: number | undefined): number | undefined {
  return minutes == null ? undefined : Math.max(0, Math.round(minutes * 60))
}

/** The server's TX timeout rules (config.json safety.tot_s / tot_off). */
export const TOT_DEFAULT_S = 180
export const TOT_MIN_S = 10
export const TOT_MAX_S = 24 * 60 * 60

/** 90 → "1 min 30 s", 3600 → "1 h". */
export function formatDuration(seconds: number): string {
  const s = Math.max(0, Math.round(seconds))
  const parts = [[Math.floor(s / 3600), 'h'], [Math.floor((s % 3600) / 60), 'min'], [s % 60, 's']] as const
  return parts.filter(([n]) => n > 0).map(([n, unit]) => `${n} ${unit}`).join(' ') || '0 s'
}

/** What the TX timeout does with these settings, as the server applies them. */
export function txTimeoutText(safety: { tot_s?: number; tot_off?: boolean } | undefined): string {
  if (safety?.tot_off) {
    return 'Off: a transmission has no time limit. The deadman (browser gone), SWR, temperature and interlock drops still apply, but a CAT program stuck in TX is no longer cut off.'
  }
  const t = safety?.tot_s
  if (t != null && t >= TOT_MIN_S && t <= TOT_MAX_S) return `A transmission is cut off after ${formatDuration(t)}.`
  return `A transmission is cut off after ${formatDuration(TOT_DEFAULT_S)} (built-in).`
}

export function bandStackTitle(band: string, stack: BandStack | undefined, current: boolean): string {
  if (!stack || stack.entries.length === 0) return band
  const regs = stack.entries.map((e, i) => `${i === stack.cur ? '▸' : ''}${fmtMHz(e.hz)} ${e.mode}`).join(' · ')
  const how = current
    ? stack.entries.length > 1
      ? 'click again: next register'
      : 'one register'
    : 'click: last position on this band'
  return `${band}: ${regs}\n${how}`
}

// ---- meters ---------------------------------------------------------------------

/** S-meter scale: S1 = -121 dBm .. S9 = -73 dBm (6 dB / S unit) .. S9+60 = -13 dBm. */
export const S_MIN_DBM = -127
export const S9_DBM = -73
export const S_MAX_DBM = -13

/** 0..1 position on the S-meter (S0..S9 take the left 60%, +10..+60 the rest). */
export function sMeterFrac(dbm: number): number {
  if (!Number.isFinite(dbm)) return 0
  if (dbm <= S9_DBM) return Math.max(0, ((dbm - S_MIN_DBM) / (S9_DBM - S_MIN_DBM)) * 0.6)
  return Math.min(1, 0.6 + ((dbm - S9_DBM) / (S_MAX_DBM - S9_DBM)) * 0.4)
}

export function sUnits(dbm: number): string {
  if (!Number.isFinite(dbm) || dbm <= -190) return '—'
  if (dbm < -124) return 'S0'
  if (dbm < -72.5) return `S${Math.max(1, Math.min(9, Math.round((dbm + 73) / 6) + 9))}`
  const over = Math.round(dbm + 73)
  return over <= 0 ? 'S9' : `S9+${over}`
}

export type Level = 'ok' | 'warn' | 'crit'

/** SWR colour: green < 1.5, yellow 1.5..2.0, red > 2.0. */
export function swrLevel(swr: number): Level {
  if (!Number.isFinite(swr) || swr < 1.5) return 'ok'
  return swr <= 2 ? 'warn' : 'crit'
}

export const LEVEL_TEXT: Record<Level | 'missing', string> = {
  ok: 'text-emerald-300',
  warn: 'text-amber-300',
  crit: 'text-rose-400',
  missing: 'text-slate-500',
}

/** Amp / field status string from the server -> colour class. */
export function statusClass(status: string | undefined): string {
  return status === 'crit' ? LEVEL_TEXT.crit : status === 'warn' ? LEVEL_TEXT.warn : status === 'missing' ? LEVEL_TEXT.missing : LEVEL_TEXT.ok
}

// ---- TX presets -------------------------------------------------------------------

export interface BuiltinTxPreset {
  id: string
  name: string
  tx: Partial<TxSettings>
}

export const BUILTIN_TX_PRESETS: BuiltinTxPreset[] = [
  {
    id: 'natural',
    name: 'Natural',
    tx: { PhaseRotator: false, Leveler: true, LevelerTopDb: 5, CFC: false, Compressor: false, CESSB: false, EQEnabled: false },
  },
  {
    id: 'dx_punch',
    name: 'DX Punch',
    tx: { PhaseRotator: true, Leveler: true, LevelerTopDb: 5, CFC: true, CFCPreset: 'dx_punch', Compressor: true, CompressorDb: 8, CESSB: true },
  },
  {
    id: 'contest',
    name: 'Contest',
    tx: { PhaseRotator: true, Leveler: true, LevelerTopDb: 6, CFC: true, CFCPreset: 'contest', Compressor: true, CompressorDb: 14, CESSB: true },
  },
  {
    id: 'digital',
    name: 'Digital',
    tx: { PhaseRotator: false, Leveler: false, CFC: false, Compressor: false, CESSB: false, EQEnabled: false, GateEnabled: false },
  },
]

/** True when every field of the preset matches the live TX settings. */
export function presetMatches(tx: TxSettings | null, p: Partial<TxSettings>): boolean {
  if (!tx) return false
  return (Object.keys(p) as (keyof TxSettings)[]).every((k) => JSON.stringify(tx[k]) === JSON.stringify(p[k]))
}

/**
 * The single compression knob: 0 dB = compressor (and CESSB) off,
 * > 0 = RF speech compressor at that level with CESSB.
 */
export function compressionPatch(db: number): Partial<TxSettings> {
  const v = Math.max(0, Math.min(20, Math.round(db)))
  return v === 0 ? { Compressor: false, CESSB: false } : { Compressor: true, CompressorDb: v, CESSB: true }
}

/** Tune power (% of full power) <-> tune tone amplitude (power goes with amplitude²). */
export function tunePowerToLevel(pct: number): number {
  return Math.sqrt(Math.max(0, Math.min(100, pct)) / 100)
}
export function tuneLevelToPower(level: number): number {
  return Math.round(level * level * 100)
}

// ---- microphone history in the MOX button ------------------------------------

/** Scale of the history (dBFS after the mic gain), as the MIC meter of the TX panel. */
export const MIC_HIST_MIN_DB = -40
export const MIC_HIST_MAX_DB = 5
/** The aim of the MIC meter: peaks between −6 and 0 dBFS; +3 dBFS and up is too hot. */
export const MIC_AIM_DB = -6
export const MIC_HOT_DB = 0
export const MIC_CLIP_DB = 3

/** Bar height (0..1) of a mic peak in dBFS; silence and missing readings give 0. */
export function micBarFrac(db: number): number {
  if (!Number.isFinite(db) || db <= MIC_HIST_MIN_DB) return 0
  return Math.min(1, (db - MIC_HIST_MIN_DB) / (MIC_HIST_MAX_DB - MIC_HIST_MIN_DB))
}

export type MicZone = 'low' | 'aim' | 'hot' | 'clip'

/** Where a mic peak falls: under the aim, in it (−6…0 dBFS), hot (0…+3) or clipping (+3 and up). */
export function micZone(db: number): MicZone {
  if (db >= MIC_CLIP_DB) return 'clip'
  if (db >= MIC_HOT_DB) return 'hot'
  if (db >= MIC_AIM_DB) return 'aim'
  return 'low'
}

/** Voice TX from this browser (not TUNE, not CW): the microphone goes on the air. */
export function micHistoryShown(s: { mox: boolean; txMine: boolean; tune: boolean; cwxActive: boolean; mode: string }): boolean {
  return s.mox && s.txMine && !s.tune && !s.cwxActive && s.mode !== 'CWU' && s.mode !== 'CWL'
}

/**
 * What the mic history in MOX draws: during voice TX the server's MIC meter
 * (what goes on the air), otherwise the live level measured in the browser
 * (plus the mic gain, so it compares with the same aim); null: nothing.
 */
export function micHistorySource(voiceTx: boolean, meter: 'off' | 'opening' | 'live' | 'error'): 'server' | 'local' | null {
  if (voiceTx) return 'server'
  return meter === 'live' ? 'local' : null
}

/** Appends a reading to a history, dropping the oldest past max. */
export function pushHistory(h: number[], v: number, max: number): void {
  h.push(v)
  if (h.length > max) h.splice(0, h.length - max)
}

// ---- amplifier mapping helpers ----------------------------------------------------

export interface JsonLeaf {
  path: string
  value: string | number | boolean | null
}

/**
 * Every leaf of a JSON document with the path syntax of the server's
 * amp mapper ("power.fwd", "pa.temps[0].c", "[1].v").
 */
export function jsonLeafPaths(doc: unknown, max = 400): JsonLeaf[] {
  const out: JsonLeaf[] = []
  const walk = (v: unknown, path: string) => {
    if (out.length >= max) return
    if (Array.isArray(v)) {
      v.forEach((x, i) => walk(x, `${path}[${i}]`))
    } else if (v !== null && typeof v === 'object') {
      for (const [k, x] of Object.entries(v as Record<string, unknown>)) walk(x, path ? `${path}.${k}` : k)
    } else {
      out.push({ path: path || '$', value: v as JsonLeaf['value'] })
    }
  }
  walk(doc, '')
  return out
}

/** "1=OPERATE\nstby=STANDBY" <-> {"1":"OPERATE","stby":"STANDBY"} */
export function parseStateMap(text: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const line of text.split(/\r?\n/)) {
    const i = line.indexOf('=')
    if (i <= 0) continue
    const k = line.slice(0, i).trim()
    const v = line.slice(i + 1).trim().toUpperCase()
    if (k && v) out[k] = v
  }
  return out
}

export function formatStateMap(m: Record<string, string> | undefined): string {
  return Object.entries(m ?? {})
    .map(([k, v]) => `${k}=${v}`)
    .join('\n')
}

/** A quick memory's name: its frequency in MHz, at least to the kHz ("14.200", "7.0745"). */
export function memoryLabel(hz: number): string {
  let s = (Math.round(hz) / 1e6).toFixed(6)
  while (s.endsWith('0') && s.length - s.indexOf('.') > 4) s = s.slice(0, -1)
  return s
}

/** Tuning steps (Settings → Operator; the arrow keys and the VFO wheel use it). */
export const TUNING_STEPS = [1, 10, 50, 100, 250, 500, 1000, 2500, 5000, 10000]

/** Full scale of the amplifier power meter: the first round value above the peak seen. */
export function ampMeterScale(peakW: number): number {
  for (const s of [10, 25, 50, 100, 150, 200, 300, 500, 750, 1000, 1500, 2000]) if (peakW * 1.1 <= s) return s
  return Math.ceil((peakW * 1.1) / 1000) * 1000
}

/** Full scale of the amplifier power meter: the one set in the amp settings,
 *  or (0 / unset) the round value above the peak seen. */
export function ampMeterMax(setW: number | undefined, peakW: number): number {
  return setW != null && Number.isFinite(setW) && setW > 0 ? setW : ampMeterScale(peakW)
}

/** Peak hold: a new reading replaces the held one when higher or after holdMs. */
export function holdPeak(held: { v: number; t: number }, v: number, now: number, holdMs = 1000): { v: number; t: number } {
  return v >= held.v || now - held.t > holdMs ? { v, t: now } : held
}

/** Speaker routing of a receiver ('' follows Pan while RX2 runs). */
export type SpeakerOut = '' | 'L' | 'R' | 'LR'

/** Which speakers a receiver plays on: its Out choice, else its Pan in stereo, else both. */
export function speakerSides(out: string | undefined, pan: number, stereo: boolean): { l: boolean; r: boolean } {
  if (out === 'L') return { l: true, r: false }
  if (out === 'R') return { l: false, r: true }
  if (out === 'LR' || !stereo) return { l: true, r: true }
  const p = Math.min(1, Math.max(0, pan))
  return { l: p < 1, r: p > 0 }
}

/** Toggles one speaker; a receiver always keeps at least one. */
export function toggleSpeaker(cur: { l: boolean; r: boolean }, side: 'l' | 'r'): SpeakerOut {
  const next = { ...cur, [side]: !cur[side] }
  if (!next.l && !next.r) return cur.l && cur.r ? 'LR' : cur.l ? 'L' : 'R'
  return next.l && next.r ? 'LR' : next.l ? 'L' : 'R'
}

/** Resolved active channel selector ('L' | 'R' | 'LR') for a receiver row. */
export function speakerChannel(out: string | undefined, pan: number, stereo: boolean): 'L' | 'R' | 'LR' {
  const s = speakerSides(out, pan, stereo)
  return s.l && s.r ? 'LR' : s.l ? 'L' : 'R'
}
