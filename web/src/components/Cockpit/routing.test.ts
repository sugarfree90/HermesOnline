// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { speakerChannel, speakerSides, toggleSpeaker } from './logic.ts'
import { clampTunePct, wheelTunePct } from './TxKeys.tsx'
import { firstRunConfig } from './FirstRunSetup.tsx'
import { ANT_BANDS, defaultAntLabel, isPortBlocked } from './AntennaModal.tsx'

describe('speaker routing', () => {
  it('follows Out, else Pan in stereo, else both', () => {
    expect(speakerSides('L', 0.5, true)).toEqual({ l: true, r: false })
    expect(speakerSides('R', 0.5, false)).toEqual({ l: false, r: true })
    expect(speakerSides('LR', 0, true)).toEqual({ l: true, r: true })
    expect(speakerSides('', 0, true)).toEqual({ l: true, r: false })
    expect(speakerSides(undefined, 1, true)).toEqual({ l: false, r: true })
    expect(speakerSides('', 0.5, true)).toEqual({ l: true, r: true })
    expect(speakerSides('', 0, false)).toEqual({ l: true, r: true })
  })
  it('toggles one side and never leaves both off', () => {
    expect(toggleSpeaker({ l: true, r: true }, 'l')).toBe('R')
    expect(toggleSpeaker({ l: true, r: false }, 'r')).toBe('LR')
    expect(toggleSpeaker({ l: true, r: false }, 'l')).toBe('L')
    expect(toggleSpeaker({ l: false, r: true }, 'r')).toBe('R')
  })
  it('resolves explicit L / LR / R speaker channel', () => {
    expect(speakerChannel('L', 0.5, true)).toBe('L')
    expect(speakerChannel('R', 0, false)).toBe('R')
    expect(speakerChannel('LR', 0, true)).toBe('LR')
    expect(speakerChannel('', 0, true)).toBe('L')
    expect(speakerChannel('', 1, true)).toBe('R')
    expect(speakerChannel('', 0, false)).toBe('LR')
  })
})

describe('tune power', () => {
  it('clamps and follows the wheel', () => {
    expect([clampTunePct(0), clampTunePct(150), clampTunePct(33.6)]).toEqual([1, 100, 34])
    expect(wheelTunePct(50, -100, false)).toBe(51)
    expect(wheelTunePct(50, 100, true)).toBe(45)
    expect(wheelTunePct(100, -100, true)).toBe(100)
  })
})

describe('first-run setup', () => {
  it('marks the setup done and applies the answer', () => {
    const cfg = { amp: { enabled: true }, hl2: { oc_enabled: true, n2adr: true, pa_enabled: false } }
    expect(firstRunConfig(cfg, false, true, true)).toEqual({ ...cfg, setup_done: true })
    expect(firstRunConfig(cfg, true, true, true).hl2).toEqual({ oc_enabled: false, n2adr: true, pa_enabled: true })
    // no N2ADR: a custom OC matrix stays, otherwise the board is off
    expect(firstRunConfig(cfg, true, false, false).hl2).toEqual({ oc_enabled: true, n2adr: true, pa_enabled: false })
    expect(firstRunConfig({}, true, false, true)).toEqual({ setup_done: true, hl2: { n2adr: false, pa_enabled: true } })
  })
})

describe('HL2 antenna helpers', () => {
  it('formats port labels and enforces TX blocks', () => {
    expect(defaultAntLabel(0)).toBe('ANT 1')
    expect(defaultAntLabel(1, ['Dipole', 'Loop'])).toBe('Loop')
    expect(isPortBlocked([1, 3], 1)).toBe(true)
    expect(isPortBlocked([1, 3], 0)).toBe(false)
    expect(ANT_BANDS).toContain('40m')
    expect(ANT_BANDS).toContain('gen')
  })
})
