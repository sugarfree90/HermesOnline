// SPDX-License-Identifier: GPL-2.0-or-later
// JSON shapes of /ws/control `state` / `patch` / `meters` / `alert` / `amp`
// (server/internal/station, server/internal/amp). `rx` / `tx` carry the Go
// field names of dsp.RxSettings / dsp.TxSettings.

/** WDSP mode enum values (dsp.Mode). */
export const WDSP_MODE: Record<number, string> = {
  0: 'LSB',
  1: 'USB',
  2: 'DSB',
  3: 'CWL',
  4: 'CWU',
  5: 'FM',
  6: 'AM',
  7: 'DIGU',
  9: 'DIGL',
  10: 'SAM',
}

export const MODES = ['LSB', 'USB', 'CWL', 'CWU', 'AM', 'SAM', 'DSB', 'FM', 'DIGU', 'DIGL'] as const
export type ModeName = (typeof MODES)[number]

export const AGC_MODES = ['OFF', 'LONG', 'SLOW', 'MED', 'FAST', 'CUSTOM'] as const
export const NR_MODES = ['OFF', 'NR1', 'NR2', 'NR3', 'NR4', 'NNR'] as const

export interface RxSettings {
  Mode: number
  FilterLow: number
  FilterHigh: number
  CWPitch: number
  AGC: number
  AGCThresholdDb: number
  AGCMaxGainDb: number
  AGCSlope: number
  AGCFixedGainDb: number
  AGCHangMs: number
  AGCDecayMs: number
  NR: number
  NNRModel: number
  EMNRGainMethod: number
  EMNRAERun: boolean
  ANF: boolean
  SNB: boolean
  NB: boolean
  NB2: boolean
  NBThreshold: number
  AFGainDb: number
  Mute: boolean
  /** Stereo position while RX2 is on: 0 left, 0.5 centre, 1 right. */
  Pan?: number
  /** Speakers: "L", "R", "LR", or empty to follow Pan (RX2 on) / both (RX2 off). */
  Out?: string
  MuteOnTx: boolean
  EQEnabled: boolean
  EQ: number[]
  CTUNShiftHz: number
  NotchesEnabled: boolean
  FMSquelch: boolean
  FMSquelchThresh: number
}

export interface CFCProfile {
  F: number[]
  G: number[]
  E: number[]
}

export interface TxSettings {
  Mode: number
  FilterLow: number
  FilterHigh: number
  MicGainDb: number
  GateEnabled: boolean
  GateThresholdDb: number
  PhaseRotator: boolean
  EQEnabled: boolean
  EQ: number[]
  Leveler: boolean
  LevelerTopDb: number
  LevelerDecayMs: number
  CFC: boolean
  CFCPreset: 'natural' | 'dx_punch' | 'contest' | 'custom'
  CFCCustom: CFCProfile
  CFCPrecompDb: number
  Compressor: boolean
  CompressorDb: number
  CESSB: boolean
  Tune: boolean
  TwoTone: boolean
  TuneLevel: number
  TuneFreqHz: number
  Monitor: boolean
  MonitorGain: number
  AMCarrierLevel: number
  FMDeviationHz: number
}

export interface Notch {
  FreqHz: number
  WidthHz: number
  Active: boolean
}

export interface AlertMsg {
  Time: string
  Kind: string
  Reason: string
}

export interface BandplanConfig {
  region: 1 | 2 | 3
  block_tx_outside: boolean
}

export interface BandOC {
  rx: number
  tx: number
  tune?: number
  disable_pa?: boolean
}

export interface BandAntennas {
  rx_ant: number
  tx_ant: number
  rf_input?: number
}

export interface HL2Config {
  addr?: string
  sample_rate?: number
  smeter_cal_db?: number
  bridge_volt?: number
  swr_min_fwd_w?: number
  pa_enabled?: boolean
  n2adr?: boolean
  n2adr_hpf?: boolean
  oc_enabled?: boolean
  oc_bands?: Record<string, BandOC>
  low_pwr_tr_disable?: boolean
  band_volts_pwm?: boolean
  user_gpio?: number
  ptt_hang_ms?: number
  tx_latency_ms?: number
  ptt_out_delay_ms?: number
  rf_delay_ms?: number
  key_up_delay_ms?: number
  ant_names?: string[]
  block_tx_ants?: number[]
  ant_bands?: Record<string, BandAntennas>
  ant_ext_ports?: boolean
  /** seconds without a browser or CAT client before the HL2 stream stops (none = 600, 0 = never) */
  sleep_after_s?: number
}

export interface HL2State extends HL2Config {
  active_oc_mask: number
}

