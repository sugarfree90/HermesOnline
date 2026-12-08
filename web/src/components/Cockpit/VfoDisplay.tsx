// SPDX-License-Identifier: GPL-2.0-or-later
// Interactive frequency readout: click the upper / lower half of a digit
// or scroll over it to step that decade; double click to type a frequency.
import { useEffect, useRef, useState } from 'react'
import { VFO_PLACES, digitClickDir, parseFreqInput, stepDigit, vfoDigits } from './logic.ts'

export default function VfoDisplay({ hz, onChange, size = 'lg', label, active, testId, locked = false }: {
  hz: number
  onChange: (hz: number) => void
  size?: 'lg' | 'sm'
  label?: string
  active?: boolean
  testId?: string
  /** VFO lock: digits do not step (onChange still runs so the caller can remind). */
  locked?: boolean
}) {
  const ref = useRef<HTMLDivElement>(null)
  const hzRef = useRef(hz)
  hzRef.current = hz
  const [edit, setEdit] = useState<string | null>(null)
  const digits = vfoDigits(hz)
  const firstSig = digits.findIndex((d) => d !== 0)

  // non-passive wheel so the page does not scroll
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const onWheel = (e: WheelEvent) => {
      const t = (e.target as HTMLElement).closest('[data-place]') as HTMLElement | null
      if (!t) return
      e.preventDefault()
      const place = Number(t.dataset.place)
      onChange(stepDigit(hzRef.current, place, e.deltaY < 0 ? 1 : -1))
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
  }, [onChange])

  const big = size === 'lg'
  if (edit != null) {
    return (
      <form
        onSubmit={(e) => {
          e.preventDefault()
          const v = parseFreqInput(edit)
          if (v != null) onChange(v)
          setEdit(null)
        }}
      >
        <input
          autoFocus
          value={edit}
          onChange={(e) => setEdit(e.target.value)}
          onBlur={() => setEdit(null)}
          onKeyDown={(e) => e.key === 'Escape' && setEdit(null)}
          placeholder="14.074 / 7100k"
          className={`${big ? 'w-72 text-3xl' : 'w-40 text-lg'} rounded bg-slate-950 px-2 font-mono text-slate-100 outline outline-sky-600`}
        />
      </form>
    )
  }
  return (
    <div className="flex items-baseline gap-2">
      {label && (
        <span className={`text-xs font-semibold ${active ? 'text-amber-300' : 'text-slate-500'}`}>
          {label}
          {locked && <span title="VFO locked"> 🔒</span>}
        </span>
      )}
      <div
        ref={ref}
        data-testid={testId}
        data-hz={Math.round(hz)}
        data-locked={locked ? 'true' : undefined}
        onDoubleClick={() => (locked ? onChange(hz) : setEdit((hz / 1e6).toFixed(6)))}
        title={locked ? 'VFO locked (padlock next to VFO B)' : 'click upper / lower half or scroll on a digit · double click to type'}
        className={`flex select-none font-mono tabular-nums ${big ? 'text-4xl leading-none' : 'text-xl leading-none'} ${active ? 'text-slate-50' : 'text-slate-400'} ${locked ? 'opacity-80' : ''}`}
      >
        {digits.map((d, i) => {
          const place = VFO_PLACES[i]
          const lead = i < firstSig && place > 1_000_000
          return (
            <span key={place} className="flex">
              {(place === 100_000 || place === 100) && <span className="px-px text-slate-500">.</span>}
              <span
                data-place={place}
                onClick={(e) => {
                  const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
                  onChange(stepDigit(hz, place, digitClickDir(e.clientY - r.top, r.height)))
                }}
                className={`${locked ? 'cursor-not-allowed' : 'cursor-ns-resize hover:bg-sky-500/20'} rounded px-[1px] ${lead ? 'text-slate-700' : ''} ${place < 1000 ? (big ? 'text-3xl' : 'text-lg') : ''}`}
              >
                {d}
              </span>
            </span>
          )
        })}
      </div>
    </div>
  )
}
