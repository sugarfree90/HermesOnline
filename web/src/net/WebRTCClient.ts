// SPDX-License-Identifier: GPL-2.0-or-later
// WebRTC session: Opus RX audio in, clean microphone out (no browser DSP),
// and the unreliable / unordered binary `spectrum` DataChannel.

import { ifSpectrumBus, parseSpectrumFrame, spectrumBus, type SpectrumBus } from './spectrum.ts'

/** Must match server/internal/rtc.SpectrumChannelID (pre-negotiated). */
export const SPECTRUM_CHANNEL_ID = 1

/**
 * Microphone constraints for the TX path. The browser must not process the
 * audio: WDSP does all of it on the server (CLAUDE.md invariant 5).
 */
export function micConstraints(deviceId?: string): MediaStreamConstraints {
  return {
    audio: {
      deviceId: deviceId ? { exact: deviceId } : undefined,
      echoCancellation: false,
      noiseSuppression: false,
      autoGainControl: false,
      channelCount: 1,
      sampleRate: 48000,
    },
    video: false,
  }
}

export interface RtcStats {
  state: RTCPeerConnectionState | 'idle'
  rttMs: number | null
  audioKbps: number
  packetLossPct: number
  jitterMs: number | null
}

export interface WebRTCClientOptions {
  clientId: string
  bitrate?: number
  targetFps?: number
  bus?: SpectrumBus
  ifBus?: SpectrumBus
  onState?: (s: RTCPeerConnectionState | 'idle') => void
  onStats?: (s: RtcStats) => void
  onAutoplayBlocked?: (blocked: boolean) => void
  onSpectrumError?: (e: Error) => void
  onFatal?: (status: number, text: string) => void
}

export class WebRTCClient {
  private o: WebRTCClientOptions
  private bus: SpectrumBus
  private ifBus: SpectrumBus
  private pc: RTCPeerConnection | null = null
  private dc: RTCDataChannel | null = null
  private micSender: RTCRtpSender | null = null
  private micStream: MediaStream | null = null
  private statsTimer: ReturnType<typeof setInterval> | null = null
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null
  private backoff = 1000
  private closed = true
  private openGen = 0
  private lastBytes = 0
  private lastTs = 0
  private lastLost = 0
  private lastRecv = 0
  private txEnabled = false
  readonly audio: HTMLAudioElement

  constructor(o: WebRTCClientOptions) {
    this.o = o
    this.bus = o.bus ?? spectrumBus
    this.ifBus = o.ifBus ?? ifSpectrumBus
    this.audio = document.createElement('audio')
    this.audio.autoplay = true
    this.audio.setAttribute('playsinline', '')
  }

  /** Opus bitrate (bps) / spectrum FPS for the next (re)connect. */
  setStreamOptions(bitrate?: number, targetFps?: number): void {
    if (bitrate) this.o.bitrate = bitrate
    if (targetFps) this.o.targetFps = targetFps
  }

