// SPDX-License-Identifier: GPL-2.0-or-later
// The radio power button in the status bar, shown only when config.json sets
// up the power switch (MQTT relay; the server then reports radio.power).
// Switching off asks for a second click and keeps the radio off, also for
// other operators, until it is switched on here. Switching on waits for the
// relay's minimum off time. The server refuses to switch off while the
// station transmits.
import { useEffect, useRef, useState } from 'react'
import { sendCommand } from '../../net/session.ts'
import { useRadio } from '../../store/radioStore.ts'
import { radioPowerAction } from './logic.ts'
import { useSecondTick } from './SessionUi.tsx'

const CONFIRM_MS = 4000

const COLOR = {
  on: 'text-emerald-400 hover:bg-slate-800',
  waiting: 'animate-pulse text-amber-400 hover:bg-slate-800',
  off: 'text-rose-400 hover:bg-slate-800',
}

export default function RadioPowerButton() {
  const radio = useRadio((s) => s.server?.radio)
  const tx = useRadio((s) => s.mox || s.tune)
  const now = useSecondTick(radio?.power === 'waiting')
  const [confirm, setConfirm] = useState(false)
  const box = useRef<HTMLSpanElement>(null)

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

  const action = radioPowerAction(radio, now)
  if (!action) return null
  const offWhileTx = !action.on && tx
  const click = () => {
    if (action.confirm && !confirm) {
      setConfirm(true)
      return
    }
    setConfirm(false)
    sendCommand('set_radio_power', { on: action.on })
  }

  return (
    <span ref={box} className="relative flex">
      <button
        type="button"
        onClick={click}
        disabled={offWhileTx}
        className={`flex h-8 w-8 items-center justify-center rounded-md font-sans text-[18px] leading-none disabled:cursor-not-allowed disabled:opacity-40 ${confirm ? 'bg-rose-600 text-white' : COLOR[action.state]}`}
        title={offWhileTx ? 'Unkey before switching the radio off' : action.title}
        aria-label="Radio power"
        data-testid="radio-power"
        data-state={action.state}
      >
        ⏻
      </button>
      {confirm && (
        <span
          className="absolute right-0 top-full z-30 mt-1 whitespace-nowrap rounded-md border border-rose-500/70 bg-slate-900 px-2 py-1 font-sans text-[11px] text-rose-200 shadow-xl"
          data-testid="radio-power-confirm"
        >
          Click again to switch the radio off
        </span>
      )}
    </span>
  )
}
