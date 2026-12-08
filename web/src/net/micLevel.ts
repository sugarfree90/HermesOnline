// SPDX-License-Identifier: GPL-2.0-or-later
// Live microphone level for the MOX button. The meter reads a clone of the
// TX microphone track: the clone stays enabled, so it measures while the
// WebRTC track is muted during RX. Nothing is sent anywhere: only the level
// is computed, in the browser.

import { create } from 'zustand'

/** off: not measuring · opening: asking for the mic · live: measuring · error: no microphone (see error). */
export type MicMeterStatus = 'off' | 'opening' | 'live' | 'error'

export const useMicMeter = create<{ status: MicMeterStatus; error: string }>(() => ({ status: 'off', error: '' }))

type LevelListener = (peakDb: number) => void
const listeners = new Set<LevelListener>()

/** Mic peaks in dBFS (before the mic gain), every READ_MS while the meter is live. */
export const micLevelBus = {
  subscribe(fn: LevelListener): () => void {
    listeners.add(fn)
    return () => {
      listeners.delete(fn)
    }
  },
}

/** Peak of a block of samples in dBFS (silence: −120). */
export function peakDb(buf: ArrayLike<number>): number {
  let peak = 0
  for (let i = 0; i < buf.length; i++) {
    const a = Math.abs(buf[i])
    if (a > peak) peak = a
  }
  return peak > 1e-6 ? 20 * Math.log10(peak) : -120
}

const LIVE_KEY = 'hermes.micLive'

/** Live mic level (the microphone stays open while receiving): on unless turned off in this browser. */
export function micLiveEnabled(): boolean {
  return globalThis.localStorage?.getItem(LIVE_KEY) !== '0'
}

export function setMicLiveEnabled(on: boolean): void {
  globalThis.localStorage?.setItem(LIVE_KEY, on ? '1' : '0')
}

/** One reading per server meter interval (20 Hz), so a bar means the same in RX and TX. */
const READ_MS = 50

/** Measures one microphone stream; attach() again for a new stream (another device). */
export class MicMeter {
  private ctx: AudioContext | null = null
  private track: MediaStreamTrack | null = null
  private timer: ReturnType<typeof setInterval> | null = null
  private unlock: (() => void) | null = null

  attach(stream: MediaStream): void {
    this.detach('opening')
    const src = stream.getAudioTracks()[0]
    if (!src || src.readyState === 'ended') {
      useMicMeter.setState({ status: 'error', error: 'no microphone track' })
      return
    }
    const track = src.clone()
    track.enabled = true // the TX track is muted in RX; its clone keeps measuring
    track.addEventListener('ended', () => {
      if (this.track === track) useMicMeter.setState({ status: 'error', error: 'the microphone was disconnected' })
    })
    const ctx = new AudioContext({ sampleRate: 48000 })
    const analyser = ctx.createAnalyser()
    analyser.fftSize = 4096 // 85 ms: overlapping windows, no gaps between readings
    ctx.createMediaStreamSource(new MediaStream([track])).connect(analyser)
    const buf = new Float32Array(analyser.fftSize)
    this.timer = setInterval(() => {
      if (ctx.state !== 'running') return
      analyser.getFloatTimeDomainData(buf)
      const db = peakDb(buf)
      for (const fn of listeners) fn(db)
    }, READ_MS)
    // a page nobody has clicked yet starts its AudioContext suspended
    const resume = () => void ctx.resume()
    const unlock = () => {
      window.removeEventListener('pointerdown', resume, true)
      window.removeEventListener('keydown', resume, true)
    }
    if (ctx.state !== 'running') {
      window.addEventListener('pointerdown', resume, true)
      window.addEventListener('keydown', resume, true)
      ctx.addEventListener('statechange', () => ctx.state === 'running' && unlock())
    }
    this.ctx = ctx
    this.track = track
    this.unlock = unlock
    useMicMeter.setState({ status: 'live', error: '' })
  }

  /** Stops measuring and releases the clone (the device closes when the TX track is closed too). */
  detach(status: MicMeterStatus = 'off', error = ''): void {
    if (this.timer) clearInterval(this.timer)
    this.timer = null
    this.unlock?.()
    this.unlock = null
    this.track?.stop()
    this.track = null
    void this.ctx?.close().catch(() => undefined)
    this.ctx = null
    useMicMeter.setState({ status, error })
  }
}
