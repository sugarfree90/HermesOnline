// SPDX-License-Identifier: GPL-2.0-or-later
// Who operates from this browser: call sign, computer name and a short
// description, asked once at first start. Kept in this browser's
// localStorage and sent only to the station's own server (with /ws/control),
// so other operators of the same station see who holds the session.

import { create } from 'zustand'

export interface OperatorIdentity {
  call: string
  name: string
  desc: string
}

/** Another operator of the station, as the server reports it. */
export interface OperatorInfo {
  client_id: string
  call?: string
  name?: string
  desc?: string
  ip?: string
  since_ms?: number
}

const KEY = 'hermes.operator'

export const IDENTITY_LIMITS = { call: 16, name: 40, desc: 120 } as const

/** Trims and limits the fields (the server does the same). */
export function cleanIdentity(i: Partial<OperatorIdentity>): OperatorIdentity {
  const t = (s: unknown, n: number) => (typeof s === 'string' ? s.replace(/[\u0000-\u001f\u007f]/g, '').trim().slice(0, n) : '')
  return { call: t(i.call, IDENTITY_LIMITS.call).toUpperCase(), name: t(i.name, IDENTITY_LIMITS.name), desc: t(i.desc, IDENTITY_LIMITS.desc) }
}

function load(): { id: OperatorIdentity | null; asked: boolean } {
  try {
    const raw = globalThis.localStorage?.getItem(KEY)
    if (!raw) return { id: null, asked: false }
    const v = JSON.parse(raw) as Partial<OperatorIdentity> & { skipped?: boolean }
    const id = cleanIdentity(v)
    return { id: id.call || id.name || id.desc ? id : null, asked: true }
  } catch {
    return { id: null, asked: false }
  }
}

/** "SP5ABC · Shack PC" (or what there is of it). */
export function operatorLabel(o: { call?: string; name?: string } | null | undefined): string {
  return [o?.call, o?.name].filter(Boolean).join(' · ') || 'another operator'
}

interface OperatorStore {
  identity: OperatorIdentity | null
  /** The first-start question was answered (or skipped) in this browser. */
  asked: boolean
  /** The identity dialog is open (first start, or edited from the top bar). */
  editing: boolean
  save: (i: Partial<OperatorIdentity>) => void
  skip: () => void
  setEditing: (on: boolean) => void
}

const initial = load()

export const useOperator = create<OperatorStore>((set) => ({
  identity: initial.id,
  asked: initial.asked,
  editing: false,
  save: (i) => {
    const id = cleanIdentity(i)
    globalThis.localStorage?.setItem(KEY, JSON.stringify(id))
    set({ identity: id.call || id.name || id.desc ? id : null, asked: true, editing: false })
  },
  skip: () => {
    if (!globalThis.localStorage?.getItem(KEY)) globalThis.localStorage?.setItem(KEY, JSON.stringify({ call: '', name: '', desc: '', skipped: true }))
    set({ asked: true, editing: false })
  },
  setEditing: (editing) => set({ editing }),
}))
