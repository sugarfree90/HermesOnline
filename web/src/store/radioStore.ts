// SPDX-License-Identifier: GPL-2.0-or-later
// Reactive radio state (Zustand). Holds the server state, 20 Hz meters,
// connection statistics and alerts. Spectrum frames (30–60 FPS) are NOT
// stored here: they go through net/spectrum.ts spectrumBus straight to the
// WebGL renderer so React never re-renders per frame.

import { useCwDecode } from './cwDecode.ts'
import { create } from 'zustand'
import type { ServerMessage } from '../net/ControlClient.ts'
import type { AmpTelemetry, BandplanConfig, HL2State, Meters, ModeName, RxSettings, ServerState, TxSettings } from '../api/types.ts'
import { decodeWideband, widebandBus, type WidebandFrameMsg } from '../components/Wideband/wideband.ts'
import { addAlert, expireAlerts, hoverAlert, logAlert, type AlertLogEntry, type UiAlert } from './alerts.ts'
import type { OperatorInfo } from './operatorStore.ts'

export type { AlertLogEntry, AlertSeverity, UiAlert } from './alerts.ts'

export type RtcState = RTCPeerConnectionState | 'idle'
export type SessionStatus = 'connecting' | 'active' | 'busy' | 'kicked' | 'unauthorized'

export interface ConnStats {
  wsConnected: boolean
  rtcState: RtcState
  rttMs: number | null
  audioKbps: number
  spectrumFps: number
  packetLossPct: number
  jitterMs: number | null
  autoplayBlocked: boolean
}

export interface RadioStore {
  clientId: string
  /** Raw server state; null until the first `state` message. */
  server: ServerState | null
  // Flattened view of `server` (what components read).
  vfoA: number
  vfoB: number
  activeVfo: 'A' | 'B'
  split: boolean
  centerHz: number
  mode: ModeName
  filterLow: number
  filterHigh: number
  ctun: boolean
  band: string
  lnaDb: number
  drivePct: number
  agc: number
  nrMode: number
  nb: boolean
  nb2: boolean
  anf: boolean
  snb: boolean
  mox: boolean
  tune: boolean
  txOwner: string
  /** This browser owns the transmitter. */
  txMine: boolean
  /** RIT / XIT switches and offsets (Hz). */
  ritOn: boolean
  ritHz: number
  xitOn: boolean
  xitHz: number
  /** Where RX1 listens: VFO A plus RIT. */
  rxHz: number
  /** The transmit frequency: VFO A (VFO B in split) plus XIT. */
  txHz: number
  /** A CW message (CWX) is on the air. */
  cwxActive: boolean
  interlock: string
  rx: RxSettings | null
  txAudio: TxSettings | null
  bandplan: BandplanConfig
  hl2: HL2State | null
  amp: AmpTelemetry | null
  meters: Meters | null
  conn: ConnStats
  sessionStatus: SessionStatus
  sessionReason: string
  /** busy: who holds the session (as the server reports it) */
  sessionOwner: OperatorInfo | null
  /** busy: the owner chose to keep it */
  sessionDeclined: boolean
  /** busy: the session is being handed to this operator */
  sessionHandingTo: OperatorInfo | null
  /** kicked: who took the session (forced, or handed over to) */
  sessionTakenBy: OperatorInfo | null
  /** Operators asking this browser (the owner) for the session; `at` = last knock (ms). */
  knocks: { op: OperatorInfo; at: number }[]
  dropKnock: (clientId: string) => void
  /** Toasts on screen (they expire, see store/alerts.ts). */
  alerts: UiAlert[]
  /** The last MAX_LOG events, newest last (the bell in the top bar). */
  alertLog: AlertLogEntry[]
  /** Events since the log was last opened. */
  alertUnread: number

  handleMessage: (m: ServerMessage) => void
  setConn: (p: Partial<ConnStats>) => void
  setSessionStatus: (status: SessionStatus, reason?: string) => void
  setActiveVfo: (v: 'A' | 'B') => void
  pushAlert: (kind: string, text: string, now?: number) => void
  dismissAlert: (id: number) => void
  /** Pointer over a toast pauses its countdown. */
  hoverAlert: (id: number, on: boolean, now?: number) => void
  /** Drops toasts whose time is up (called a few times a second). */
  expireAlerts: (now?: number) => void
  clearAlertLog: () => void
  markAlertsRead: () => void
}

