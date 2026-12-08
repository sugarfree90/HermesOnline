// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { createRadioStore, getClientId, rxFreq, txFreq } from './radioStore.ts'
import { micConstraints } from '../net/WebRTCClient.ts'

const baseState = {
  radio: { connected: true, sim: true, addr: 'sim', firmware: '', sample_rate: 192000, stream: 'running' },
  vfo_a: 14_074_000,
  vfo_b: 7_074_000,
  split: false,
  center_hz: 14_074_000,
  ctun: false,
  mode: 'USB',
  filter_low: 150,
  filter_high: 2850,
  band: '20m',
  lna_db: 20,
  drive: 0.5,
  pa: false,
  rx: { AGC: 3, NR: 2, NB: true, NB2: false, ANF: true, SNB: false },
  tx: { MicGainDb: 0 },
  notches: null,
  mox: false,
  tune: false,
  tx_owner: '',
  interlock: '',
}

describe('RIT / XIT / CWX in the store', () => {
  it('derives where RX1 listens and where TX goes', () => {
    const store = createRadioStore('me')
    store.getState().handleMessage({ type: 'state', data: { ...baseState, rit_on: true, rit_hz: -500, xit_on: false, xit_hz: 300 } })
    let s = store.getState()
    expect([s.rxHz, s.txHz, s.ritOn, s.ritHz, s.xitOn, s.xitHz]).toEqual([14_073_500, 14_074_000, true, -500, false, 300])
    store.getState().handleMessage({ type: 'patch', data: { xit_on: true, split: true } })
    s = store.getState()
    expect([s.rxHz, s.txHz]).toEqual([14_073_500, 7_074_300]) // split: VFO B + XIT
    store.getState().handleMessage({ type: 'patch', data: { mox: true, tx_owner: 'me', cwx: { active: true, wpm: 25 } } })
    s = store.getState()
    expect(s.cwxActive && s.txMine).toBe(true)
    // an older server without the fields
    store.getState().handleMessage({ type: 'state', data: baseState })
    s = store.getState()
    expect([s.rxHz, s.txHz, s.cwxActive, s.ritOn]).toEqual([14_074_000, 14_074_000, false, false])
    expect(rxFreq({ vfo_a: 7e6, rit_on: false, rit_hz: 100 })).toBe(7e6)
    expect(txFreq({ vfo_a: 7e6, vfo_b: 7.01e6, split: false, xit_on: true, xit_hz: -100 })).toBe(6_999_900)
  })
})

describe('radioStore', () => {
  it('flattens state and merges patches', () => {
    const store = createRadioStore('me')
    store.getState().handleMessage({ type: 'patch', data: { vfo_a: 1 } }) // ignored before state
    expect(store.getState().vfoA).toBe(0)
    store.getState().handleMessage({ type: 'state', data: baseState })
    let s = store.getState()
    expect(s.vfoA).toBe(14_074_000)
    expect(s.drivePct).toBe(50)
    expect(s.agc).toBe(3)
    expect(s.nrMode).toBe(2)
    expect(s.nb && s.anf).toBe(true)
    store.getState().handleMessage({ type: 'patch', data: { vfo_a: 14_200_000, mox: true, tx_owner: 'me' } })
    s = store.getState()
    expect(s.vfoA).toBe(14_200_000)
    expect(s.mode).toBe('USB')
    expect(s.mox).toBe(true)
    expect(s.txMine).toBe(true)
    store.getState().handleMessage({ type: 'patch', data: { tx_owner: 'other' } })
    expect(store.getState().txMine).toBe(false)
  })

  it('keeps meters and alerts', () => {
    const store = createRadioStore('me')
    store.getState().handleMessage({ type: 'meters', data: { s_dbm: -73, s_units: 'S9' } })
    expect(store.getState().meters?.s_units).toBe('S9')
    store.getState().handleMessage({ type: 'alert', data: { Kind: 'deadman', Reason: 'heartbeat lost' } })
    const a = store.getState().alerts
    expect(a).toHaveLength(1)
    expect(a[0].kind).toBe('deadman')
    store.getState().dismissAlert(a[0].id)
    expect(store.getState().alerts).toHaveLength(0)
  })

  it('tracks single-session busy/kicked and hydrates bandplan & hl2 config', () => {
    const store = createRadioStore('me')
    store.getState().handleMessage({ type: 'session_busy', error: 'occupied' })
    expect(store.getState().sessionStatus).toBe('busy')
    expect(store.getState().sessionReason).toBe('occupied')

    store.getState().handleMessage({ type: 'hello', client_id: 'me' })
    expect(store.getState().sessionStatus).toBe('active')

    store.getState().handleMessage({
      type: 'state',
      data: {
        ...baseState,
        bandplan: { region: 2, block_tx_outside: false },
        hl2: { active_oc_mask: 0x44, oc_enabled: true },
      },
    })
    expect(store.getState().bandplan).toEqual({ region: 2, block_tx_outside: false })
    expect(store.getState().hl2?.active_oc_mask).toBe(0x44)

    store.getState().handleMessage({ type: 'kicked', error: 'taken over' })
    expect(store.getState().sessionStatus).toBe('kicked')
    expect(store.getState().sessionReason).toBe('taken over')
  })

  it('persists the client id per session', () => {
    const mem = new Map<string, string>()
    const st = { getItem: (k: string) => mem.get(k) ?? null, setItem: (k: string, v: string) => void mem.set(k, v) }
    const a = getClientId(st)
    expect(a).toMatch(/^[\w-]{6,}$/)
    expect(getClientId(st)).toBe(a)
  })
})

describe('micConstraints', () => {
  it('disables every browser audio processing stage', () => {
    const a = micConstraints('dev1').audio as MediaTrackConstraints
    expect(a.echoCancellation).toBe(false)
    expect(a.noiseSuppression).toBe(false)
    expect(a.autoGainControl).toBe(false)
    expect(a.channelCount).toBe(1)
    expect(a.sampleRate).toBe(48000)
    expect(a.deviceId).toEqual({ exact: 'dev1' })
    expect((micConstraints().audio as MediaTrackConstraints).deviceId).toBeUndefined()
  })
})
