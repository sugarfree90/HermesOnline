// SPDX-License-Identifier: GPL-2.0-or-later
// Zustand store managing the editable Amplifier & ATU panel configuration,
// synchronized with /api/config ("amp_panel" section in config.json).

import { create } from 'zustand'
import { useDisplay } from './displayStore.ts'
import {
  defaultAmpPanelConfig,
  normalizeAmpPanelConfig,
  type AmpPanelConfig,
} from '../components/Cockpit/ampPanelModel.ts'

/** fullscreen: an overlay; the full-height dock column is displayStore.ampTall. */
export type PanelExpandMode = 'normal' | 'fullscreen'

interface PanelConfigStore {
  panel: AmpPanelConfig
  loaded: boolean
  saving: boolean
  dirty: boolean
  editMode: boolean
  expand: PanelExpandMode
  error: string | null
  load: () => Promise<void>
  setPanel: (next: AmpPanelConfig, markDirty?: boolean) => void
  setEditMode: (on: boolean) => void
  cycleExpand: () => void
  setExpand: (m: PanelExpandMode) => void
  save: (override?: AmpPanelConfig) => Promise<boolean>
  resetDefault: () => void
}

export const usePanelConfig = create<PanelConfigStore>((set, get) => ({
  panel: defaultAmpPanelConfig(),
  loaded: false,
  saving: false,
  dirty: false,
  editMode: false,
  expand: 'normal',
  error: null,

  load: async () => {
    try {
      const r = await fetch('/api/config', { credentials: 'same-origin' })
      if (!r.ok) return
      const cfg = (await r.json()) as { amp_panel?: Partial<AmpPanelConfig> }
      set({ panel: normalizeAmpPanelConfig(cfg?.amp_panel), loaded: true, dirty: false, error: null })
    } catch {
      set({ loaded: true })
    }
  },

  setPanel: (next, markDirty = true) => {
    set({ panel: normalizeAmpPanelConfig(next), dirty: markDirty })
  },

  setEditMode: (on) => set({ editMode: on }),

  cycleExpand: () => {
    // dock → full height beside the panafall → fullscreen overlay → dock
    const d = useDisplay.getState()
    if (get().expand === 'fullscreen') {
      set({ expand: 'normal' })
      d.set({ ampTall: false })
    } else if (!d.ampTall) d.set({ ampTall: true })
    else set({ expand: 'fullscreen' })
  },

  setExpand: (m) => set({ expand: m }),

  save: async (override) => {
    const target = normalizeAmpPanelConfig(override ?? get().panel)
    set({ saving: true, error: null, panel: target })
    try {
      const getRes = await fetch('/api/config', { credentials: 'same-origin' })
      const base = getRes.ok ? ((await getRes.json()) as Record<string, unknown>) : {}
      const body = { ...base, amp_panel: target }
      const putRes = await fetch('/api/config', {
        method: 'PUT',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body, null, 2),
      })
      if (!putRes.ok) {
        set({ saving: false, error: `HTTP ${putRes.status}` })
        return false
      }
      set({ saving: false, dirty: false, error: null })
      return true
    } catch (e) {
      set({ saving: false, error: (e as Error).message })
      return false
    }
  },

  resetDefault: () => {
    set({ panel: defaultAmpPanelConfig(), dirty: true })
  },
}))
