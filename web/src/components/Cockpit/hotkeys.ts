// SPDX-License-Identifier: GPL-2.0-or-later
// Keyboard shortcuts as a pure decision function (tested without a DOM)
// plus the React hook that binds it to window.

import { useEffect } from 'react'

export interface KeyLike {
  key: string
  code?: string
  repeat?: boolean
  ctrlKey?: boolean
  altKey?: boolean
  metaKey?: boolean
  shiftKey?: boolean
  /** Element that has focus (keyboard input fields block the shortcuts). */
  target?: { tagName?: string; isContentEditable?: boolean; type?: string } | null
}

export type HotkeyAction =
  | { kind: 'ptt'; on: boolean }
  | { kind: 'ptt-toggle' }
  | { kind: 'tx-off' }
  | { kind: 'mute-toggle' }
  | { kind: 'vfo-step'; dir: 1 | -1 }
  | { kind: 'filter'; index: number }

const TEXT_INPUTS = new Set(['text', 'search', 'password', 'number', 'email', 'url', 'tel'])

/** True when the key goes to a text field rather than to the radio. */
export function isTyping(t: KeyLike['target']): boolean {
  if (!t) return false
  if (t.isContentEditable) return true
  const tag = (t.tagName ?? '').toUpperCase()
  if (tag === 'TEXTAREA' || tag === 'SELECT') return true
  if (tag === 'INPUT') return TEXT_INPUTS.has((t.type ?? 'text').toLowerCase())
  return false
}

/**
 * Maps a key event to a radio action. Escape always works (emergency TX
 * off), even inside a text field. Space is PTT (hold or toggle).
 */
export function hotkeyAction(e: KeyLike, phase: 'down' | 'up', pttMode: 'hold' | 'toggle'): HotkeyAction | null {
  if (e.key === 'Escape') return phase === 'down' ? { kind: 'tx-off' } : null
  if (isTyping(e.target) || e.ctrlKey || e.altKey || e.metaKey) return null
  const space = e.code === 'Space' || e.key === ' '
  if (space) {
    if (pttMode === 'toggle') return phase === 'down' && !e.repeat ? { kind: 'ptt-toggle' } : null
    if (e.repeat) return null
    return { kind: 'ptt', on: phase === 'down' }
  }
  if (phase !== 'down') return null
  if (e.key === 'm' || e.key === 'M') return e.repeat ? null : { kind: 'mute-toggle' }
  if (e.key === 'ArrowUp') return { kind: 'vfo-step', dir: 1 }
  if (e.key === 'ArrowDown') return { kind: 'vfo-step', dir: -1 }
  if (/^[1-6]$/.test(e.key) && !e.repeat) return { kind: 'filter', index: Number(e.key) - 1 }
  return null
}

/** Binds hotkeyAction to window keydown / keyup; releases PTT when the window loses focus. */
export function useHotkeys(pttMode: 'hold' | 'toggle', run: (a: HotkeyAction) => void): void {
  useEffect(() => {
    const handle = (phase: 'down' | 'up') => (ev: KeyboardEvent) => {
      const a = hotkeyAction(
        { key: ev.key, code: ev.code, repeat: ev.repeat, ctrlKey: ev.ctrlKey, altKey: ev.altKey, metaKey: ev.metaKey, shiftKey: ev.shiftKey, target: ev.target as HTMLElement | null },
        phase,
        pttMode,
      )
      if (!a) return
      ev.preventDefault()
      run(a)
    }
    const down = handle('down')
    const up = handle('up')
    // a held space must never leave the transmitter keyed when focus moves away
    const blur = () => {
      if (pttMode === 'hold') run({ kind: 'ptt', on: false })
    }
    window.addEventListener('keydown', down)
    window.addEventListener('keyup', up)
    window.addEventListener('blur', blur)
    return () => {
      window.removeEventListener('keydown', down)
      window.removeEventListener('keyup', up)
      window.removeEventListener('blur', blur)
    }
  }, [pttMode, run])
}
