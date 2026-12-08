// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { ALERT_TTL_MS, MAX_LOG, MAX_ON_SCREEN, addAlert, alertSeverity, expireAlerts, hoverAlert, logAlert, utcTime, type AlertLogEntry, type UiAlert } from './alerts.ts'
import { createRadioStore } from './radioStore.ts'

describe('alert severity', () => {
  it('maps kinds to info / warning / critical', () => {
    expect(alertSeverity('swr')).toBe('crit')
    expect(alertSeverity('temperature')).toBe('crit')
    expect(alertSeverity('interlock')).toBe('crit')
    expect(alertSeverity('bandplan')).toBe('info')
    expect(alertSeverity('cmd')).toBe('info')
    expect(alertSeverity('deadman')).toBe('warn')
    expect(alertSeverity('mic')).toBe('warn')
    expect(alertSeverity('something-new')).toBe('warn')
  })
})

describe('alert toasts', () => {
  it('expire after the time of their severity', () => {
    let l: UiAlert[] = addAlert([], 1, 'bandplan', 'TX blocked', 1000)
    l = addAlert(l, 2, 'swr', 'SWR 3.1', 1000)
    expect(expireAlerts(l, 1000 + ALERT_TTL_MS.info - 1, false)).toBe(l) // unchanged: same array
    l = expireAlerts(l, 1000 + ALERT_TTL_MS.info, false)
    expect(l.map((a) => a.kind)).toEqual(['swr'])
    expect(expireAlerts(l, 1000 + ALERT_TTL_MS.crit, false)).toEqual([])
  })

  it('fold repeats into a count, restart the time and come to the front', () => {
    let l = addAlert([], 1, 'bandplan', 'TX blocked', 0)
    l = addAlert(l, 2, 'mic', 'denied', 100)
    l = addAlert(l, 3, 'bandplan', 'TX blocked', 4000)
    l = addAlert(l, 4, 'bandplan', 'TX blocked', 4500)
    expect(l).toHaveLength(2)
    expect(l[1]).toMatchObject({ id: 1, kind: 'bandplan', count: 3, at: 4500, expiresAt: 4500 + ALERT_TTL_MS.info })
    expect(l[0].kind).toBe('mic')
  })

  it('keep at most MAX_ON_SCREEN', () => {
    let l: UiAlert[] = []
    for (let i = 0; i < MAX_ON_SCREEN + 3; i++) l = addAlert(l, i + 1, 'cmd', `failed ${i}`, i)
    expect(l).toHaveLength(MAX_ON_SCREEN)
    expect(l[l.length - 1].text).toBe(`failed ${MAX_ON_SCREEN + 2}`)
  })

  it('pause under the pointer and resume with the time that was left', () => {
    let l = addAlert([], 7, 'mic', 'denied', 0) // warn: 8 s
    l = hoverAlert(l, 7, true, 3000, false)
    expect(l[0]).toMatchObject({ hover: true, expiresAt: null, leftMs: 5000 })
    expect(expireAlerts(l, 60_000, false)).toBe(l) // paused: never expires
    l = hoverAlert(l, 7, false, 60_000, false)
    expect(l[0]).toMatchObject({ hover: false, expiresAt: 65_000 })
    expect(expireAlerts(l, 64_999, false)).toHaveLength(1)
    expect(expireAlerts(l, 65_000, false)).toHaveLength(0)
  })

  it('hold the interlock alert while the interlock is latched', () => {
    let l = addAlert([], 1, 'interlock', 'amp FAULT', 0)
    l = expireAlerts(l, 10, true)
    expect(l[0].expiresAt).toBeNull()
    l = expireAlerts(l, 10 * ALERT_TTL_MS.crit, true)
    expect(l).toHaveLength(1)
    // released: the full critical time starts now
    l = expireAlerts(l, 200_000, false)
    expect(l[0].expiresAt).toBe(200_000 + ALERT_TTL_MS.crit)
    expect(expireAlerts(l, 200_000 + ALERT_TTL_MS.crit, false)).toHaveLength(0)
  })
})

describe('alert log', () => {
  it('folds a repeat of the newest entry and keeps the last MAX_LOG', () => {
    let log: AlertLogEntry[] = logAlert([], 1, 'swr', 'SWR 3.1', 0)
    log = logAlert(log, 2, 'swr', 'SWR 3.1', 10)
    log = logAlert(log, 3, 'mic', 'denied', 20)
    log = logAlert(log, 4, 'swr', 'SWR 3.1', 30) // not consecutive: a new entry
    expect(log.map((e) => [e.kind, e.count])).toEqual([
      ['swr', 2],
      ['mic', 1],
      ['swr', 1],
    ])
    for (let i = 0; i < MAX_LOG + 5; i++) log = logAlert(log, 10 + i, 'cmd', `c${i}`, 100 + i)
    expect(log).toHaveLength(MAX_LOG)
    expect(log[log.length - 1].text).toBe(`c${MAX_LOG + 4}`)
  })

  it('formats times in UTC', () => {
    expect(utcTime(Date.UTC(2026, 11, 6, 9, 5, 7))).toBe('09:05:07Z')
  })
})

describe('radio store alerts', () => {
  it('logs every alert, counts unread and expires toasts', () => {
    const st = createRadioStore('me')
    st.getState().pushAlert('bandplan', 'TX blocked', 1000)
    st.getState().pushAlert('bandplan', 'TX blocked', 1500)
    st.getState().handleMessage({ type: 'alert', data: { Kind: 'swr', Reason: 'SWR 3.2 above 2.5' } })
    let s = st.getState()
    expect(s.alerts.map((a) => [a.kind, a.count])).toEqual([
      ['bandplan', 2],
      ['swr', 1],
    ])
    expect(s.alertLog).toHaveLength(2)
    expect(s.alertUnread).toBe(3)
    s.markAlertsRead()
    expect(st.getState().alertUnread).toBe(0)
    st.getState().expireAlerts(1500 + ALERT_TTL_MS.info)
    expect(st.getState().alerts.map((a) => a.kind)).toEqual(['swr'])
    st.getState().clearAlertLog()
    s = st.getState()
    expect(s.alertLog).toHaveLength(0)
    expect(s.alerts).toHaveLength(1) // the toast is independent of the log
  })

  it('pins the interlock toast while the server reports the interlock', () => {
    const st = createRadioStore('me')
    st.setState({ interlock: 'amp: SWR alarm' })
    st.getState().pushAlert('interlock', 'amp: SWR alarm', 0)
    st.getState().expireAlerts(1_000_000)
    expect(st.getState().alerts).toHaveLength(1)
    st.setState({ interlock: '' })
    st.getState().expireAlerts(2_000_000)
    expect(st.getState().alerts[0].expiresAt).toBe(2_000_000 + ALERT_TTL_MS.crit)
  })
})