let alertSeq = 1

/** Where RX1 listens: VFO A plus the RIT offset (server: station rxHz). */
export function rxFreq(s: Pick<ServerState, 'vfo_a' | 'rit_on' | 'rit_hz'>): number {
  return s.vfo_a + (s.rit_on ? (s.rit_hz ?? 0) : 0)
}

/** The transmit frequency: VFO A (VFO B in split) plus XIT (server: station txHz). */
export function txFreq(s: Pick<ServerState, 'vfo_a' | 'vfo_b' | 'split' | 'xit_on' | 'xit_hz'>): number {
  return (s.split ? s.vfo_b : s.vfo_a) + (s.xit_on ? (s.xit_hz ?? 0) : 0)
}

function flatten(s: ServerState, clientId: string) {
  return {
    server: s,
    vfoA: s.vfo_a,
    vfoB: s.vfo_b,
    split: s.split,
    centerHz: s.center_hz,
    mode: s.mode,
    filterLow: s.filter_low,
    filterHigh: s.filter_high,
    ctun: s.ctun,
    band: s.band,
    lnaDb: s.lna_db,
    drivePct: Math.round(s.drive * 100),
    agc: s.rx?.AGC ?? 0,
    nrMode: s.rx?.NR ?? 0,
    nb: s.rx?.NB ?? false,
    nb2: s.rx?.NB2 ?? false,
    anf: s.rx?.ANF ?? false,
    snb: s.rx?.SNB ?? false,
    mox: s.mox,
    tune: s.tune,
    txOwner: s.tx_owner,
    txMine: (s.mox || s.tune) && s.tx_owner === clientId,
    ritOn: !!s.rit_on,
    ritHz: s.rit_hz ?? 0,
    xitOn: !!s.xit_on,
    xitHz: s.xit_hz ?? 0,
    rxHz: rxFreq(s),
    txHz: txFreq(s),
    cwxActive: !!s.cwx?.active,
    interlock: s.interlock,
    rx: s.rx ?? null,
    txAudio: s.tx ?? null,
    bandplan: s.bandplan ?? { region: 1, block_tx_outside: true },
    hl2: s.hl2 ?? null,
  }
}

const initialConn: ConnStats = {
  wsConnected: false,
  rtcState: 'idle',
  rttMs: null,
  audioKbps: 0,
  spectrumFps: 0,
  packetLossPct: 0,
  jitterMs: null,
  autoplayBlocked: false,
}

/** Per-tab client id (one operator session per tab, survives reloads). */
export function getClientId(storage: Pick<Storage, 'getItem' | 'setItem'> | null = globalThis.sessionStorage ?? null): string {
  const key = 'hermes.clientId'
  const existing = storage?.getItem(key)
  if (existing) return existing
  const id =
    typeof crypto !== 'undefined' && 'randomUUID' in crypto
      ? crypto.randomUUID().slice(0, 12)
      : Math.random().toString(36).slice(2, 14)
  storage?.setItem(key, id)
  return id
}

