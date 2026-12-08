// SPDX-License-Identifier: GPL-2.0-or-later
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ControlClient, WS_CODE_BUSY, WS_CODE_KICKED, controlUrl, type WSCloseEvent, type WSLike } from './ControlClient.ts'

class MockWS implements WSLike {
  static all: MockWS[] = []
  readyState = 0
  sent: { at: number; msg: Record<string, unknown> }[] = []
  onopen: ((ev: unknown) => void) | null = null
  onclose: ((ev: WSCloseEvent) => void) | null = null
  onerror: ((ev: unknown) => void) | null = null
  onmessage: ((ev: { data: unknown }) => void) | null = null
  url: string
  constructor(url: string) {
    this.url = url
    MockWS.all.push(this)
  }
  send(data: string) {
    this.sent.push({ at: Date.now(), msg: JSON.parse(data) as Record<string, unknown> })
  }
  close(code = 1000, reason = '') {
    this.readyState = 3
    this.onclose?.({ code, reason })
  }
  open() {
    this.readyState = 1
    this.onopen?.({})
  }
  serverSend(obj: unknown) {
    this.onmessage?.({ data: JSON.stringify(obj) })
  }
  heartbeats() {
    return this.sent.filter((s) => s.msg.type === 'tx_heartbeat')
  }
}

function makeClient(extra: Partial<ConstructorParameters<typeof ControlClient>[0]> = {}) {
  const c = new ControlClient({ url: 'ws://x/ws/control?client=t', wsFactory: (u) => new MockWS(u), ...extra })
  c.connect()
  const ws = MockWS.all[MockWS.all.length - 1]
  ws.open()
  return { c, ws }
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(0)
  MockWS.all = []
})
afterEach(() => {
  vi.useRealTimers()
})

describe('ControlClient TX heartbeat', () => {
  it('sends nothing while not transmitting', () => {
    const { ws } = makeClient()
    vi.advanceTimersByTime(2000)
    expect(ws.heartbeats()).toHaveLength(0)
  })

  it('sends tx_heartbeat every ~150 ms only while TX is active', () => {
    const { c, ws } = makeClient()
    vi.advanceTimersByTime(500)
    c.setTxActive(true) // immediate beat at t=500
    vi.advanceTimersByTime(1500) // beats at 650 .. 2000
    c.setTxActive(false)
    vi.advanceTimersByTime(1500)

    const hb = ws.heartbeats()
    expect(hb).toHaveLength(11)
    expect(hb[0].at).toBe(500)
    for (let i = 1; i < hb.length; i++) {
      const gap = hb[i].at - hb[i - 1].at
      expect(gap).toBeGreaterThanOrEqual(140)
      expect(gap).toBeLessThanOrEqual(160)
    }
    expect(hb[hb.length - 1].at).toBeLessThanOrEqual(2000)
    expect(c.heartbeatsSent).toBe(11)
  })

  it('never leaves a gap near the 500 ms deadman', () => {
    const { c, ws } = makeClient()
    c.setTxActive(true)
    vi.advanceTimersByTime(10_000)
    const hb = ws.heartbeats()
    const maxGap = Math.max(...hb.slice(1).map((h, i) => h.at - hb[i].at))
    expect(maxGap).toBeLessThan(500)
    c.setTxActive(true) // idempotent: no second interval
    vi.advanceTimersByTime(150)
    expect(ws.heartbeats().length - hb.length).toBe(1)
  })

  it('resumes heartbeats immediately after a reconnect while TX is active', () => {
    const { c, ws } = makeClient()
    c.setTxActive(true)
    ws.close()
    vi.advanceTimersByTime(500) // backoff min
    const ws2 = MockWS.all[1]
    expect(ws2).toBeDefined()
    ws2.open()
    expect(ws2.heartbeats()).toHaveLength(1)
    vi.advanceTimersByTime(300)
    expect(ws2.heartbeats().length).toBeGreaterThanOrEqual(3)
  })

  it('stops heartbeats on close()', () => {
    const { c, ws } = makeClient()
    c.setTxActive(true)
    c.close()
    const n = ws.heartbeats().length
    vi.advanceTimersByTime(1000)
    expect(ws.heartbeats().length).toBe(n)
  })
})

