// SPDX-License-Identifier: GPL-2.0-or-later
// Small shared controls for the cockpit.
import { useEffect, useRef, useState, type ReactNode } from 'react'

export function Card({ title, right, children, className = '' }: { title: string; right?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={`flex min-h-0 flex-col rounded-xl border border-slate-800 bg-slate-900/70 ${className}`}>
      <header className="flex items-center justify-between border-b border-slate-800 px-3 py-1.5">
        <h2 className="text-xs font-semibold uppercase tracking-wider text-slate-400">{title}</h2>
        {right}
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto p-3">{children}</div>
    </section>
  )
}

export function Pill({
  on,
  onClick,
  children,
  title,
  tone = 'sky',
  className = '',
  testId,
  disabled,
}: {
  on?: boolean
  onClick?: () => void
  children: ReactNode
  title?: string
  tone?: 'sky' | 'amber' | 'rose' | 'emerald'
  className?: string
  testId?: string
  disabled?: boolean
}) {
  const active = {
    sky: 'bg-sky-600 text-white border-sky-500',
    amber: 'bg-amber-500 text-slate-950 border-amber-400',
    rose: 'bg-rose-600 text-white border-rose-500',
    emerald: 'bg-emerald-600 text-white border-emerald-500',
  }[tone]
  return (
    <button
      type="button"
      title={title}
      disabled={disabled}
      onClick={onClick}
      data-testid={testId}
      data-on={on ? 'true' : 'false'}
      className={`rounded-md border px-2 py-1 text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-40 ${on ? active : 'border-slate-700 bg-slate-800 text-slate-300 hover:bg-slate-700'} ${className}`}
    >
      {children}
    </button>
  )
}

export function Slider(p: {
  label: string
  value: number
  min: number
  max: number
  step?: number
  unit?: string
  digits?: number
  onChange: (v: number) => void
  right?: ReactNode
  testId?: string
}) {
  // While the user drags, show the local value; the server state takes
  // over again shortly after the last change (debounced commands).
  const [local, setLocal] = useState<number | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useEffect(() => () => {
    if (timer.current) clearTimeout(timer.current)
  }, [])
  const shown = local ?? p.value
  return (
    <div className="mb-2">
      <div className="mb-0.5 flex items-center justify-between text-xs">
        <span className="text-slate-400">{p.label}</span>
        <span className="flex items-center gap-2">
          <span className="font-mono tabular-nums text-slate-200" data-testid={p.testId ? `${p.testId}-value` : undefined}>
            {shown.toFixed(p.digits ?? 0)}
            {p.unit ?? ''}
          </span>
          {p.right}
        </span>
      </div>
      <input
        type="range"
        min={p.min}
        max={p.max}
        step={p.step ?? 1}
        value={shown}
        data-testid={p.testId}
        onChange={(e) => {
          const v = Number(e.target.value)
          setLocal(v)
          p.onChange(v)
          if (timer.current) clearTimeout(timer.current)
          timer.current = setTimeout(() => setLocal(null), 600)
        }}
        className="h-1.5 w-full cursor-pointer accent-sky-500"
      />
    </div>
  )
}

/** Numeric input that holds a local string draft while focused so clearing never snaps to 0. */
export function NumericInput({
  value,
  onCommit,
  min,
  max,
  step,
  placeholder,
  className = '',
  allowEmpty = false,
  testId,
}: {
  value: number | undefined | null
  onCommit: (v: number | undefined) => void
  min?: number
  max?: number
  step?: number
  placeholder?: string
  className?: string
  allowEmpty?: boolean
  testId?: string
}) {
  const [focused, setFocused] = useState(false)
  const [draft, setDraft] = useState('')
  const shown = focused ? draft : value == null || !Number.isFinite(value) ? '' : String(value)

  const commit = (raw: string) => {
    const trimmed = raw.trim()
    if (trimmed === '') {
      if (allowEmpty) onCommit(undefined)
      return
    }
    const n = Number(trimmed)
    if (!Number.isFinite(n)) return
    const clamped = min != null && n < min ? min : max != null && n > max ? max : n
    onCommit(clamped)
  }

  return (
    <input
      type="number"
      step={step}
      min={min}
      max={max}
      placeholder={placeholder}
      data-testid={testId}
      className={className}
      value={shown}
      onFocus={() => {
        setDraft(value == null || !Number.isFinite(value) ? '' : String(value))
        setFocused(true)
      }}
      onChange={(e) => {
        setDraft(e.target.value)
        const trimmed = e.target.value.trim()
        if (trimmed === '' && allowEmpty) {
          onCommit(undefined)
          return
        }
        const n = Number(trimmed)
        if (trimmed !== '' && trimmed !== '-' && Number.isFinite(n)) {
          onCommit(n)
        }
      }}
      onBlur={() => {
        commit(draft)
        setFocused(false)
      }}
      onKeyDown={(e) => {
        if (e.key === 'Enter') {
          commit(draft)
          setFocused(false)
          e.currentTarget.blur()
        } else if (e.key === 'Escape') {
          setFocused(false)
          e.currentTarget.blur()
        }
      }}
    />
  )
}

