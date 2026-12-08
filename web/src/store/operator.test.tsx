// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { controlUrl } from '../net/ControlClient.ts'
import { KnockPopup, SessionOverlay } from '../components/Cockpit/SessionUi.tsx'
import { cleanIdentity, operatorLabel } from './operatorStore.ts'
import { createRadioStore, useRadio } from './radioStore.ts'

/** Zustand 5 server rendering reads getInitialState: set both. */
function seed(p: Partial<ReturnType<typeof useRadio.getState>>): void {
  useRadio.setState(p)
  Object.assign(useRadio.getInitialState(), p)
}

const loc = { protocol: 'https:', host: 'radio.local:8091' } as Location
const owner = { client_id: 'a', call: 'SP5ABC', name: 'Shack PC', desc: 'main', ip: '192.0.2.5', since_ms: Date.now() - 600_000 }

describe('operator identity', () => {
  it('goes with /ws/control', () => {
    expect(controlUrl('id1', loc, false, { call: 'SP5ABC', name: 'Shack PC', desc: '' })).toBe('wss://radio.local:8091/ws/control?client=id1&call=SP5ABC&name=Shack%20PC')
    expect(controlUrl('id1', loc, true, null)).toBe('wss://radio.local:8091/ws/control?client=id1&takeover=1')
  })

  it('is trimmed, limited and upper-cased', () => {
    expect(cleanIdentity({ call: ' sp5abc\n', name: 'x'.repeat(60), desc: 'ok' })).toEqual({ call: 'SP5ABC', name: 'x'.repeat(40), desc: 'ok' })
    expect(operatorLabel({ call: 'SP5ABC', name: 'Shack PC' })).toBe('SP5ABC · Shack PC')
    expect(operatorLabel(null)).toBe('another operator')
  })
})

describe('session hand-over in the store', () => {
  it('keeps who holds the session, who knocks and who took it', () => {
    const s = createRadioStore('me')
    s.getState().handleMessage({ type: 'session_busy', error: 'The session is in use by SP5ABC', data: { owner, declined: true } })
    expect(s.getState().sessionStatus).toBe('busy')
    expect(s.getState().sessionOwner?.call).toBe('SP5ABC')
    expect(s.getState().sessionDeclined).toBe(true)

    s.getState().handleMessage({ type: 'hello', client_id: 'me' })
    expect(s.getState().sessionOwner).toBeNull()
    s.getState().handleMessage({ type: 'session_knock', data: { client_id: 'b', call: 'SQ5XYZ' } })
    s.getState().handleMessage({ type: 'session_knock', data: { client_id: 'b', call: 'SQ5XYZ', name: 'Laptop' } })
    expect(s.getState().knocks.map((k) => k.op.name)).toEqual(['Laptop']) // a repeat refreshes, not duplicates
    s.getState().dropKnock('b')
    expect(s.getState().knocks).toEqual([])

    s.getState().handleMessage({ type: 'kicked', error: 'The session was taken over by SP9CCC', data: { client_id: 'c', call: 'SP9CCC' } })
    expect(s.getState().sessionStatus).toBe('kicked')
    expect(s.getState().sessionTakenBy?.call).toBe('SP9CCC')
  })

  it('shows the owner to the knocker and the knocker to the owner', () => {
    seed({ sessionStatus: 'busy', sessionOwner: owner, sessionDeclined: false, sessionHandingTo: null, sessionReason: '' })
    const busy = renderToStaticMarkup(<SessionOverlay />)
    expect(busy).toContain('SP5ABC')
    expect(busy).toContain('Shack PC')
    expect(busy).toContain('192.0.2.5')
    expect(busy).toContain('has been asked to hand it over')
    expect(busy).toContain('Take over now')

    seed({ sessionStatus: 'active', knocks: [{ op: { client_id: 'b', call: 'SQ5XYZ', name: 'Laptop', ip: '192.0.2.9' }, at: Date.now() }] })
    const pop = renderToStaticMarkup(<KnockPopup />)
    expect(pop).toContain('SQ5XYZ')
    expect(pop).toContain('Hand over')
    expect(pop).toContain('Keep it')
    // an old knock (the knocker went away) is not shown
    seed({ knocks: [{ op: { client_id: 'b' }, at: Date.now() - 60_000 }] })
    expect(renderToStaticMarkup(<KnockPopup />)).toBe('')
    seed({ sessionStatus: 'connecting', knocks: [], sessionOwner: null })
  })
})
