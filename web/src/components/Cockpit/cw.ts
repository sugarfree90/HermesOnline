// SPDX-License-Identifier: GPL-2.0-or-later
// CWX (text sent as Morse by the HL2 keyer): macros, placeholder expansion
// and the character check done before anything is sent. The character set
// mirrors server/internal/station/cwx.go (MorseElements).

export interface CwMacro {
  label: string
  text: string
}

/** Default quick replies (F1–F8 in the CW console); {MY} is the operator's
 *  call, {CALL} the station worked (the call field of the console). */
export const DEFAULT_CW_MACROS: CwMacro[] = [
  { label: 'CQ', text: 'CQ CQ DE {MY} {MY} K' },
  { label: 'Answer', text: '{CALL} DE {MY} {MY} K' },
  { label: 'Report', text: '{CALL} DE {MY} UR 599 599 BK' },
  { label: '5NN', text: '{CALL} 5NN TU' },
  { label: 'TU 73', text: '{CALL} TU 73 DE {MY} <SK>' },
  { label: 'QRZ?', text: 'QRZ? DE {MY} K' },
  { label: 'AGN', text: 'AGN? AGN?' },
  { label: 'Call?', text: '{CALL}?' },
]

/** The macro texts of the defaults before the CW console: stored macros
 *  with exactly these texts were never edited and get the new defaults. */
export const OLD_DEFAULT_CW_TEXTS = ['CQ CQ DE {MY} {MY} K', '{CALL} DE {MY} {MY} K', '{CALL} 5NN 5NN TU', 'TU 73 DE {MY} <SK>', 'QRZ? DE {MY} K', 'AGN? AGN?']

export const CW_MIN_WPM = 5
export const CW_MAX_WPM = 50
/** Characters per message (server cwxMaxChars; a prosign counts as one). */
export const CW_MAX_CHARS = 256

const MORSE_CHARS = new Set('ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.,?/=+-\'():@"')

/** Replaces {MY} and {CALL} (upper case); throws when a needed call is empty. */
export function expandCwMacro(text: string, calls: { my: string; call: string }): string {
  return text.replace(/\{(MY|CALL)\}/gi, (_, k: string) => {
    const v = (k.toUpperCase() === 'MY' ? calls.my : calls.call).trim().toUpperCase()
    if (!v) throw new Error(k.toUpperCase() === 'MY' ? 'Enter your call sign first (My call)' : "Enter the other station's call first")
    return v
  })
}

/** Why the text cannot be sent as Morse (null when it can). */
export function cwTextError(text: string): string | null {
  const t = text.toUpperCase()
  let chars = 0
  for (let i = 0; i < t.length; i++) {
    const c = t[i]
    if (c === ' ' || c === '\n' || c === '\t') continue
    if (c === '<') {
      const end = t.indexOf('>', i)
      if (end < i + 2) return 'Unclosed prosign <..>'
      for (const p of t.slice(i + 1, end)) {
        if (!MORSE_CHARS.has(p)) return `“${p}” has no Morse code`
      }
      i = end
    } else if (!MORSE_CHARS.has(c)) {
      return `“${c}” has no Morse code`
    }
    chars++
  }
  if (chars === 0) return 'Nothing to send'
  if (chars > CW_MAX_CHARS) return `At most ${CW_MAX_CHARS} characters per message`
  return null
}

export function clampWpm(wpm: number): number {
  return Math.round(Math.min(CW_MAX_WPM, Math.max(CW_MIN_WPM, Number.isFinite(wpm) ? wpm : 20)))
}
