// SPDX-License-Identifier: GPL-2.0-or-later
// HL2 IO board control toggle (replaces manual ioboard.control in config.json)
// and live continuous Pico I2C (0x1D) register dump for diagnostics.

import { sendCommand } from '../../net/session.ts'
import { useRadio } from '../../store/radioStore.ts'

const REG_LABELS: Record<number, string> = {
  0: 'Freq B4 (MSB)',
  1: 'Freq B3',
  2: 'Freq B2',
  3: 'Freq B1',
  4: 'Freq B0 (LSB)',
  6: 'Inputs (reg 6)',
  7: 'Tuner / ATU (reg 7)',
  8: 'Fault (reg 8)',
  9: 'Firmware (reg 9)',
  11: 'RF inputs (reg 11)',
  31: 'Ant TX|RX (reg 31)',
  32: 'Mode TX/RX (reg 32)',
}

function decodeFreqHz(regs: number[]): number {
  let hz = 0
  for (let i = 0; i < 5; i++) {
    hz = hz * 256 + (regs[i] ?? 0)
  }
  return hz
}

export default function IOBoardConfigSection({
  ioboard,
  onChangeIO,
}: {
  ioboard?: { control?: boolean; atu_auto?: boolean }
  onChangeIO?: (next: { control?: boolean; atu_auto?: boolean }) => void
}) {
  const io = useRadio((s) => s.server?.ioboard)
  const regs = io?.registers ?? []
  const enabled = Boolean(ioboard?.control)
  const atuAuto = ioboard?.atu_auto ?? Boolean(io?.atu_auto)

  return (
    <section className="rounded-xl border border-slate-800 bg-slate-950/60 p-3 space-y-2.5" data-testid="ioboard-config-section">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="text-xs font-semibold uppercase tracking-wide text-slate-300">HL2 IO Board (N2ADR Pico · 0x1D)</h3>
          <p className="text-[11px] text-slate-400">
            Control of the external relay / ATU board and a live view of its I2C registers.
          </p>
        </div>
        <div className="flex items-center gap-2 text-[11px]">
          {io?.checked ? (
            io.present ? (
              <span className="rounded bg-emerald-950/80 px-2 py-0.5 font-mono text-emerald-300">
                FW {io.fw || '?'} detected · {io.control ? 'Control ON' : 'Read-only'}
              </span>
            ) : (
              <span className="rounded bg-slate-800 px-2 py-0.5 font-mono text-slate-400">No IO board</span>
            )
          ) : (
            <span className="rounded bg-slate-800 px-2 py-0.5 font-mono text-slate-500">Detecting…</span>
          )}
        </div>
      </div>

      {onChangeIO && (
        <label className="flex cursor-pointer items-start gap-2 rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 py-2">
          <input
            type="checkbox"
            checked={enabled}
            onChange={(e) => onChangeIO({ ...(ioboard ?? {}), control: e.target.checked })}
            data-testid="ioboard-control-toggle"
            className="mt-0.5"
          />
          <span>
            <span className="block font-medium text-slate-200">Control the IO board (<code>ioboard.control</code>)</span>
            <span className="block text-[11px] text-slate-400">
              Writes the VFO frequency, mode, RX / TX antennas and RF input, and runs the ATU, without editing <code>config.json</code> by hand. Click “Save &amp; Apply” after a change.
            </span>
          </span>
        </label>
      )}

      {onChangeIO && (
        <label className="flex cursor-pointer items-start gap-2 rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 py-2">
          <input
            type="checkbox"
            checked={atuAuto}
            onChange={(e) => {
              const next = e.target.checked
              onChangeIO({ ...(ioboard ?? {}), atu_auto: next })
              sendCommand('set_ioboard', { atu_auto: next })
            }}
            data-testid="ioboard-atu-auto-toggle"
            className="mt-0.5"
          />
          <span>
            <span className="block font-medium text-slate-200">ATU Auto (with the TUNE button)</span>
            <span className="block text-[11px] text-slate-400">
              When on, the main <b>TUNE</b> button starts an ATU tuning cycle on the HL2 IO board and drops the carrier once tuned.
            </span>
          </span>
        </label>
      )}

      <div className="rounded-lg border border-slate-800 bg-slate-900/50 p-2">
        <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2 text-[11px]">
          <span className="font-semibold text-slate-300">Live Pico I2C Register Dump (reg 0x00–0x23)</span>
          {regs.length >= 5 && (
            <span className="font-mono text-slate-400">
              Reg[0..4]: {(decodeFreqHz(regs) / 1e6).toFixed(6)} MHz · In: 0x{(io?.inputs ?? 0).toString(16).padStart(2, '0')} · Tuner: 0x{(io?.tuner ?? 0).toString(16).padStart(2, '0')} · Fault: 0x{(io?.fault ?? 0).toString(16).padStart(2, '0')}
            </span>
          )}
        </div>
        {regs.length === 0 ? (
          <p className="text-[11px] text-slate-500">
            {io?.present ? 'Waiting for the first I2C register frame from the Pico…' : 'No register reading (IO board missing or disconnected).'}
          </p>
        ) : (
          <div className="grid grid-cols-3 gap-1 sm:grid-cols-4 md:grid-cols-6" data-testid="pico-reg-dump">
            {regs.map((val, idx) => {
              const label = REG_LABELS[idx]
              const highlight = label ? 'border-sky-800/70 bg-slate-950/90' : 'border-slate-800/70 bg-slate-950/40'
              return (
                <div
                  key={idx}
                  title={label ?? `Register ${idx} (0x${idx.toString(16).padStart(2, '0')})`}
                  className={`flex items-center justify-between rounded border px-1.5 py-0.5 font-mono text-[10px] ${highlight}`}
                >
                  <span className="text-slate-400">
                    {idx.toString().padStart(2, '0')}
                    <span className="text-slate-600">/{idx.toString(16).padStart(2, '0')}</span>
                  </span>
                  <span className={val !== 0 ? 'font-semibold text-emerald-300' : 'text-slate-500'}>
                    0x{val.toString(16).padStart(2, '0').toUpperCase()}
                  </span>
                </div>
              )
            })}
          </div>
        )}
      </div>
    </section>
  )
}