/** Horizontal level bar with a ref-tracked peak marker (GPU scaleX, zero layout thrash). */
export function LevelBar({
  label,
  value,
  min,
  max,
  warnAt,
  critAt,
  unit = ' dB',
  invert = false,
  testId,
}: {
  label: string
  value: number | null
  min: number
  max: number
  warnAt?: number
  critAt?: number
  unit?: string
  invert?: boolean
  testId?: string
}) {
  const peak = useRef<{ v: number; t: number }>({ v: min, t: 0 })
  const v = value == null || !Number.isFinite(value) ? min : Math.max(min, Math.min(max, value))
  const now = Date.now()
  if (v > peak.current.v || now - peak.current.t > 1500) {
    peak.current = { v, t: now }
  }
  const span = Math.max(1e-6, max - min)
  const norm = (x: number) => Math.max(0, Math.min(1, (x - min) / span))
  const level = critAt != null && v >= critAt ? 'bg-rose-500' : warnAt != null && v >= warnAt ? 'bg-amber-400' : 'bg-emerald-500'
  return (
    <div className="mb-1.5" data-testid={testId}>
      <div className="flex justify-between text-[11px] text-slate-400">
        <span>{label}</span>
        <span className="font-mono tabular-nums text-slate-300">
          {value == null || !Number.isFinite(value) || value <= -399 ? '—' : `${value.toFixed(1)}${unit}`}
        </span>
      </div>
      <div className="relative h-2 overflow-hidden rounded bg-slate-800">
        <div
          className={`h-full w-full ${level}`}
          style={{ transform: `scaleX(${norm(v)})`, transformOrigin: invert ? 'right center' : 'left center' }}
        />
        <div className="absolute inset-y-0 w-0.5 bg-white/80" style={{ left: `${norm(peak.current.v) * 100}%` }} />
      </div>
    </div>
  )
}

export function Collapsible({ title, children, testId }: { title: string; children: ReactNode; testId?: string }) {
  const [open, setOpen] = useState(false)
  return (
    <div className="mt-2 rounded-lg border border-slate-800">
      <button type="button" onClick={() => setOpen(!open)} data-testid={testId} className="flex w-full items-center justify-between px-2 py-1.5 text-xs text-slate-300 hover:bg-slate-800/60">
        <span>{title}</span>
        <span className="text-slate-500">{open ? '▾' : '▸'}</span>
      </button>
      {open && <div className="border-t border-slate-800 p-2">{children}</div>}
    </div>
  )
}

/** Vertical band sliders (EQ / CFC). */
export function BandSliders({ labels, values, min, max, onChange }: { labels: string[]; values: number[]; min: number; max: number; onChange: (i: number, v: number) => void }) {
  return (
    <div className="flex items-end justify-between gap-1">
      {labels.map((l, i) => (
        <label key={l} className="flex flex-col items-center gap-1 text-[10px] text-slate-400">
          <span className="font-mono tabular-nums text-slate-300">{values[i] ?? 0}</span>
          <input
            type="range"
            min={min}
            max={max}
            step={1}
            value={values[i] ?? 0}
            onChange={(e) => onChange(i, Number(e.target.value))}
            className="h-20 w-4 cursor-pointer accent-sky-500 [writing-mode:vertical-lr] [direction:rtl]"
          />
          <span>{l}</span>
        </label>
      ))}
    </div>
  )
}
