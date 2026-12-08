// SPDX-License-Identifier: GPL-2.0-or-later
// Wires ControlClient + WebRTCClient to the Zustand store and owns the TX
// safety glue: the 150 ms heartbeat runs whenever this browser transmits
// (or has just asked to), and the microphone track is enabled only while
// this browser holds MOX. With the live mic level on (the default) the
// microphone opens when this browser takes the session and a local meter
// (micLevel.ts) reads it for the MOX button; nothing is sent in RX.

import { ControlClient, WS_CODE_BUSY, WS_CODE_KICKED, WS_CODE_UNAUTH, controlUrl } from './ControlClient.ts'
import { WebRTCClient } from './WebRTCClient.ts'
import { MicMeter, micLiveEnabled, setMicLiveEnabled, useMicMeter } from './micLevel.ts'
import { spectrumBus } from './spectrum.ts'
import { useRadio } from '../store/radioStore.ts'
import { useOperator } from '../store/operatorStore.ts'

export interface Session {
  control: ControlClient
  rtc: WebRTCClient
  /** Press / release PTT (MOX) or TUNE (twoTone: the two-tone test signal). */
  ptt(on: boolean, tune?: boolean, twoTone?: boolean): Promise<void>
  /** Escape: drops MOX, TUNE and a CW message at once, locally and on the server. */
  emergencyOff(): void
  /** CWX: sends text as Morse with the HL2 keyer (keys the transmitter; typing ahead appends). */
  cwSend(text: string, wpm: number): Promise<void>
  /** Drops the CW message being sent. */
  cwStop(): void
  /** Opens (or re-opens) the microphone with all browser DSP disabled. */
  openMic(deviceId?: string): Promise<void>
  /** Live mic level in MOX on / off (off: the microphone opens only to transmit). */
  setMicLive(on: boolean): void
  /** Applies Opus bitrate / spectrum FPS (renegotiates WebRTC). */
  setStream(bitrate?: number, targetFps?: number): void
  /** Claims the active single session from another tab/device. */
  takeOver(): void
  /** Asks the operator holding the session to hand it over (repeated until answered). */
  knock(again?: boolean): void
  /** The owner hands the session to an operator who knocked (this browser disconnects). */
  handOver(toClientId: string): Promise<void>
  /** The owner keeps the session; the knocker is told. */
  decline(toClientId: string): Promise<void>
  stop(): void
}

const MIC_KEY = 'hermes.micDevice'
/** How often a waiting browser repeats its knock (the owner's popup lasts KNOCK_SHOW_MS). */
const KNOCK_MS = 3000

export function selectedMicId(): string | undefined {
  return globalThis.localStorage?.getItem(MIC_KEY) || undefined
}

export function setSelectedMicId(id: string): void {
  globalThis.localStorage?.setItem(MIC_KEY, id)
}

let current: Session | null = null

export function getSession(): Session | null {
  return current
}

