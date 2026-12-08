// SPDX-License-Identifier: GPL-2.0-or-later
// Text read by the server's CW decoder (cw_text events), for the CW console.
import { create } from 'zustand'

/** Characters of decoded text kept on screen. */
export const CW_DECODE_KEEP = 4000

export interface CwDecodeState {
  text: string
  wpm: number
  snrDb: number
  at: number // last text (ms)
  append: (text: string, wpm: number, snrDb: number, now?: number) => void
  clear: () => void
}

/** Appends decoded text, keeping the newest CW_DECODE_KEEP characters. */
export function appendDecoded(cur: string, add: string, keep = CW_DECODE_KEEP): string {
  const s = cur + add
  return s.length > keep ? s.slice(s.length - keep) : s
}

export const useCwDecode = create<CwDecodeState>()((set) => ({
  text: '',
  wpm: 0,
  snrDb: 0,
  at: 0,
  append: (text, wpm, snrDb, now = Date.now()) => set((s) => ({ text: appendDecoded(s.text, text), wpm, snrDb, at: now })),
  clear: () => set({ text: '' }),
}))
