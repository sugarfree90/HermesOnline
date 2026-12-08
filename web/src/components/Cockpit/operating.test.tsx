// SPDX-License-Identifier: GPL-2.0-or-later
// CWX panel, RIT / XIT, VFO lock, band stacking and the TX passband (UI side).
import { describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import type { ServerState, TxSettings } from '../../api/types.ts'
import { micLiveEnabled, peakDb, setMicLiveEnabled, useMicMeter } from '../../net/micLevel.ts'
import { migrateDisplayPrefs, useDisplay } from '../../store/displayStore.ts'
import { useRadio } from '../../store/radioStore.ts'
import { LOCK_TEXT, tuneBlocked } from '../../store/vfoLock.ts'
import { avgLabel } from '../Panafall/PanafallToolbar.tsx'
import CwxPanel, { prepareCw } from './CwxPanel.tsx'
import AmpTelemetryPanel from './AmpTelemetryPanel.tsx'
import IOBoardConfigSection from './IOBoardConfigSection.tsx'
import IOBoardSection from './IOBoardSection.tsx'
import MeterStrip from './MeterStrip.tsx'
import PureSignalSection from './PureSignalSection.tsx'
import TopBar, { OffsetControl } from './TopBar.tsx'
import { TxFilterRow } from './TxAudioPanel.tsx'
import TxKeys, { PTT_HOLD_MS, pttHeld } from './TxKeys.tsx'
import { DEFAULT_CW_MACROS, OLD_DEFAULT_CW_TEXTS, clampWpm, cwTextError, expandCwMacro } from './cw.ts'
import {
  bandStackTitle,
  clampOffset,
  filterPresets,
  formatDuration,
  formatOffset,
  micBarFrac,
  micHistoryShown,
  micHistorySource,
  micZone,
  pushHistory,
  radioPowerAction,
  radioStatus,
  sleepMinutes,
  sleepSeconds,
  txFilterError,
  txFilterPresets,
  txTimeoutText,
} from './logic.ts'

/** The <button ...>...</button> of a data-testid in rendered markup. */
function button(html: string, testId: string): string {
  return html.split('<button').find((b) => b.includes(`data-testid="${testId}"`)) ?? ''
}

/**
 * Sets store fields for a render. renderToStaticMarkup reads zustand stores
 * through getServerSnapshot, which is the store's initial state (zustand 5),
 * so the test writes both the live and the initial state.
 */
function seed<T extends object>(store: { setState: (p: Partial<T>) => void; getInitialState: () => T }, p: Partial<T>): void {
  store.setState(p)
  Object.assign(store.getInitialState(), p)
}

describe('CWX text', () => {
  it('expands the calls in macros', () => {
    expect(expandCwMacro('CQ DE {MY} {my} K', { my: 'sp5abc', call: '' })).toBe('CQ DE SP5ABC SP5ABC K')
    expect(expandCwMacro('{CALL} 5NN', { my: 'x', call: ' dl1xyz ' })).toBe('DL1XYZ 5NN')
    expect(() => expandCwMacro('{CALL} 5NN', { my: 'SP5ABC', call: '' })).toThrow(/other station/)
    expect(() => expandCwMacro('DE {MY}', { my: '', call: '' })).toThrow(/your call/)
  })

  it('accepts exactly what the keyer can send', () => {
    expect(cwTextError('cq test 599 <ar> <SK> ?/.,=+-')).toBeNull()
    expect(cwTextError('café')).toMatch(/“É”/)
    expect(cwTextError('AB <SK')).toMatch(/Unclosed/)
    expect(cwTextError('<>')).toMatch(/Unclosed/)
    expect(cwTextError('<S#>')).toMatch(/“#”/)
    expect(cwTextError('   ')).toMatch(/Nothing to send/)
    expect(cwTextError('E'.repeat(256))).toBeNull()
    expect(cwTextError('E'.repeat(257))).toMatch(/256/)
  })

  it('prepares a macro for the air and bounds the speed', () => {
    expect(prepareCw('  tu   73 de {MY} <sk> ', 'sp5abc', '')).toEqual({ text: 'TU 73 DE SP5ABC <SK>' })
    expect(prepareCw(DEFAULT_CW_MACROS[1].text, 'SP5ABC', '')).toEqual({ error: expect.stringMatching(/other station/) })
    expect(prepareCw('QRL? ñ', 'SP5ABC', '')).toEqual({ error: expect.stringMatching(/“Ñ”/) })
    expect([clampWpm(3), clampWpm(80), clampWpm(Number.NaN), clampWpm(22.4)]).toEqual([5, 50, 20, 22])
  })

  it('replaces never-edited old default macros, keeps edited ones', () => {
    const old = OLD_DEFAULT_CW_TEXTS.map((text, i) => ({ label: `old ${i}`, text }))
    expect(migrateDisplayPrefs({ cwMacros: old, cwWpm: 18 }, 2)).toEqual({ cwMacros: DEFAULT_CW_MACROS, cwWpm: 18 })
    const edited = [...old.slice(0, -1), { label: 'AGN', text: 'AGN? PSE AGN?' }]
    expect(migrateDisplayPrefs({ cwMacros: edited }, 2)).toEqual({ cwMacros: edited })
    expect(migrateDisplayPrefs({ cwMacros: old }, 3)).toEqual({ cwMacros: old })
  })
})

describe('CWX panel', () => {
  it('shows macros, the reason sending is blocked and a message on the air', () => {
    seed(useDisplay, { cwMacros: DEFAULT_CW_MACROS, cwMyCall: 'SP5ABC', cwWpm: 24 })
    seed(useRadio, { interlock: '', mox: false, tune: false, cwxActive: false, txMine: false, txHz: 7_020_000, bandplan: { region: 1, block_tx_outside: true } })
    let html = renderToStaticMarkup(<CwxPanel />)
    expect(html).toContain('ready')
    expect(html).toContain('SP5ABC')
    expect(html).toContain('data-testid="cw-macro-5"')
    expect(button(html, 'cw-stop')).toContain('disabled=""')

    seed(useRadio, { txHz: 7_250_000 }) // outside the IARU R1 40 m band
    expect(renderToStaticMarkup(<CwxPanel />)).toContain('blocked')
    seed(useRadio, { txHz: 7_020_000, mox: true, tune: true, txMine: true }) // TUNE in progress
    expect(renderToStaticMarkup(<CwxPanel />)).toContain('blocked')

    seed(useRadio, { tune: false, cwxActive: true, server: { cwx: { active: true, wpm: 24 } } as unknown as ServerState })
    html = renderToStaticMarkup(<CwxPanel />)
    expect(html).toContain('SENDING 24 WPM')
    expect(button(html, 'cw-stop')).not.toContain('disabled=""')
    seed(useRadio, { mox: false, txMine: false, cwxActive: false, server: null })
  })
})

describe('RIT / XIT', () => {
  it('formats and bounds an offset', () => {
    expect([formatOffset(150), formatOffset(-60), formatOffset(0)]).toEqual(['+150', '−60', '0'])
    expect([clampOffset(12000), clampOffset(-10000.4), clampOffset(Number.NaN), clampOffset(12.6)]).toEqual([9999, -9999, 0, 13])
  })

  it('shows each offset with its switch', () => {
    seed(useRadio, { ritOn: true, ritHz: -500, xitOn: false, xitHz: 300 })
    const rit = renderToStaticMarkup(<OffsetControl kind="rit" />)
    expect(rit).toContain('−500 Hz')
    expect(rit).toContain('text-sky-300')
    const xit = renderToStaticMarkup(<OffsetControl kind="xit" />)
    expect(xit).toContain('+300 Hz')
    expect(xit).toContain('text-slate-500') // switched off: the offset is kept but grey
    seed(useRadio, { ritOn: false, ritHz: 0, xitHz: 0 })
  })
})

describe('VFO lock and band stacking', () => {
  const stack = {
    cur: 2,
    entries: [
      { hz: 7_010_000, mode: 'CWU', low: 0, high: 0 },
      { hz: 7_074_000, mode: 'DIGU', low: 0, high: 0 },
      { hz: 7_150_000, mode: 'LSB', low: -2850, high: -150 },
    ],
  }

  it('lists the registers of a band and what a click does', () => {
    expect(bandStackTitle('40m', stack, true)).toBe('40m: 7.010 CWU · 7.074 DIGU · ▸7.150 LSB\nclick again: next register')
    expect(bandStackTitle('40m', stack, false)).toContain('click: last position on this band')
    expect(bandStackTitle('20m', { cur: 0, entries: [{ hz: 14_210_500, mode: 'USB', low: 0, high: 0 }] }, true)).toBe('20m: ▸14.2105 USB\none register')
    expect(bandStackTitle('60m', undefined, false)).toBe('60m')
  })

  it('blocks retuning and reminds the operator at most every 3 s', () => {
    const t0 = Date.now() + 10_000_000
    seed(useRadio, { alerts: [], alertLog: [] })
    seed(useDisplay, { vfoLock: false })
    expect(tuneBlocked(t0)).toBe(false)
    seed(useDisplay, { vfoLock: true })
    expect(tuneBlocked(t0)).toBe(true)
    expect(tuneBlocked(t0 + 1000)).toBe(true)
    const alerts = () => useRadio.getState().alerts
    expect(alerts().map((a) => [a.kind, a.text, a.count, a.severity])).toEqual([['lock', LOCK_TEXT, 1, 'info']])
    tuneBlocked(t0 + 3000)
    expect(alerts()[0].count).toBe(2)
    seed(useDisplay, { vfoLock: false })
    seed(useRadio, { alerts: [], alertLog: [] })
  })

  it('greys out the dials and the band buttons while locked and marks the register in use', () => {
    seed(useRadio, { band: '40m', vfoA: 7_150_000, server: { band_stack: { '40m': stack } } as unknown as ServerState })
    seed(useDisplay, { vfoLock: true })
    let html = renderToStaticMarkup(<TopBar onSettings={() => {}} />)
    expect(html).toContain('data-locked="true"')
    const b40 = button(html, 'band-40m')
    expect(b40).toContain('disabled=""')
    expect(b40).toContain('3/3')
    expect(b40).toContain('▸7.150 LSB')
    expect(button(html, 'vfo-lock')).toContain('🔒')
    seed(useDisplay, { vfoLock: false })
    html = renderToStaticMarkup(<TopBar onSettings={() => {}} />)
    expect(html).not.toContain('data-locked')
    expect(button(html, 'band-40m')).not.toContain('disabled=""')
    expect(button(html, 'band-20m')).not.toContain('/3') // only the band in use shows its register
    seed(useRadio, { band: '', vfoA: 0, server: null })
  })
})

describe('TX passband', () => {
  it('offers presets per mode family and none in CW', () => {
    // the same widths as the RX presets, in audio Hz (not mirrored for LSB)
    expect(txFilterPresets('LSB').map((p) => p.label)).toEqual(filterPresets('USB').map((p) => p.label))
    expect(txFilterPresets('LSB')[2]).toMatchObject({ label: '2.8k', low: 100, high: 2900 })
    expect(txFilterPresets('DIGU')[3]).toMatchObject({ low: 100, high: 3100 })
    expect(txFilterPresets('USB').every((p) => txFilterError(p.low, p.high) === null)).toBe(true)
    expect(txFilterPresets('CWU')).toEqual([])
  })

  it('refuses what the server would refuse', () => {
    expect(txFilterError(150, 2850)).toBeNull()
    expect(txFilterError(-10, 2850)).toMatch(/0…5100/)
    expect(txFilterError(100, 5100)).toBeNull()
    expect(txFilterError(100, 5200)).toMatch(/0…5100/)
    expect(txFilterError(1000, 1200)).toMatch(/300 Hz/)
    expect(txFilterError(Number.NaN, 2000)).toMatch(/numbers/)
  })

  it('renders the row with the preset in use', () => {
    const t = { FilterLow: 100, FilterHigh: 2900 } as TxSettings
    const html = renderToStaticMarkup(<TxFilterRow t={t} mode="USB" />)
    expect(button(html, 'tx-filter-2.8k')).toContain('bg-sky-600')
    expect(button(html, 'tx-filter-2.4k')).not.toContain('bg-sky-600')
    expect(html).toContain('value="2900"')
    expect(renderToStaticMarkup(<TxFilterRow t={t} mode="CWU" />)).toBe('')
  })
})

describe('panadapter averaging choices', () => {
  it('labels the time constants', () => {
    expect([avgLabel(0), avgLabel(250), avgLabel(1000)]).toEqual(['off', '250 ms', '1 s'])
  })
})

describe('HL2 sleep mode', () => {
  const radio = (connected: boolean, stream: string) => ({ connected, sim: false, addr: '192.0.2.20:1024', firmware: '74.2', sample_rate: 192000, stream })

  it('names the stream state in the status bar', () => {
    expect(radioStatus(radio(true, 'running'))).toMatchObject({ label: 'Online', tone: 'ok' })
    expect(radioStatus(radio(true, 'running')).title).toContain('192 kHz')
    expect(radioStatus({ ...radio(true, 'running'), sim: true }).label).toBe('Sim')
    expect(radioStatus(radio(false, 'sleeping'))).toMatchObject({ label: 'asleep', tone: 'warn' })
    expect(radioStatus(radio(false, 'starting'))).toMatchObject({ label: 'connecting…', tone: 'warn' })
    expect(radioStatus(radio(false, 'stopped'))).toMatchObject({ label: 'offline', tone: 'bad' })
    expect(radioStatus(undefined).label).toBe('—')
    // the radio power switch
    expect(radioStatus({ ...radio(false, 'sleeping'), power: 'waiting', power_on_at_ms: 61_000 }, 19_500)).toMatchObject({ label: 'power on in 42 s', tone: 'warn' })
    expect(radioStatus({ ...radio(false, 'sleeping'), power: 'off' }).label).toBe('radio off')
    expect(radioStatus({ ...radio(false, 'starting'), power: 'on' }).label).toBe('booting…')
    expect(radioStatus({ ...radio(true, 'running'), power: 'on' }).label).toBe('Online')
  })

  it('shows the sleep time in minutes and stores seconds', () => {
    expect(sleepMinutes(undefined)).toBe(10)
    expect(sleepMinutes(0)).toBe(0)
    expect(sleepMinutes(900)).toBe(15)
    expect(sleepMinutes(90)).toBe(1.5)
    expect(sleepSeconds(undefined)).toBeUndefined() // the server default
    expect(sleepSeconds(0)).toBe(0) // never
    expect(sleepSeconds(15)).toBe(900)
    expect(sleepSeconds(-3)).toBe(0)
  })

  it('describes the TX timeout as the server applies it', () => {
    expect(formatDuration(90)).toBe('1 min 30 s')
    expect(formatDuration(3600)).toBe('1 h')
    expect(formatDuration(86400)).toBe('24 h')
    expect(formatDuration(0)).toBe('0 s')
    expect(txTimeoutText(undefined)).toBe('A transmission is cut off after 3 min (built-in).')
    expect(txTimeoutText({ tot_s: 0 })).toMatch(/3 min \(built-in\)/)
    expect(txTimeoutText({ tot_s: 5 })).toMatch(/3 min \(built-in\)/) // under 10 s: ignored by the server
    expect(txTimeoutText({ tot_s: 600 })).toBe('A transmission is cut off after 10 min.')
    expect(txTimeoutText({ tot_s: 2 * 3600 })).toBe('A transmission is cut off after 2 h.')
    expect(txTimeoutText({ tot_s: 600, tot_off: true })).toMatch(/^Off: a transmission has no time limit/)
  })

  it('signs out with a labelled door icon (⏻ is the radio power button)', () => {
    const html = renderToStaticMarkup(<TopBar onSettings={() => {}} onLogout={() => {}} />)
    expect(html).toMatch(/aria-label="Sign out" data-testid="sign-out"><svg/)
    expect(renderToStaticMarkup(<TopBar onSettings={() => {}} />)).not.toContain('sign-out')
  })

  it('shows the radio power button only with a power switch', () => {
    const radioWith = (power: Partial<ServerState['radio']>) => ({ ...radio(true, 'running'), ...power }) as ServerState['radio']
    seed(useRadio, { server: { radio: radio(true, 'running') } as unknown as ServerState })
    expect(renderToStaticMarkup(<TopBar onSettings={() => {}} />)).not.toContain('radio-power')
    seed(useRadio, { server: { radio: radioWith({ power: 'on' }) } as unknown as ServerState })
    const on = renderToStaticMarkup(<TopBar onSettings={() => {}} />)
    expect(on).toContain('data-testid="radio-power" data-state="on"')
    expect(on).toContain('⏻')

    expect(radioPowerAction(radioWith({ power: 'on' }))).toMatchObject({ on: false, confirm: true })
    expect(radioPowerAction(radioWith({ power: 'waiting', power_on_at_ms: 31_000 }), 20_500)).toMatchObject({ on: false, confirm: false, state: 'waiting' })
    expect(radioPowerAction(radioWith({ power: 'waiting', power_on_at_ms: 31_000 }), 20_500)?.title).toContain('11 s')
    expect(radioPowerAction(radioWith({ power: 'off', power_manual: true }))).toMatchObject({ on: true, confirm: false, title: expect.stringContaining('switched off here') })
    expect(radioPowerAction(radioWith({ power: 'off' }))?.title).toContain('nobody used')
    expect(radioPowerAction(radio(true, 'running'))).toBeNull()
    // the status bar tells a hand-switched radio from an idle one
    expect(radioStatus(radioWith({ connected: false, power: 'off', power_manual: true })).title).toContain('stays off until')
    expect(radioStatus(radioWith({ connected: false, power: 'off' })).title).toContain('Opening the page switches it on')
  })

  it('marks a waking radio in the status bar', () => {
    seed(useRadio, { server: { radio: radio(false, 'sleeping') } as unknown as ServerState })
    let html = renderToStaticMarkup(<TopBar onSettings={() => {}} />)
    expect(html).toContain('data-state="sleeping"')
    expect(html).toContain('HL2 asleep')
    expect(html).toContain('bg-amber-400')
    seed(useRadio, { server: { radio: radio(true, 'running') } as unknown as ServerState })
    html = renderToStaticMarkup(<TopBar onSettings={() => {}} />)
    expect(html).toContain('data-state="running"')
    expect(html).toContain('HL2 Online')
    seed(useRadio, { server: null })
  })
})

describe('MOX button', () => {
  it('latches on a click and talks while held, timed by the pointer events', () => {
    expect(PTT_HOLD_MS).toBe(400)
    expect(pttHeld(10_000, 10_120)).toBe(false) // a click: TX stays latched
    expect(pttHeld(10_000, 10_400)).toBe(false)
    expect(pttHeld(10_000, 10_401)).toBe(true) // held: release unkeys
    expect(pttHeld(0, 99_999)).toBe(false) // no press that keyed (e.g. the click that unkeyed)
  })

  it('maps a mic peak to a bar and a zone as the MIC meter does', () => {
    expect(micBarFrac(-40)).toBe(0)
    expect(micBarFrac(-400)).toBe(0) // silence
    expect(micBarFrac(Number.NaN)).toBe(0)
    expect(micBarFrac(-17.5)).toBeCloseTo(0.5)
    expect(micBarFrac(5)).toBe(1)
    expect(micBarFrac(12)).toBe(1)
    expect([-20, -6, -0.1, 0, 2.9, 3, 9].map(micZone)).toEqual(['low', 'aim', 'aim', 'hot', 'hot', 'clip', 'clip'])
  })

  it('keeps a bounded history', () => {
    const h: number[] = []
    for (let i = 0; i < 7; i++) pushHistory(h, i, 5)
    expect(h).toEqual([2, 3, 4, 5, 6])
  })

  it('draws it in MOX only while this browser talks (not TUNE, not CW)', () => {
    const voice = { mox: true, txMine: true, tune: false, cwxActive: false, mode: 'USB' }
    expect(micHistoryShown(voice)).toBe(true)
    expect(micHistoryShown({ ...voice, mode: 'DIGU' })).toBe(true)
    expect(micHistoryShown({ ...voice, mox: false })).toBe(false)
    expect(micHistoryShown({ ...voice, txMine: false })).toBe(false) // keyed by CAT / TCI
    expect(micHistoryShown({ ...voice, tune: true })).toBe(false)
    expect(micHistoryShown({ ...voice, cwxActive: true })).toBe(false)
    expect(micHistoryShown({ ...voice, mode: 'CWU' })).toBe(false)

    const mode0 = useRadio.getInitialState().mode
    const ptt = () => button(renderToStaticMarkup(<TxKeys outOfBand={false} region={1} />), 'ptt')
    seed(useRadio, { mox: true, txMine: true, tune: false, cwxActive: false, mode: 'USB' })
    const tx = ptt()
    expect(tx).toContain('data-testid="mox-mic-history"')
    expect(tx).toMatch(/aria-hidden="true" class="pointer-events-none absolute/)
    expect(tx).toContain('>TX</span>')
    seed(useRadio, { mode: 'CWL' })
    expect(ptt()).not.toContain('mox-mic-history')
    seed(useRadio, { mox: false, txMine: false, mode: mode0 })
    const rx = ptt()
    expect(rx).not.toContain('mox-mic-history')
    expect(rx).toContain('>MOX</span>')
  })

  it('reads the server MIC meter in voice TX, the live level in the browser otherwise', () => {
    expect(micHistorySource(true, 'off')).toBe('server')
    expect(micHistorySource(true, 'live')).toBe('server')
    expect(micHistorySource(false, 'live')).toBe('local')
    expect(micHistorySource(false, 'opening')).toBeNull()
    expect(micHistorySource(false, 'error')).toBeNull()
    expect(micHistorySource(false, 'off')).toBeNull()
    expect(peakDb([0, 0, 0])).toBe(-120)
    expect(peakDb([0.25, -1, 0.5])).toBe(0)
    expect(peakDb(new Float32Array([0.1, -0.05]))).toBeCloseTo(-20)
  })

  it('keeps the live mic level on unless turned off in this browser', () => {
    const kv = new Map<string, string>()
    vi.stubGlobal('localStorage', { getItem: (k: string) => kv.get(k) ?? null, setItem: (k: string, v: string) => kv.set(k, v) })
    try {
      expect(micLiveEnabled()).toBe(true)
      setMicLiveEnabled(false)
      expect(micLiveEnabled()).toBe(false)
      setMicLiveEnabled(true)
      expect(micLiveEnabled()).toBe(true)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('shows the live level in RX and tells when there is no microphone', () => {
    const ptt = () => button(renderToStaticMarkup(<TxKeys outOfBand={false} region={1} />), 'ptt')
    seed(useRadio, { mox: false, txMine: false, tune: false, cwxActive: false })
    seed(useMicMeter, { status: 'live', error: '' })
    const live = ptt()
    expect(live).toContain('data-testid="mox-mic-history"')
    expect(live).toContain('>MOX</span>')
    expect(live).not.toContain('mox-no-mic')
    seed(useMicMeter, { status: 'opening', error: '' })
    expect(ptt()).not.toContain('mox-mic-history')
    seed(useMicMeter, { status: 'error', error: 'Permission denied' })
    const none = ptt()
    expect(none).not.toContain('mox-mic-history')
    expect(none).toContain('data-testid="mox-no-mic"')
    expect(none).toContain('no microphone: Permission denied')
    seed(useMicMeter, { status: 'off', error: '' })
    const off = ptt()
    expect(off).not.toContain('mox-mic-history')
    expect(off).not.toContain('mox-no-mic')
  })
})

describe('HL2 IO dump, SWR foldback, Ext CAT and AmpView trigger', () => {
  it('renders Pico register dump and control toggle', () => {
    const regs = Array.from({ length: 36 }, (_, i) => i)
    regs[0] = 0x00
    regs[1] = 0x00
    regs[2] = 0x6c
    regs[3] = 0x56
    regs[4] = 0x60
    regs[9] = 211
    seed(useRadio, {
      server: {
        ioboard: { checked: true, present: true, control: true, fw: '2.11', inputs: 3, tuner: 0, fault: 0, rx_ant: 0, tx_ant: 0, atu: 'idle', registers: regs },
      } as unknown as ServerState,
    })
    const cfgHtml = renderToStaticMarkup(<IOBoardConfigSection ioboard={{ control: true }} onChangeIO={() => {}} />)
    expect(cfgHtml).toContain('data-testid="ioboard-control-toggle"')
    expect(cfgHtml).toContain('checked=""')
    expect(cfgHtml).toContain('data-testid="pico-reg-dump"')
    expect(cfgHtml).toContain('7.100000 MHz')
    const stripHtml = renderToStaticMarkup(<IOBoardSection />)
    expect(stripHtml).toContain('data-testid="ioboard-regs-compact"')
    seed(useRadio, { server: null })
  })

  it('shows FOLDBACK badge on SWR meter and ExtCAT panel on PA card', () => {
    seed(useRadio, {
      mox: true,
      tune: false,
      meters: { s_dbm: -90, s_units: 'S6', adc_clip: false, hl2_temp_c: 35, hl2_fwd_w: 3.1, hl2_rev_w: 0.7, hl2_swr: 2.81, swr_foldback: true, hl2_pa_a: 0.7, tx_mic_db: -20, tx_lvlr_db: 0, tx_cfc_db: 0, tx_comp_db: -20, tx_comp_gr_db: 0, tx_alc_db: 0, tx_out_db: 0, tx_fifo_ms: 12, mox: true },
      server: {
        ps: { Enabled: true, Auto: true, HWPeak: 0.233, TxDelayNs: 0, MoxDelayS: 0.2 },
        ext_cat: { enabled: true, connected: true, transport: 'tcp', address: '127.0.0.1:5000', trip_mask: 4, tuning: false, last_reply: 'ZZZA4;' },
      } as unknown as ServerState,
    })
    const meterHtml = renderToStaticMarkup(<MeterStrip />)
    expect(meterHtml).toContain('data-testid="swr-foldback"')
    expect(meterHtml).toContain('FOLDBACK')
    const ampHtml = renderToStaticMarkup(<AmpTelemetryPanel />)
    expect(ampHtml).toContain('data-testid="extcat-panel"')
    expect(ampHtml).toContain('TRIP 0x4')
    expect(ampHtml).toContain('TCP Online')
    const psHtml = renderToStaticMarkup(<PureSignalSection />)
    expect(psHtml).toContain('data-testid="ps-ampview"')
    seed(useRadio, { server: null, meters: null, mox: false })
  })
})