describe('ControlClient commands', () => {
  it('resolves on ack and rejects on error ack', async () => {
    const { c, ws } = makeClient()
    const p1 = c.command('set_freq', { hz: 14_074_000 })
    const p2 = c.command('set_mode', { mode: 'XYZ' })
    const [m1, m2] = ws.sent.map((s) => s.msg)
    expect(m1).toMatchObject({ type: 'cmd', cmd: 'set_freq', data: { hz: 14_074_000 } })
    ws.serverSend({ type: 'ack', id: m1.id, ok: true })
    ws.serverSend({ type: 'ack', id: m2.id, ok: false, error: 'bad mode' })
    await expect(p1).resolves.toBeUndefined()
    await expect(p2).rejects.toThrow('bad mode')
  })

  it('times out without an ack', async () => {
    const { c } = makeClient({ ackTimeoutMs: 1000 })
    const p = c.command('set_lna', { db: 10 })
    vi.advanceTimersByTime(1001)
    await expect(p).rejects.toThrow(/no ack/)
  })

  it('debounces to the trailing value', () => {
    const { c, ws } = makeClient()
    for (let i = 0; i < 20; i++) {
      c.commandDebounced('vfo', 'set_freq', { hz: 14_000_000 + i * 10 })
      vi.advanceTimersByTime(10)
    }
    vi.advanceTimersByTime(50)
    const cmds = ws.sent.filter((s) => s.msg.cmd === 'set_freq')
    expect(cmds).toHaveLength(1)
    expect(cmds[0].msg.data).toEqual({ hz: 14_000_190 })
  })

  it('reconnects with exponential backoff', () => {
    makeClient({ backoffMinMs: 100, backoffMaxMs: 400 })
    const opens: number[] = []
    for (let i = 0; i < 4; i++) {
      MockWS.all[MockWS.all.length - 1].close()
      const t0 = Date.now()
      const n = MockWS.all.length
      while (MockWS.all.length === n) vi.advanceTimersByTime(10)
      opens.push(Date.now() - t0)
    }
    expect(opens).toEqual([100, 200, 400, 400])
  })

  it('builds ws:// and wss:// URLs from the page location', () => {
    expect(controlUrl('a b', { protocol: 'https:', host: 'radio.example:443' } as Location)).toBe(
      'wss://radio.example:443/ws/control?client=a%20b',
    )
    expect(controlUrl('c', { protocol: 'http:', host: '192.0.2.10:8090' } as Location)).toBe('ws://192.0.2.10:8090/ws/control?client=c')
    expect(controlUrl('c', { protocol: 'http:', host: '192.0.2.10:8090' } as Location, true)).toBe(
      'ws://192.0.2.10:8090/ws/control?client=c&takeover=1',
    )
  })

  it('stops reconnecting on single-session close codes 4009 and 4010', () => {
    const closes: number[] = []
    const { c, ws } = makeClient({ onClose: (code) => closes.push(code) })
    c.setTxActive(true)
    ws.close(WS_CODE_BUSY, 'busy')
    vi.advanceTimersByTime(10_000)
    expect(MockWS.all).toHaveLength(1)
    expect(closes).toEqual([WS_CODE_BUSY])
    expect(c.txActive).toBe(false)

    c.connect()
    const ws2 = MockWS.all[1]
    ws2.open()
    ws2.close(WS_CODE_KICKED, 'kicked')
    vi.advanceTimersByTime(10_000)
    expect(MockWS.all).toHaveLength(2)
    expect(closes).toEqual([WS_CODE_BUSY, WS_CODE_KICKED])
  })

  it('coalesces continuous wheel updates with leading edge + bounded rate + final flush', () => {
    const { c, ws } = makeClient()
    c.commandCoalesced('vfo', 'set_freq', { hz: 7_100_100 }, 20)
    // Leading edge fires immediately at t = 0
    expect(ws.sent.filter((m) => m.msg.cmd === 'set_freq')).toHaveLength(1)
    vi.advanceTimersByTime(10)
    c.commandCoalesced('vfo', 'set_freq', { hz: 7_100_200 }, 20)
    vi.advanceTimersByTime(5)
    c.commandCoalesced('vfo', 'set_freq', { hz: 7_100_300 }, 20)
    expect(ws.sent.filter((m) => m.msg.cmd === 'set_freq')).toHaveLength(1)
    vi.advanceTimersByTime(10)
    const freqs = ws.sent.filter((m) => m.msg.cmd === 'set_freq').map((m) => (m.msg.data as { hz: number }).hz)
    expect(freqs).toEqual([7_100_100, 7_100_300])
  })
})
