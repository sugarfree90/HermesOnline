// SPDX-License-Identifier: GPL-2.0-or-later
// Local microphone check before transmitting: a real-time VU level and an
// optional short local monitor. Uses its own getUserMedia stream with the
// same "no browser DSP" constraints; nothing is sent to the radio.

import { micConstraints } from './WebRTCClient.ts'

export class MicLoopback {
  private ctx: AudioContext | null = null
  private stream: MediaStream | null = null
  private analyser: AnalyserNode | null = null
  private monitorGain: GainNode | null = null
  private buf: Float32Array<ArrayBuffer> = new Float32Array(2048)
  private peakHold = -120

  async start(deviceId?: string): Promise<void> {
    this.stop()
    this.stream = await navigator.mediaDevices.getUserMedia(micConstraints(deviceId))
    this.ctx = new AudioContext({ sampleRate: 48000 })
    const src = this.ctx.createMediaStreamSource(this.stream)
    this.analyser = this.ctx.createAnalyser()
    this.analyser.fftSize = 2048
    this.buf = new Float32Array(this.analyser.fftSize)
    this.monitorGain = this.ctx.createGain()
    this.monitorGain.gain.value = 0
    src.connect(this.analyser)
    src.connect(this.monitorGain).connect(this.ctx.destination)
  }

  get running(): boolean {
    return this.stream !== null
  }

  /** Track settings as granted by the browser (verify EC/NS/AGC are off). */
  settings(): MediaTrackSettings | null {
    return this.stream?.getAudioTracks()[0]?.getSettings() ?? null
  }

  /** RMS and peak level in dBFS of the latest analysis window. */
  level(): { rmsDb: number; peakDb: number; peakHoldDb: number } {
    if (!this.analyser) return { rmsDb: -120, peakDb: -120, peakHoldDb: -120 }
    this.analyser.getFloatTimeDomainData(this.buf)
    let sum = 0
    let peak = 0
    for (const v of this.buf) {
      sum += v * v
      const a = Math.abs(v)
      if (a > peak) peak = a
    }
    const rmsDb = 10 * Math.log10(sum / this.buf.length + 1e-12)
    const peakDb = 20 * Math.log10(peak + 1e-6)
    this.peakHold = Math.max(peakDb, this.peakHold - 0.5)
    return { rmsDb, peakDb, peakHoldDb: this.peakHold }
  }

  /** Local monitor through the speakers (use headphones to avoid feedback). */
  setMonitor(on: boolean, gain = 0.8): void {
    if (this.monitorGain) this.monitorGain.gain.value = on ? gain : 0
    if (on) void this.ctx?.resume()
  }

  stop(): void {
    this.stream?.getTracks().forEach((t) => t.stop())
    this.stream = null
    void this.ctx?.close()
    this.ctx = null
    this.analyser = null
    this.monitorGain = null
    this.peakHold = -120
  }
}
