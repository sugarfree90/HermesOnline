// SPDX-License-Identifier: GPL-2.0-or-later
// /ws/control client: JSON state / patch / meters / alert from the server,
// commands with acks, the TX heartbeat (every 150 ms while transmitting)
// and reconnect with exponential backoff.

export const WS_CODE_KICKED = 4009
export const WS_CODE_BUSY = 4010
export const WS_CODE_UNAUTH = 4001

export interface WSCloseEvent {
  code?: number
  reason?: string
}

export interface WSLike {
  readyState: number
  send(data: string): void
  close(code?: number, reason?: string): void
  onopen: ((ev: unknown) => void) | null
  onclose: ((ev: WSCloseEvent) => void) | null
  onerror: ((ev: unknown) => void) | null
  onmessage: ((ev: { data: unknown }) => void) | null
}

export type WSFactory = (url: string) => WSLike

export interface ServerMessage {
  type: string
  data?: unknown
  id?: number
  ok?: boolean
  error?: string
  client_id?: string
}

export interface ControlClientOptions {
  url: string
  wsFactory?: WSFactory
  heartbeatMs?: number
  backoffMinMs?: number
  backoffMaxMs?: number
  ackTimeoutMs?: number
  onMessage?: (m: ServerMessage) => void
  onStatus?: (connected: boolean) => void
  onClose?: (code: number, reason: string) => void
}

const OPEN = 1

interface Pending {
  resolve: () => void
  reject: (e: Error) => void
  timer: ReturnType<typeof setTimeout>
}

/** Builds ws(s)://host/ws/control?client=<id> for the current page, with
 *  the operator's call sign / computer name / description (shown to other
 *  operators of this station when they ask for the session). */
export function controlUrl(
  clientId: string,
  loc: Location = window.location,
  takeover = false,
  who?: { call?: string; name?: string; desc?: string } | null,
): string {
  const proto = loc.protocol === 'https:' ? 'wss:' : 'ws:'
  let q = `client=${encodeURIComponent(clientId)}${takeover ? '&takeover=1' : ''}`
  for (const k of ['call', 'name', 'desc'] as const) {
    if (who?.[k]) q += `&${k}=${encodeURIComponent(who[k]!)}`
  }
  return `${proto}//${loc.host}/ws/control?${q}`
}

export class ControlClient {
  private opts: Required<Omit<ControlClientOptions, 'onMessage' | 'onStatus' | 'onClose'>> &
    Pick<ControlClientOptions, 'onMessage' | 'onStatus' | 'onClose'>
  private ws: WSLike | null = null
  private closed = false
  private backoff: number
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null
  private hbTimer: ReturnType<typeof setInterval> | null = null
  private nextId = 1
  private pending = new Map<number, Pending>()
  private debounces = new Map<string, ReturnType<typeof setTimeout>>()
  private coalesced = new Map<string, { lastAt: number; timer: ReturnType<typeof setTimeout> | null; latest: { cmd: string; data: unknown } | null }>()
  connected = false
  txActive = false
  heartbeatsSent = 0

  constructor(o: ControlClientOptions) {
    this.opts = {
      wsFactory: (u) => new WebSocket(u) as unknown as WSLike,
      heartbeatMs: 150,
      backoffMinMs: 500,
      backoffMaxMs: 10_000,
      ackTimeoutMs: 5000,
      ...o,
    }
    this.backoff = this.opts.backoffMinMs
  }

  setUrl(url: string): void {
    this.opts.url = url
  }