  async connect(): Promise<void> {
    this.closed = false
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
    }
    try {
      await this.open()
      this.backoff = 1000
    } catch (e) {
      console.warn('WebRTC connect failed:', e)
      this.scheduleReconnect()
    }
  }

  private scheduleReconnect(): void {
    if (this.closed) return
    this.teardown()
    this.reconnectTimer = setTimeout(() => void this.connect(), this.backoff)
    this.backoff = Math.min(this.backoff * 2, 15_000)
  }

  private async open(): Promise<void> {
    const gen = ++this.openGen
    this.teardown()
    const pc = new RTCPeerConnection({ bundlePolicy: 'max-bundle' })
    this.pc = pc
    const dc = pc.createDataChannel('spectrum', {
      negotiated: true,
      id: SPECTRUM_CHANNEL_ID,
      ordered: false,
      maxRetransmits: 0,
    })
    dc.binaryType = 'arraybuffer'
    dc.onmessage = (ev: MessageEvent) => {
      if (!(ev.data instanceof ArrayBuffer)) return
      try {
        const frame = parseSpectrumFrame(ev.data)
        ;(frame.isIF ? this.ifBus : this.bus).publish(frame)
      } catch (e) {
        this.o.onSpectrumError?.(e as Error)
      }
    }
    this.dc = dc

    // One sendrecv audio transceiver: RX audio in, microphone out. The mic
    // track is attached later (after permission) with replaceTrack, so no
    // renegotiation is needed.
    const tr = pc.addTransceiver('audio', { direction: 'sendrecv' })
    this.micSender = tr.sender
    if (this.micStream) {
      const t = this.micStream.getAudioTracks()[0]
      if (t) {
        t.enabled = this.txEnabled
        await tr.sender.replaceTrack(t)
      }
    }
    if (gen !== this.openGen || this.closed) {
      pc.close()
      return
    }
    pc.ontrack = (ev) => {
      const stream = ev.streams[0] ?? new MediaStream([ev.track])
      this.audio.srcObject = stream
      this.tryPlay()
    }
    pc.onconnectionstatechange = () => {
      if (this.pc !== pc) return
      this.o.onState?.(pc.connectionState)
      if (pc.connectionState === 'failed' || pc.connectionState === 'closed') this.scheduleReconnect()
      if (pc.connectionState === 'disconnected') {
        // give ICE a moment to recover before rebuilding
        setTimeout(() => {
          if (this.pc === pc && pc.connectionState === 'disconnected') this.scheduleReconnect()
        }, 3000)
      }
    }
    this.o.onState?.('new')

    const offer = await pc.createOffer()
    if (gen !== this.openGen || this.closed) {
      pc.close()
      return
    }
    // RX audio is stereo (RX1 left / RX2 right): tell the server we decode
    // stereo Opus, otherwise Chrome downmixes to mono.
    await pc.setLocalDescription({ type: offer.type, sdp: preferStereoOpus(offer.sdp ?? '') })
    await waitIceComplete(pc, 2000)
    if (gen !== this.openGen || this.closed) {
      pc.close()
      return
    }
    const res = await fetch('/api/webrtc/offer', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        sdp: pc.localDescription?.sdp,
        type: 'offer',
        client_id: this.o.clientId,
        bitrate: this.o.bitrate,
        target_fps: this.o.targetFps,
      }),
    })
    if (gen !== this.openGen || this.closed) {
      pc.close()
      return
    }
    if (!res.ok) {
      const txt = await res.text()
      if (res.status === 409 || res.status === 401 || res.status === 403) {
        this.closed = true
        this.teardown()
        this.o.onFatal?.(res.status, txt)
        return
      }
      throw new Error(`offer rejected: HTTP ${res.status} ${txt}`)
    }
    const answer = (await res.json()) as { sdp: string; type: RTCSdpType }
    if (gen !== this.openGen || this.closed) {
      pc.close()
      return
    }
    await pc.setRemoteDescription(answer)
    if (gen !== this.openGen || this.closed) return
    this.startStats()
  }

  /** Plays RX audio; reports when the browser's autoplay policy blocks it. */
  tryPlay(): void {
    this.audio.play().then(
      () => this.o.onAutoplayBlocked?.(false),
      () => this.o.onAutoplayBlocked?.(true),
    )
  }

  /** Must be called from a user gesture when autoplay was blocked. */
  async enableAudio(): Promise<void> {
    this.tryPlay()
  }

  /** Selects the audio output device where supported (Chrome / Edge). */
  async setOutputDevice(deviceId: string): Promise<boolean> {
    const a = this.audio as HTMLAudioElement & { setSinkId?: (id: string) => Promise<void> }
    if (!a.setSinkId) return false
    await a.setSinkId(deviceId)
    return true
  }

  /**
   * Opens the microphone (permission prompt) with all browser processing
   * disabled and attaches it muted. setTransmit(true) un-mutes instantly.
   */
  async openMicrophone(deviceId?: string): Promise<MediaStream> {
    if (!navigator.mediaDevices?.getUserMedia) throw new Error('the browser gives the microphone only to HTTPS pages')
    const stream = await navigator.mediaDevices.getUserMedia(micConstraints(deviceId))
    this.micStream?.getTracks().forEach((t) => t.stop())
    this.micStream = stream
    const track = stream.getAudioTracks()[0]
    track.enabled = this.txEnabled
    if (this.micSender) await this.micSender.replaceTrack(track)
    return stream
  }

  get microphone(): MediaStream | null {
    return this.micStream
  }

  /** Releases the microphone; openMicrophone opens it again (the next transmission does). */
  closeMicrophone(): void {
    this.micStream?.getTracks().forEach((t) => t.stop())
    this.micStream = null
    void this.micSender?.replaceTrack(null).catch(() => undefined)
  }

  /** Enables the mic track only while MOX (track.enabled: no device re-open delay). */
  setTransmit(on: boolean): void {
    this.txEnabled = on
    for (const t of this.micStream?.getAudioTracks() ?? []) t.enabled = on
  }

  private startStats(): void {
    if (this.statsTimer) clearInterval(this.statsTimer)
    this.lastBytes = 0
    this.lastTs = 0
    this.statsTimer = setInterval(() => void this.pollStats(), 1000)
  }

  private async pollStats(): Promise<void> {
    const pc = this.pc
    if (!pc) return
    let report: RTCStatsReport
    try {
      report = await pc.getStats()
    } catch {
      return
    }
    let rtt: number | null = null
    let bytes = 0
    let lost = 0
    let recv = 0
    let jitter: number | null = null
    report.forEach((s: Record<string, unknown>) => {
      if (s.type === 'candidate-pair' && s.state === 'succeeded' && typeof s.currentRoundTripTime === 'number') {
        rtt = s.currentRoundTripTime * 1000
      }
      if (s.type === 'inbound-rtp' && s.kind === 'audio') {
        bytes = Number(s.bytesReceived ?? 0)
        lost = Number(s.packetsLost ?? 0)
        recv = Number(s.packetsReceived ?? 0)
        if (typeof s.jitter === 'number') jitter = s.jitter * 1000
      }
    })
    const now = performance.now()
    let kbps = 0
    if (this.lastTs > 0 && now > this.lastTs) kbps = ((bytes - this.lastBytes) * 8) / (now - this.lastTs)
    const dl = lost - this.lastLost
    const dr = recv - this.lastRecv
    const lossPct = dl + dr > 0 ? (100 * Math.max(0, dl)) / (dl + dr) : 0
    this.lastBytes = bytes
    this.lastTs = now
    this.lastLost = lost
    this.lastRecv = recv
    this.o.onStats?.({ state: pc.connectionState, rttMs: rtt, audioKbps: kbps, packetLossPct: lossPct, jitterMs: jitter })
  }

  get dataChannelState(): RTCDataChannelState | 'none' {
    return this.dc?.readyState ?? 'none'
  }

  private teardown(): void {
    if (this.statsTimer) clearInterval(this.statsTimer)
    this.statsTimer = null
    if (this.dc) {
      this.dc.onmessage = null
      this.dc.close()
      this.dc = null
    }
    if (this.pc) {
      this.pc.ontrack = null
      this.pc.onconnectionstatechange = null
      this.pc.close()
      this.pc = null
    }
    this.micSender = null
    this.audio.srcObject = null
    this.lastBytes = 0
    this.lastTs = 0
    this.lastLost = 0
    this.lastRecv = 0
  }

  close(): void {
    this.closed = true
    this.openGen++
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
    }
    this.teardown()
    this.micStream?.getTracks().forEach((t) => t.stop())
    this.micStream = null
    this.o.onState?.('idle')
  }
}

