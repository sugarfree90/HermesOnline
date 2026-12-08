// SPDX-License-Identifier: GPL-2.0-or-later
// HL2 IO board (T10C): detection / status always; antennas and ATU tune only
// with config.json ioboard.control (the server refuses otherwise).
import { sendCommand } from '../../net/session.ts'
import { useRadio } from '../../store/radioStore.ts'
import { Pill } from './ui.tsx'

const ANTS = [0, 1, 2, 3]

export default function IOBoardSection({ onOpenAntennas }: { onOpenAntennas?: () => void }) {
  const io = useRadio((s) => s.server?.ioboard)
  const keyed = useRadio((s) => s.mox || s.tune)
  if (!io?.checked) return null
  if (!io.present) {
    return (
      <div className="mt-2 flex items-center gap-2 text-[11px] text-slate-500" data-testid="ioboard">
        <span>HL2 IO board: not found{io.error ? ` (${io.error})` : ''}</span>
        {onOpenAntennas && (
          <Pill onClick={onOpenAntennas} className="ml-auto" testId="ioboard-ant-window">
            Antennas…
          </Pill>
        )}
      </div>
    )
  }
  const tuning = io.atu === 'tuning'
  return (
    <div className="mt-2 rounded border border-slate-800 p-2 text-xs" data-testid="ioboard">
      <div className="mb-1 flex items-center gap-2">
        <span className="font-semibold text-slate-300">HL2 IO board</span>
        <span className="font-mono text-slate-500">fw {io.fw}</span>
        <span className="font-mono text-slate-500" title="input pins">in 0x{io.inputs.toString(16).padStart(2, '0')}</span>
        {io.fault !== 0 && <span className="font-mono text-rose-400">fault 0x{io.fault.toString(16)}</span>}
        {onOpenAntennas && (
          <Pill onClick={onOpenAntennas} className="ml-auto" testId="ioboard-ant-window">
            Antennas…
          </Pill>
        )}
        {!io.control && <span className={onOpenAntennas ? 'text-slate-500' : 'ml-auto text-slate-500'} title="Turn control on in Settings → HL2 / IO (ioboard.control)">read-only</span>}
      </div>
      {io.control && (
        <div className="flex flex-wrap items-center gap-1">
          <span className="text-slate-400">RX ant</span>
          {ANTS.map((a) => (
            <Pill key={`rx${a}`} on={io.rx_ant === a} onClick={() => sendCommand('set_ioboard', { rx_ant: a, tx_ant: io.tx_ant })} testId={`io-rx-${a}`}>
              {a}
            </Pill>
          ))}
          <span className="ml-2 text-slate-400">TX ant</span>
          {ANTS.map((a) => (
            <Pill key={`tx${a}`} on={io.tx_ant === a} onClick={() => sendCommand('set_ioboard', { rx_ant: io.rx_ant, tx_ant: a })} testId={`io-tx-${a}`}>
              {a}
            </Pill>
          ))}
          <span className="ml-auto flex items-center gap-1">
            <Pill
              on={Boolean(io.atu_auto)}
              tone="sky"
              onClick={() => sendCommand('set_ioboard', { atu_auto: !io.atu_auto })}
              testId="io-atu-auto"
              title="ATU Auto: TUNE starts the ATU tuning on the HL2 IO board and drops the carrier when it is done"
            >
              Auto
            </Pill>
            <Pill
              on={tuning}
              tone="amber"
              onClick={() => sendCommand('ioboard_tune', { on: !tuning })}
              testId="io-atu"
              title={keyed && !tuning ? 'unkey first' : 'ATU tune: the tuner asks for RF and the radio sends a TUNE carrier at the current drive until it is done (max 15 s). Put an external amplifier in STANDBY first.'}
            >
              ATU {io.atu !== 'idle' ? `· ${io.atu}` : ''}
            </Pill>
          </span>
        </div>
      )}
      {io.registers && io.registers.length > 0 && (
        <div className="mt-1.5 border-t border-slate-800/80 pt-1 font-mono text-[10px] leading-relaxed text-slate-400" data-testid="ioboard-regs-compact">
          <span className="mr-1 text-slate-500">I2C Pico:</span>
          {io.registers.slice(0, 12).map((v, i) => `${i}:${v.toString(16).padStart(2, '0')}`).join(' ')}
          {' · '}
          {[31, 32].filter((i) => i < io.registers!.length).map((i) => `${i}:${io.registers![i].toString(16).padStart(2, '0')}`).join(' ')}
        </div>
      )}
    </div>
  )
}
