// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { AlertLogList, AlertToast } from './Alerts.tsx'
import { addAlert, hoverAlert, logAlert } from '../../store/alerts.ts'
import { fpsDetails, stuttered, type PanafallFps } from '../Panafall/PanafallToolbar.tsx'

const noop = () => {}

describe('alert toast', () => {
  it('shows the severity, the label, the repeat count and a running countdown', () => {
    let l = addAlert([], 1, 'bandplan', 'TX zablokowane', 0)
    l = addAlert(l, 2, 'bandplan', 'TX zablokowane', 1000)
    const html = renderToStaticMarkup(<AlertToast a={l[0]} now={2000} pinned={false} onDismiss={noop} onHover={noop} />)
    expect(html).toContain('data-severity="info"')
    expect(html).toContain('Bandplan')
    expect(html).toContain('×2')
    // 5 s info toast refreshed at 1 s, rendered at 2 s: 1 s into the animation
    expect(html).toContain('hermes-alert-ttl 5000ms linear -1000ms forwards')
  })

  it('freezes the bar while paused and drops it when pinned', () => {
    const l = hoverAlert(addAlert([], 1, 'mic', 'denied', 0), 1, true, 2000, false)
    const paused = renderToStaticMarkup(<AlertToast a={l[0]} now={9999} pinned={false} onDismiss={noop} onHover={noop} />)
    expect(paused).toContain('scaleX(0.75)') // 6 of 8 s left
    const lock = addAlert([], 2, 'interlock', 'amp FAULT', 0)
    const pinned = renderToStaticMarkup(<AlertToast a={{ ...lock[0], expiresAt: null }} now={0} pinned onDismiss={noop} onHover={noop} />)
    expect(pinned).toContain('role="alert"')
    expect(pinned).toContain('stays until the interlock clears')
    expect(pinned).not.toContain('hermes-alert-ttl')
  })
})

describe('alert log', () => {
  it('lists the newest event first with UTC time and count', () => {
    let log = logAlert([], 1, 'swr', 'SWR 3.1', Date.UTC(2026, 11, 6, 13, 1, 2))
    log = logAlert(log, 2, 'swr', 'SWR 3.1', Date.UTC(2026, 11, 6, 13, 1, 9))
    log = logAlert(log, 3, 'mic', 'denied', Date.UTC(2026, 11, 6, 13, 2, 0))
    const html = renderToStaticMarkup(<AlertLogList log={log} />)
    expect(html.indexOf('Mikrofon')).toBeLessThan(html.indexOf('SWR 3.1'))
    expect(html).toContain('13:01:09Z')
    expect(html).toContain('×2')
    expect(renderToStaticMarkup(<AlertLogList log={[]} />)).toContain('No events')
  })
})

describe('panafall diagnostics', () => {
  const base: PanafallFps = { draw: 30, data: 30, gapMs: 20, janks: 0, drawMs: 1.2, timer: 0, focused: true, pacer: null }
  it('flags a second with stalls and explains it', () => {
    expect(stuttered(base)).toBe(false)
    const bad = { ...base, gapMs: 180, janks: 3, timer: 4, focused: false, pacer: { intervalMs: 33.3, jitterMs: 21, target: 2, depth: 3, underruns: 1 } }
    expect(stuttered(bad)).toBe(true)
    const t = fpsDetails(bad)
    expect(t).toContain('gaps > 50 ms: 3')
    expect(t).toContain('Backup timer: 4')
    expect(t).toContain('target 2, queued 3, jitter 21 ms')
    expect(t).toContain('Window in the background')
  })
})
