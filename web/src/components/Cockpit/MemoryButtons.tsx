// SPDX-License-Identifier: GPL-2.0-or-later
// Three quick memories after the band buttons: a click recalls the frequency,
// mode and passband; the floppy saves the current one (overwriting asks for
// a second click). Kept by the server (state.json), the same in every browser.
import { useEffect, useRef, useState } from 'react'
import { sendCommand } from '../../net/session.ts'
import { useDisplay } from '../../store/displayStore.ts'
import { useRadio } from '../../store/radioStore.ts'
import { tuneBlocked } from '../../store/vfoLock.ts'
import { memoryLabel } from './logic.ts'

const SLOTS = [0, 1, 2]
const CONFIRM_MS = 4000

function Memory({ slot }: { slot: number }) {
  const m = useRadio((s) => s.server?.memories?.[slot])
  const lock = useDisplay((s) => s.vfoLock)
  const tx = useRadio((s) => s.mox || s.tune)
  const [confirm, setConfirm] = useState(false)
  const box = useRef<HTMLSpanElement>(null)
  const empty = !m || !m.hz

  useEffect(() => {
    if (!confirm) return
    const t = setTimeout(() => setConfirm(false), CONFIRM_MS)
    const away = (e: PointerEvent) => {
      if (!box.current?.contains(e.target as Node)) setConfirm(false)
    }
    document.addEventListener('pointerdown', away)
    return () => {
      clearTimeout(t)
      document.removeEventListener('pointerdown', away)
    }
  }, [confirm])

  const save = () => {
    if (empty || confirm) {
      sendCommand('save_memory', { slot })
      setConfirm(false)
    } else {
      setConfirm(true)
    }
  }

  return (
    <span ref={box} className="relative flex" data-testid={`memory-${slot + 1}`}>
      <button
        type="button"
        disabled={empty || lock || tx}
        onClick={() => {
          if (!tuneBlocked()) sendCommand('recall_memory', { slot })
        }}
        title={empty ? `Memory ${slot + 1} is empty: save the current frequency with the floppy` : `Memory ${slot + 1}: ${memoryLabel(m.hz)} MHz ${m.mode}`}
        className="min-w-[64px] rounded-l-md border border-slate-700 bg-slate-800 px-2 py-0.5 font-mono text-xs text-slate-200 hover:bg-slate-700 disabled:cursor-not-allowed disabled:text-slate-500 disabled:hover:bg-slate-800"
        data-testid={`memory-${slot + 1}-recall`}
      >
        {empty ? `M${slot + 1} —` : memoryLabel(m.hz)}
      </button>
      <button
        type="button"
        onClick={save}
        title={empty ? `Save the current frequency in memory ${slot + 1}` : `Overwrite memory ${slot + 1} with the current frequency (click twice)`}
        className={`rounded-r-md border border-l-0 px-1 text-xs ${confirm ? 'border-amber-400 bg-amber-500 text-slate-950' : 'border-slate-700 bg-slate-800 text-slate-400 hover:bg-slate-700 hover:text-slate-200'}`}
        data-testid={`memory-${slot + 1}-save`}
      >
        💾
      </button>
      {confirm && (
        <span className="absolute left-0 top-full z-30 mt-1 whitespace-nowrap rounded-md border border-amber-500/70 bg-slate-900 px-2 py-1 text-[11px] text-amber-200 shadow-xl" data-testid={`memory-${slot + 1}-confirm`}>
          Click again to overwrite the preset
        </span>
      )}
    </span>
  )
}

export default function MemoryButtons() {
  return (
    <div className="flex gap-1" data-testid="memories">
      {SLOTS.map((i) => (
        <Memory key={i} slot={i} />
      ))}
    </div>
  )
}
