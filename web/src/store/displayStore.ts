// SPDX-License-Identifier: GPL-2.0-or-later
// Local (per-browser) display preferences for the panafall; persisted in
// localStorage. Nothing here is sent to the radio.

import { create } from 'zustand'
import { persist } from 'zustand/middleware'
import type { PaletteName } from '../components/Panafall/palettes.ts'
import { DEFAULT_CW_MACROS, OLD_DEFAULT_CW_TEXTS, type CwMacro } from '../components/Cockpit/cw.ts'

export interface DisplayPrefs {
  palette: PaletteName
  /** Waterfall Auto-AGC (follows the noise floor). */
  wfAuto: boolean
  wfOffsetDb: number
  wfRangeDb: number
  /** Manual waterfall thresholds (wfAuto off). */
  wfLowDb: number
  wfHighDb: number
  /** Panadapter dBm scale. */
  panLowDb: number
  panHighDb: number
  /** Panadapter share of the panafall height (0.1..0.9). */
  splitFrac: number
  stepHz: number
  snap: boolean
  peakHold: boolean
  peakHoldMs: number
  peakDecayDbS: number
  showNoiseFloor: boolean
  /** Space bar: hold to talk, or press to toggle. */
  pttMode: 'hold' | 'toggle'
  /** VFO lock: the dials, the panafall, the band buttons and the arrow keys do not retune. */
  vfoLock: boolean
  /** Waterfall speed: one row per N spectrum frames (1 = every frame). */
  wfSpeed: number
  /** How the N frames of one waterfall row are combined. */
  wfAvg: 'peak' | 'mean'
  /** Panadapter trace averaging time constant (ms, 0 = off). */
  panAvgMs: number
  /** Waterfall / panadapter width unit in toolbar: zoom factor ("x") or kHz ("khz"). */
  spanMode: 'x' | 'khz'
  /** CWX keyer. */
  cwWpm: number
  cwMyCall: string
  cwHisCall: string
  cwMacros: CwMacro[]
  /** Dock column widths (fr): Receive, Transmit, widget panel. */
  dockFr: [number, number, number]
  /** Dock height in px (0 = the default share of the window). */
  dockHeightPx: number
  /** The widget panel runs the full height, beside the panafall. */
  ampTall: boolean
  set: (p: Partial<Omit<DisplayPrefs, 'set'>>) => void
}

/** Waterfall speeds offered (frames per row). */
export const WF_SPEEDS = [1, 2, 3, 4, 6, 8] as const
/** Panadapter averaging time constants offered (ms). */
export const PAN_AVG_MS = [0, 100, 250, 500, 1000] as const

export const DEFAULT_SPLIT = 0.4
/** Default dock column widths (Receive, Transmit, widget panel). */
export const DEFAULT_DOCK_FR: [number, number, number] = [1.5, 1, 0.9]

export const useDisplay = create<DisplayPrefs>()(
  persist(
    (set) => ({
      palette: 'Enhanced',
      wfAuto: true,
      wfOffsetDb: 6,
      wfRangeDb: 60,
      wfLowDb: -125,
      wfHighDb: -55,
      panLowDb: -140,
      panHighDb: -20,
      splitFrac: DEFAULT_SPLIT,
      stepHz: 100,
      snap: true,
      peakHold: true,
      peakHoldMs: 1000,
      peakDecayDbS: 20,
      showNoiseFloor: true,
      pttMode: 'hold',
      vfoLock: false,
      wfSpeed: 1,
      wfAvg: 'peak',
      panAvgMs: 0,
      spanMode: 'x',
      cwWpm: 22,
      cwMyCall: '',
      cwHisCall: '',
      cwMacros: DEFAULT_CW_MACROS,
      dockFr: DEFAULT_DOCK_FR,
      dockHeightPx: 0,
      ampTall: false,
      set: (p) => set(p),
    }),
    {
      name: 'hermes.display',
      version: 3,
      migrate: migrateDisplayPrefs,
    },
  ),
)

/** Upgrades display preferences stored by an older version of the page. */
export function migrateDisplayPrefs(persisted: unknown, version: number): Partial<DisplayPrefs> {
  let p = (persisted ?? {}) as Partial<DisplayPrefs>
  // v3: the CW console's quick replies replace the old defaults if never edited
  if (version < 3 && JSON.stringify(p.cwMacros?.map((m) => m.text)) === JSON.stringify(OLD_DEFAULT_CW_TEXTS)) p = { ...p, cwMacros: DEFAULT_CW_MACROS }
  if (version < 2 && typeof p.panLowDb === 'number' && p.panLowDb <= -160 && (p.panHighDb ?? -45) <= -40) {
    return { ...p, panLowDb: -140, panHighDb: -20, wfLowDb: -125, wfHighDb: -55 }
  }
  return p
}
