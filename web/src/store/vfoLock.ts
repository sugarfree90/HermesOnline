// SPDX-License-Identifier: GPL-2.0-or-later
// VFO lock (a per-browser preference, see displayStore.vfoLock): every
// control that retunes VFO A or B asks tuneBlocked() first. RIT / XIT, mode
// and filters stay free, and CAT (WSJT-X) is not affected.

import { useDisplay } from './displayStore.ts'
import { useRadio } from './radioStore.ts'

export const LOCK_TEXT = 'VFO locked: unlock it with the padlock by the VFO'

/** The reminder repeats at most this often while e.g. the wheel keeps turning. */
const REMIND_MS = 3000
let lastReminder = Number.NEGATIVE_INFINITY

/** True when the VFO lock is on (and reminds the operator why nothing moved). */
export function tuneBlocked(now = Date.now()): boolean {
  if (!useDisplay.getState().vfoLock) return false
  if (now - lastReminder >= REMIND_MS) {
    lastReminder = now
    useRadio.getState().pushAlert('lock', LOCK_TEXT, now)
  }
  return true
}