export function startSession(): Session {
  if (current) return current
  const store = useRadio
  const clientId = store.getState().clientId
  let pttIntent = false
  let intentTimer: ReturnType<typeof setTimeout> | null = null

  let stopped = false
  let rtcStarted = false
  let webrtcCfg: { bitrate?: number; target_fps?: number } | null = null

  const ensureRtc = () => {
    if (stopped || rtcStarted) return
    rtcStarted = true
    if (webrtcCfg) rtc.setStreamOptions(webrtcCfg.bitrate, webrtcCfg.target_fps)
    void rtc.connect()
  }

  /** /ws/control with this browser's operator identity. */
  const urlFor = (takeover = false) => controlUrl(clientId, window.location, takeover, useOperator.getState().identity)
  // While the session is busy elsewhere, knock every few seconds: the owner
  // keeps seeing who asks, and the slot is taken as soon as it is handed over.
  let knockTimer: ReturnType<typeof setInterval> | null = null
  const knockAgain = () => {
    if (stopped || store.getState().sessionStatus !== 'busy') return
    control.setUrl(urlFor())
    control.connect()
  }
  const syncKnocking = (status: string) => {
    if (status === 'busy' && !knockTimer && !stopped) knockTimer = setInterval(knockAgain, KNOCK_MS)
    else if (status !== 'busy' && knockTimer) {
      clearInterval(knockTimer)
      knockTimer = null
    }
  }

  const control = new ControlClient({
    url: urlFor(),
    onMessage: (m) => {
      store.getState().handleMessage(m)
      if (m.type === 'hello' || m.type === 'state') {
        control.setUrl(urlFor())
        ensureRtc()
        autoOpenMic()
      }
    },
    onStatus: (c) => store.getState().setConn({ wsConnected: c }),
    onClose: (code, reason) => {
      if (code === WS_CODE_KICKED || code === WS_CODE_BUSY || code === WS_CODE_UNAUTH) {
        rtcStarted = false
        rtc.close()
        meter.detach()
        const curStatus = store.getState().sessionStatus
        if (code === WS_CODE_KICKED && curStatus !== 'kicked') {
          store.getState().setSessionStatus('kicked', reason || 'The session was taken over by another window or device')
        } else if (code === WS_CODE_BUSY && curStatus !== 'busy') {
          store.getState().setSessionStatus('busy', reason || 'The session is active in another window or device')
        } else if (code === WS_CODE_UNAUTH) {
          store.getState().setSessionStatus('unauthorized', reason || 'Please log in again')
        }
      }
    },
  })

  const rtc = new WebRTCClient({
    clientId,
    onState: (s) => store.getState().setConn({ rtcState: s }),
    onStats: (s) =>
      store.getState().setConn({
        rttMs: s.rttMs,
        audioKbps: s.audioKbps,
        packetLossPct: s.packetLossPct,
        jitterMs: s.jitterMs,
        spectrumFps: Math.round(spectrumBus.fps),
      }),
    onAutoplayBlocked: (b) => store.getState().setConn({ autoplayBlocked: b }),
    onFatal: (status) => {
      rtcStarted = false
      if (status === 409 && store.getState().sessionStatus === 'active') {
        store.getState().setSessionStatus('busy', 'The session is active in another window or device')
      } else if (status === 401 || status === 403) {
        store.getState().setSessionStatus('unauthorized', 'Session expired')
      }
    },
  })

  const syncTx = () => {
    const s = store.getState()
    const atuTuning = s.server?.ioboard?.atu === 'tuning'
    control.setTxActive(pttIntent || s.txMine || atuTuning)
    // the microphone feeds voice MOX only (not TUNE, not the CW keyer)
    rtc.setTransmit(s.mox && !s.tune && !s.cwxActive && s.txMine)
  }
  // An open of the microphone in progress (null when done: a microphone
  // closed by rtc.close() — takeover, back/forward cache — opens again).
  let micOpen: Promise<void> | null = null
  const meter = new MicMeter()
  const unsubOp = useOperator.subscribe((o, p) => {
    if (o.identity === p.identity) return
    control.setUrl(urlFor())
    // the server shows the new identity to knockers at once
    if (store.getState().sessionStatus === 'active') control.command('set_operator', o.identity ?? { call: '', name: '', desc: '' }).catch(() => {})
  })
  const unsub = store.subscribe((s, prev) => {
    if (s.sessionStatus !== prev.sessionStatus) syncKnocking(s.sessionStatus)
    if (s.txMine && pttIntent) pttIntent = false // the server confirmed; txMine governs now
    if (
      s.txMine !== prev.txMine ||
      s.mox !== prev.mox ||
      s.tune !== prev.tune ||
      s.cwxActive !== prev.cwxActive ||
      s.server?.ioboard?.atu !== prev.server?.ioboard?.atu
    ) {
      syncTx()
    }
    // TX keyed for this operator from elsewhere (CAT "T 1" from WSJT-X):
    // the heartbeat already runs via syncTx; make sure the mic feeds it
    if (s.txMine && !prev.txMine && s.mox && !s.tune && !s.cwxActive && !rtc.microphone && !micOpen) void openMic()
  })

  /** Opens the microphone; quiet: no alert on failure (the live level's own open). */
  const openMic = (deviceId = selectedMicId(), quiet = false): Promise<void> => {
    if (micLiveEnabled() && useMicMeter.getState().status !== 'live') useMicMeter.setState({ status: 'opening', error: '' })
    const p: Promise<void> = rtc.openMicrophone(deviceId).then(
      (stream) => {
        if (micOpen === p) micOpen = null
        if (micLiveEnabled() && !stopped) meter.attach(stream)
      },
      (e: Error) => {
        if (micOpen === p) micOpen = null
        if (micLiveEnabled() && useMicMeter.getState().status !== 'live') useMicMeter.setState({ status: 'error', error: e.message })
        if (!quiet) store.getState().pushAlert('mic', `microphone: ${e.message}`)
      },
    )
    micOpen = p
    return p
  }
  // With the live mic level off, the microphone stays closed until the first
  // transmission (or a mic test), so just listening never switches a Bluetooth
  // headset into its mono hands-free profile or makes Windows duck the audio.
  const autoOpenMic = () => {
    if (stopped || !micLiveEnabled() || rtc.microphone || micOpen) return
    if (store.getState().sessionStatus !== 'active') return
    void openMic(undefined, true)
  }

  // Every PTT change bumps the generation: a press still waiting for the
  // microphone is abandoned when a release / Escape comes in meanwhile.
  let gen = 0
  const ptt = async (on: boolean, tune = false, twoTone = false): Promise<void> => {
    const my = ++gen
    if (intentTimer) clearTimeout(intentTimer)
    if (on && !tune && !rtc.microphone) {
      // first voice TX: ask for the microphone (TUNE needs none); an open
      // already under way is awaited, and a failed one is tried again aloud
      if (micOpen) await micOpen
      if (!rtc.microphone) await openMic()
      if (my !== gen) return
    }
    if (on) {
      // Heartbeat first, so the deadman never sees a gap after MOX goes on.
      pttIntent = true
      syncTx()
      intentTimer = setTimeout(() => {
        pttIntent = false
        syncTx()
      }, 1500)
    } else {
      pttIntent = false
      control.setTxActive(false)
      rtc.setTransmit(false)
    }
    try {
      await control.command(tune ? 'set_tune' : 'set_ptt', tune && twoTone && on ? { on, two_tone: true } : { on })
    } catch (e) {
      pttIntent = false
      syncTx()
      store.getState().pushAlert('tx', (e as Error).message)
      throw e
    }
  }

  const emergencyOff = () => {
    gen++
    if (intentTimer) clearTimeout(intentTimer)
    pttIntent = false
    control.setTxActive(false)
    rtc.setTransmit(false)
    // unconditionally: a press may be in flight that the state does not show yet
    // (unkeying also drops a CW message in progress)
    void control.command('set_tune', { on: false }).catch(() => undefined)
    void control.command('set_ptt', { on: false }).catch(() => undefined)
  }

  // CWX keys the transmitter like MOX: the heartbeat starts first, the
  // server's deadman / TOT / SWR / interlock drops apply, and the key stream
  // stops at once on any unkey.
  const cwSend = async (text: string, wpm: number): Promise<void> => {
    if (intentTimer) clearTimeout(intentTimer)
    pttIntent = true
    syncTx()
    intentTimer = setTimeout(() => {
      pttIntent = false
      syncTx()
    }, 1500)
    try {
      await control.command('cw_send', { text, wpm })
    } catch (e) {
      pttIntent = false
      syncTx()
      store.getState().pushAlert('cw', (e as Error).message)
      throw e
    }
  }

  const cwStop = () => {
    void control.command('cw_stop').catch(() => undefined)
  }

  // Back/forward cache: a page left for another address in the same tab can
  // be kept frozen for minutes with its control socket still open (Chrome
  // caches it whenever no open RTCPeerConnection prevents it, e.g. while
  // WebRTC renegotiates). The server would count a browser that is gone:
  // the radio would not sleep and the operator slot would stay taken. Close
  // both connections when the page goes into the cache; reconnect when it
  // comes back ('hello' starts WebRTC again).
  const onPageHide = (e: PageTransitionEvent) => {
    if (!e.persisted || stopped) return
    if (intentTimer) clearTimeout(intentTimer)
    pttIntent = false
    control.close() // also stops the TX heartbeat
    rtcStarted = false
    rtc.close()
    meter.detach()
    store.getState().setConn({ wsConnected: false })
  }
  const onPageShow = (e: PageTransitionEvent) => {
    if (e.persisted && !stopped) control.connect()
  }
  const win = typeof window === 'undefined' ? null : window
  win?.addEventListener('pagehide', onPageHide)
  win?.addEventListener('pageshow', onPageShow)

  // Opus bitrate / spectrum FPS from config.json ("webrtc" section), if any.
  void fetch('/api/config', { credentials: 'same-origin' })
    .then((r) => (r.ok ? r.json() : null))
    .catch(() => null)
    .then((cfg: { webrtc?: { bitrate?: number; target_fps?: number } } | null) => {
      if (stopped || !cfg?.webrtc) return
      webrtcCfg = cfg.webrtc
      rtc.setStreamOptions(cfg.webrtc.bitrate, cfg.webrtc.target_fps)
    })
  control.connect()
  current = {
    control,
    rtc,
    ptt,
    emergencyOff,
    cwSend,
    cwStop,
    openMic,
    setMicLive: (on) => {
      setMicLiveEnabled(on)
      if (on) {
        const mic = rtc.microphone
        if (mic) meter.attach(mic)
        else autoOpenMic()
        return
      }
      meter.detach()
      // closed again until the next transmission (unless one is on now)
      const s = store.getState()
      if (!pttIntent && !(s.txMine && s.mox)) rtc.closeMicrophone()
    },
    setStream: (bitrate, fps) => {
      webrtcCfg = { bitrate, target_fps: fps }
      rtc.setStreamOptions(bitrate, fps)
      if (rtcStarted) void rtc.connect()
    },
    takeOver: () => {
      if (stopped) return
      rtcStarted = false
      rtc.close()
      meter.detach()
      store.getState().setSessionStatus('connecting', '')
      control.setUrl(urlFor(true))
      control.connect()
    },
    knock: (again = false) => {
      if (stopped) return
      store.setState({ sessionStatus: 'busy', sessionDeclined: false })
      // after "keep it": this knock clears the owner's answer (the next ones are plain)
      if (again) {
        control.setUrl(urlFor() + '&again=1')
        control.connect()
      } else knockAgain()
    },
    handOver: async (to) => {
      store.getState().dropKnock(to)
      await control.command('session_handover', { to })
    },
    decline: async (to) => {
      store.getState().dropKnock(to)
      await control.command('session_decline', { to })
    },
    stop: () => {
      stopped = true
      unsub()
      unsubOp()
      if (knockTimer) clearInterval(knockTimer)
      win?.removeEventListener('pagehide', onPageHide)
      win?.removeEventListener('pageshow', onPageShow)
      if (intentTimer) clearTimeout(intentTimer)
      control.close()
      rtc.close()
      meter.detach()
      current = null
    },
  }
  return current
}

/** Fire-and-forget command helper for UI controls. */
export function sendCommand(cmd: string, data?: unknown): void {
  current?.control.command(cmd, data).catch((e: Error) => useRadio.getState().pushAlert('cmd', `${cmd}: ${e.message}`))
}

/** Debounced variant for sliders and numeric edits (trailing-edge). */
export function sendDebounced(key: string, cmd: string, data: unknown, ms = 40): void {
  current?.control.commandDebounced(key, cmd, data, ms)
}

/** Coalesced variant for scroll-wheel / drag tuning (leading + trailing throttle). */
export function sendCoalesced(key: string, cmd: string, data: unknown, ms = 20): void {
  current?.control.commandCoalesced(key, cmd, data, ms)
}
