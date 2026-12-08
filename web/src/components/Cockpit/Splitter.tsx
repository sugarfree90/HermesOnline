// SPDX-License-Identifier: GPL-2.0-or-later
// A drag handle between two panes: reports the pointer movement while it is
// dragged; double click resets.
import { useRef } from 'react'

export default function Splitter({
  dir,
  onDrag,
  onReset,
  className = '',
  title,
  testId,
}: {
  /** col: a vertical bar between columns (drags left / right); row: a horizontal bar (drags up / down). */
  dir: 'col' | 'row'
  onDrag: (delta: number) => void
  onReset?: () => void
  className?: string
  title?: string
  testId?: string
}) {
  const last = useRef<number | null>(null)
  const pos = (e: React.PointerEvent) => (dir === 'col' ? e.clientX : e.clientY)
  return (
    <div
      role="separator"
      aria-orientation={dir === 'col' ? 'vertical' : 'horizontal'}
      title={title ?? 'drag to resize · double click: default'}
      data-testid={testId}
      onPointerDown={(e) => {
        e.preventDefault()
        e.currentTarget.setPointerCapture(e.pointerId)
        last.current = pos(e)
      }}
      onPointerMove={(e) => {
        if (last.current == null) return
        const p = pos(e)
        const d = p - last.current
        if (d !== 0) {
          last.current = p
          onDrag(d)
        }
      }}
      onPointerUp={(e) => {
        last.current = null
        if (e.currentTarget.hasPointerCapture(e.pointerId)) e.currentTarget.releasePointerCapture(e.pointerId)
      }}
      onPointerCancel={() => (last.current = null)}
      onDoubleClick={onReset}
      className={`group flex shrink-0 touch-none select-none items-center justify-center ${
        dir === 'col' ? 'w-1.5 cursor-col-resize' : 'h-1.5 cursor-row-resize'
      } ${className}`}
    >
      <span className={`rounded-full bg-slate-700 transition-colors group-hover:bg-sky-500 ${dir === 'col' ? 'h-10 w-0.5' : 'h-0.5 w-10'}`} />
    </div>
  )
}