  connect(): void {
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
    }
    if (this.ws) {
      const old = this.ws
      this.ws = null
      old.onopen = null
      old.onclose = null
      old.onerror = null
      old.onmessage = null
      old.close(1000, 'reconnect')
    }
    this.closed = false
    this.backoff = this.opts.backoffMinMs
    this.open()
  }

  private open(): void {
    const ws = this.opts.wsFactory(this.opts.url)
    this.ws = ws
    ws.onopen = () => {
      this.connected = true
      this.backoff = this.opts.backoffMinMs
      this.opts.onStatus?.(true)
      if (this.txActive) this.beat()
    }
    ws.onmessage = (ev) => {
      if (typeof ev.data !== 'string') return
      let m: ServerMessage
      try {
        m = JSON.parse(ev.data) as ServerMessage
      } catch {
        return
      }
      if (m.type === 'ack' && typeof m.id === 'number') {
        const p = this.pending.get(m.id)
        if (p) {
          clearTimeout(p.timer)
          this.pending.delete(m.id)
          if (m.ok) p.resolve()
          else p.reject(new Error(m.error ?? 'command failed'))
        }
      }
      this.opts.onMessage?.(m)
    }
    ws.onerror = () => {
      /* onclose follows */
    }
    ws.onclose = (ev) => {
      if (this.ws !== ws) return
      this.ws = null
      const was = this.connected
      this.connected = false
      if (was) this.opts.onStatus?.(false)
      for (const [id, p] of this.pending) {
        clearTimeout(p.timer)
        p.reject(new Error('connection closed'))
        this.pending.delete(id)
      }
      const code = ev?.code ?? 0
      const reason = ev?.reason ?? ''
      if (code === WS_CODE_KICKED || code === WS_CODE_BUSY || code === WS_CODE_UNAUTH) {
        this.closed = true
        this.setTxActive(false)
      }
      this.opts.onClose?.(code, reason)
      if (!this.closed) {
        this.reconnectTimer = setTimeout(() => this.open(), this.backoff)
        this.backoff = Math.min(this.backoff * 2, this.opts.backoffMaxMs)
      }
    }
  }

  close(): void {
    this.closed = true
    this.setTxActive(false)
    if (this.reconnectTimer) clearTimeout(this.reconnectTimer)
    for (const t of this.debounces.values()) clearTimeout(t)
    this.debounces.clear()
    for (const c of this.coalesced.values()) {
      if (c.timer) clearTimeout(c.timer)
    }
    this.coalesced.clear()
    this.ws?.close(1000, 'bye')
    this.ws = null
    this.connected = false
  }

  private sendRaw(obj: unknown): boolean {
    if (!this.ws || this.ws.readyState !== OPEN) return false
    this.ws.send(JSON.stringify(obj))
    return true
  }

  private beat(): void {
    if (this.sendRaw({ type: 'tx_heartbeat' })) this.heartbeatsSent++
  }

  /**
   * Starts / stops the TX heartbeat. Call with mox || tune. The server's
   * deadman drops TX when heartbeats stop for 500 ms.
   */
  setTxActive(on: boolean): void {
    if (on === this.txActive) return
    this.txActive = on
    if (on) {
      this.beat()
      this.hbTimer = setInterval(() => this.beat(), this.opts.heartbeatMs)
    } else if (this.hbTimer) {
      clearInterval(this.hbTimer)
      this.hbTimer = null
    }
  }

  /** Sends a command and resolves on the server's ack. */
  command(cmd: string, data?: unknown): Promise<void> {
    const id = this.nextId++
    return new Promise<void>((resolve, reject) => {
      if (!this.sendRaw({ type: 'cmd', id, cmd, data })) {
        reject(new Error('not connected'))
        return
      }
      const timer = setTimeout(() => {
        this.pending.delete(id)
        reject(new Error(`${cmd}: no ack`))
      }, this.opts.ackTimeoutMs)
      this.pending.set(id, { resolve, reject, timer })
    })
  }

  /**
   * Trailing-edge debounce per key (VFO knob, sliders): only the last
   * value within `ms` is sent.
   */
  commandDebounced(key: string, cmd: string, data: unknown, ms = 40): void {
    const t = this.debounces.get(key)
    if (t) clearTimeout(t)
    this.debounces.set(
      key,
      setTimeout(() => {
        this.debounces.delete(key)
        this.command(cmd, data).catch(() => {
          /* surfaced through state resync */
        })
      }, ms),
    )
  }

  /**
   * Leading + trailing throttle per key (VFO scroll wheel / drag): sends
   * immediately when `ms` has elapsed since the previous send, otherwise keeps
   * only the latest value and flushes it once the window expires.
   */
  commandCoalesced(key: string, cmd: string, data: unknown, ms = 20): void {
    const now = Date.now()
    let entry = this.coalesced.get(key)
    if (!entry) {
      entry = { lastAt: -Infinity, timer: null, latest: null }
      this.coalesced.set(key, entry)
    }
    const elapsed = now - entry.lastAt
    if (elapsed >= ms && !entry.timer) {
      entry.lastAt = now
      entry.latest = null
      this.command(cmd, data).catch(() => {
        /* surfaced through state resync */
      })
      return
    }
    entry.latest = { cmd, data }
    if (entry.timer) return
    const wait = Math.max(1, ms - Math.max(0, elapsed))
    entry.timer = setTimeout(() => {
      entry!.timer = null
      const pending = entry!.latest
      entry!.latest = null
      if (!pending) return
      entry!.lastAt = Date.now()
      this.command(pending.cmd, pending.data).catch(() => {
        /* surfaced through state resync */
      })
    }, wait)
  }
}