export const createRadioStore = (clientId: string) =>
  create<RadioStore>()((set, get) => ({
    clientId,
    server: null,
    vfoA: 0,
    vfoB: 0,
    activeVfo: 'A',
    split: false,
    centerHz: 0,
    mode: 'USB',
    filterLow: 0,
    filterHigh: 0,
    ctun: false,
    band: '',
    lnaDb: 0,
    drivePct: 0,
    agc: 0,
    nrMode: 0,
    nb: false,
    nb2: false,
    anf: false,
    snb: false,
    mox: false,
    tune: false,
    txOwner: '',
    txMine: false,
    ritOn: false,
    ritHz: 0,
    xitOn: false,
    xitHz: 0,
    rxHz: 0,
    txHz: 0,
    cwxActive: false,
    interlock: '',
    rx: null,
    txAudio: null,
    bandplan: { region: 1, block_tx_outside: true },
    hl2: null,
    amp: null,
    meters: null,
    conn: initialConn,
    sessionStatus: 'connecting',
    sessionReason: '',
    sessionOwner: null,
    sessionDeclined: false,
    sessionHandingTo: null,
    sessionTakenBy: null,
    knocks: [],
    dropKnock: (id) => set({ knocks: get().knocks.filter((k) => k.op.client_id !== id) }),
    alerts: [],
    alertLog: [],
    alertUnread: 0,

    handleMessage: (m) => {
      switch (m.type) {
        case 'hello':
          set({ sessionStatus: 'active', sessionReason: '', sessionOwner: null, sessionDeclined: false, sessionHandingTo: null, sessionTakenBy: null })
          break
        case 'state':
          set({ ...flatten(m.data as ServerState, get().clientId), sessionStatus: 'active', sessionReason: '' })
          break
        case 'patch': {
          const cur = get().server
          if (!cur) break // a full state always precedes patches
          const next = { ...cur, ...(m.data as Partial<ServerState>) }
          if (!next.wideband) widebandBus.clear()
          set(flatten(next, get().clientId))
          break
        }
        case 'meters': {
          const mt = m.data as Meters
          set(mt.amp ? { meters: mt, amp: mt.amp } : { meters: mt })
          break
        }
        case 'wideband':
          if (get().server?.wideband) widebandBus.publish(decodeWideband(m.data as WidebandFrameMsg))
          break
        case 'amp':
          set({ amp: m.data as AmpTelemetry })
          break
        case 'cw_text': {
          const c = m.data as { text?: string; wpm?: number; snr_db?: number }
          if (c.text) useCwDecode.getState().append(c.text, c.wpm ?? 0, c.snr_db ?? 0)
          break
        }
        case 'session_busy': {
          const d = (m.data ?? {}) as { owner?: OperatorInfo; declined?: boolean; handing_to?: OperatorInfo }
          set({
            sessionStatus: 'busy',
            sessionReason: m.error || 'The session is active in another window or device',
            sessionOwner: d.owner?.client_id ? d.owner : null,
            sessionDeclined: !!d.declined,
            sessionHandingTo: d.handing_to ?? null,
          })
          break
        }
        case 'kicked':
          set({
            sessionStatus: 'kicked',
            sessionReason: m.error || 'The session was taken over by another window or device',
            sessionTakenBy: (m.data as OperatorInfo | undefined)?.client_id ? (m.data as OperatorInfo) : null,
            knocks: [],
          })
          break
        case 'session_knock': {
          // another operator asks for the session: shown to this owner
          const op = m.data as OperatorInfo
          if (!op?.client_id) break
          const now = Date.now()
          set({ knocks: [...get().knocks.filter((k) => k.op.client_id !== op.client_id), { op, at: now }] })
          break
        }
        case 'alert': {
          const a = m.data as { Kind?: string; Reason?: string }
          get().pushAlert(a.Kind ?? 'alert', a.Reason ?? 'TX dropped')
          break
        }
        case 'error':
          if (m.error) get().pushAlert('error', m.error)
          break
      }
    },

    setConn: (p) => set((s) => ({ conn: { ...s.conn, ...p } })),
    setSessionStatus: (sessionStatus, sessionReason = '') => set({ sessionStatus, sessionReason }),
    setActiveVfo: (v) => set({ activeVfo: v }),
    pushAlert: (kind, text, now = Date.now()) =>
      set((s) => {
        const id = alertSeq++
        return { alerts: addAlert(s.alerts, id, kind, text, now), alertLog: logAlert(s.alertLog, id, kind, text, now), alertUnread: s.alertUnread + 1 }
      }),
    dismissAlert: (id) => set((s) => ({ alerts: s.alerts.filter((a) => a.id !== id) })),
    hoverAlert: (id, on, now = Date.now()) => set((s) => ({ alerts: hoverAlert(s.alerts, id, on, now, s.interlock !== '') })),
    expireAlerts: (now = Date.now()) => {
      const s = get()
      const next = expireAlerts(s.alerts, now, s.interlock !== '')
      if (next !== s.alerts) set({ alerts: next })
    },
    clearAlertLog: () => set({ alertLog: [], alertUnread: 0 }),
    markAlertsRead: () => set({ alertUnread: 0 }),
  }))

export const useRadio = createRadioStore(getClientId())