export interface ServerState {
  radio: {
    connected: boolean
    sim: boolean
    addr: string
    firmware: string
    sample_rate: number
    stream: string
    /** the radio power switch: on / off / waiting (switched on at power_on_at_ms); absent without one */
    power?: 'on' | 'off' | 'waiting'
    power_on_at_ms?: number
    /** off because an operator switched it off: stays off until switched on */
    power_manual?: boolean
  }
  vfo_a: number
  vfo_b: number
  split: boolean
  center_hz: number
  ctun: boolean
  mode: ModeName
  filter_low: number
  filter_high: number
  band: string
  lna_db: number
  drive: number
  max_drive?: number
  pa: boolean
  rx: RxSettings
  tx: TxSettings
  master_af_db?: number
  master_mute?: boolean
  notches: Notch[] | null
  mox: boolean
  tune: boolean
  tx_owner: string
  interlock: string
  last_alert?: AlertMsg
  /** Shared panadapter window: zoom 1..32, centre offset from the NCO. */
  spectrum: { zoom: number; pan_hz: number }
  /** Usable IQ span at zoom 1 (Hz). */
  full_span_hz: number
  /** RX2 (second DDC on VFO B), mixed into the stereo audio by Pan. */
  rx2_enabled?: boolean
  rx2_mode?: ModeName
  rx2?: RxSettings
  /** PureSignal (T10B): HL2 4 DDCs while armed, WDSP calcc / iqc. */
  ps?: PSSettings
  /** AD9866 PGA gain while transmitting with PureSignal (dB). */
  ps_tx_lna_db?: number
  /** HL2 EP4 bandscope on (T10C) */
  wideband?: boolean
  ioboard?: IOBoardState
  ext_cat?: ExtCATState
  bandplan?: BandplanConfig
  hl2?: HL2State
  /** T10E: a CW message being sent by the HL2 keyer (CWX). */
  cwx?: { active: boolean; wpm: number }
  /** RIT / XIT: RX1 and transmitter offsets from the dial (Hz, ±9999), each with its switch. */
  rit_on?: boolean
  rit_hz?: number
  xit_on?: boolean
  xit_hz?: number
  /** Band-stacking registers per band ("40m" ...). */
  band_stack?: Record<string, BandStack>
  /** The three quick memories of the top bar (hz 0: empty). */
  memories?: BandStackEntry[]
  /** TX passbands remembered for phone and for digital modes. */
  tx_filter_voice?: TxFilter
  tx_filter_digi?: TxFilter
}

/** One band-stacking register (server/internal/station/operating.go). */
export interface BandStackEntry {
  hz: number
  mode: string
  /** RX passband; 0 / 0 means the mode's default. */
  low: number
  high: number
}

export interface BandStack {
  /** The register in use (recalled when the band is selected). */
  cur: number
  entries: BandStackEntry[]
}

/** TX passband in audio Hz (the sign follows the sideband). */
export interface TxFilter {
  low: number
  high: number
}

/** HL2 IO board (T10C), see server/internal/station/ioboard.go */
export interface IOBoardState {
  checked: boolean
  present: boolean
  control: boolean
  fw: string
  inputs: number
  tuner: number
  fault: number
  rx_ant: number
  tx_ant: number
  rf_input?: number
  /** idle | tuning | done | failed | timeout | cancelled */
  atu: string
  atu_auto?: boolean
  error?: string
  registers?: number[]
}

export interface ExtCATState {
  enabled: boolean
  connected: boolean
  transport?: string
  address?: string
  tuning?: boolean
  tuner_raw?: string
  trip_mask?: number
  last_cmd?: string
  last_reply?: string
  error?: string
}

export interface Meters {
  s_dbm: number
  s_units: string
  /** RX2 S-meter, present only while RX2 is on. */
  s2_dbm?: number
  s2_units?: string
  /** PureSignal status, present while PureSignal is armed. */
  ps?: PSInfo
  adc_clip: boolean
  hl2_temp_c: number
  hl2_fwd_w: number
  hl2_rev_w: number
  hl2_swr: number
  swr_foldback?: boolean
  hl2_pa_a: number
  tx_mic_db: number
  tx_lvlr_db: number
  tx_cfc_db: number
  tx_comp_db: number
  tx_comp_gr_db: number
  tx_alc_db: number
  tx_out_db: number
  tx_fifo_ms: number
  mox: boolean
  amp?: AmpTelemetry
}

export interface AmpCustomField {
  key: string
  label: string
  unit?: string
  precision: number
  value?: number
  text?: string
  warn_above?: number
  crit_above?: number
  status: string
}

export interface AmpTelemetry {
  enabled: boolean
  connected: boolean
  stale: boolean
  last_updated_unix_ms: number
  source: string
  status: string
  interlock?: string
  error?: string
  fwd_w: number | null
  ref_w: number | null
  swr: number | null
  temp_c: number | null
  voltage_v: number | null
  current_a: number | null
  band: string | null
  state: string | null
  fault_reason: string | null
  field_status?: Record<string, string>
  custom_fields: AmpCustomField[] | null
  /** show fwd_w in place of the S-meter while transmitting (amp settings) */
  power_in_meter?: boolean
  /** full scale of that meter in W (0 or absent: follows the peak) */
  power_meter_max_w?: number
  /** configured amplifier commands (absent from older servers: all buttons) */
  commands?: string[]
}

export interface PSSettings {
  Enabled: boolean
  /** continuous calibration (PS-A); off holds the last correction */
  Auto: boolean
  /** TX reference level of a full-scale sample (SetPSHWPeak) */
  HWPeak: number
  TxDelayNs: number
  MoxDelayS: number
}

export interface PSInfo {
  armed: boolean
  /** calcc state: reset, wait, moxdelay, setup, collect, moxcheck, calc, delay, stayon, turnon */
  state: string
  /** 0..256, about 150 is ideal */
  feedback: number
  correcting: boolean
  cal_ok: number
  cal_tries: number
  /** 1 solution rejected by the compare check, 2 buckets not filled (overdrive / too little drive) */
  check: number
  max_tx: number
  ref_peak: number
  blocks: number
  disp?: PSDisp
}

export interface PSDisp {
  ref_deg: number
  amp_x?: number[]
  amp_ym?: number[]
  amp_phs?: number[]
  cor_x?: number[]
  cor_ym?: number[]
  cor_phs?: number[]
}