function waitIceComplete(pc: RTCPeerConnection, timeoutMs: number): Promise<void> {
  if (pc.iceGatheringState === 'complete') return Promise.resolve()
  return new Promise((resolve) => {
    const done = () => {
      pc.removeEventListener('icegatheringstatechange', check)
      clearTimeout(t)
      resolve()
    }
    const check = () => {
      if (pc.iceGatheringState === 'complete') done()
    }
    const t = setTimeout(done, timeoutMs)
    pc.addEventListener('icegatheringstatechange', check)
  })
}

/** Adds stereo=1 to the Opus fmtp line(s) of an SDP (receive stereo). */
export function preferStereoOpus(sdp: string): string {
  const eol = sdp.includes('\r\n') ? '\r\n' : '\n'
  const lines = sdp.split(eol)
  const pts = lines.map((l) => /^a=rtpmap:(\d+) opus\/48000(\/2)?$/i.exec(l)?.[1]).filter((p): p is string => !!p)
  if (!pts.length) return sdp
  return lines
    .map((line) => {
      const m = /^a=fmtp:(\d+) (.*)$/.exec(line)
      if (!m || !pts.includes(m[1]) || /(^|;)\s*stereo=1/.test(m[2])) return line
      return `${line};stereo=1`
    })
    .join(eol)
}
