// SPDX-License-Identifier: GPL-2.0-or-later
// Operator cockpit: top bar (VFO / band / mode / status), meter strip,
// the panafall filling the free height and a dock of three cards
// (RX DSP + IF spectrum, TX audio, amplifier). Keyboard shortcuts are bound here.
import { useCallback, useEffect, useRef, useState } from 'react'
import { startSession, getSession, sendCommand } from '../../net/session.ts'
import { useRadio } from '../../store/radioStore.ts'
import { DEFAULT_DOCK_FR, useDisplay } from '../../store/displayStore.ts'
import { usePanelConfig } from '../../store/panelConfigStore.ts'
import { tuneBlocked } from '../../store/vfoLock.ts'
import { ifSpectrumBus, spectrumBus } from '../../net/spectrum.ts'
import Panafall from '../Panafall/Panafall.tsx'
import { inBandplan } from '../Panafall/bandplan.ts'
import TopBar from './TopBar.tsx'
import MeterStrip from './MeterStrip.tsx'
import RxDspPanel from './RxDspPanel.tsx'
import TxAudioPanel from './TxAudioPanel.tsx'
import AmpTelemetryPanel from './AmpTelemetryPanel.tsx'
import WidebandStrip from '../Wideband/WidebandStrip.tsx'
import CwConsole from './CwConsole.tsx'
import SettingsModal, { type SettingsTab } from './SettingsModal.tsx'
import AntennaModal from './AntennaModal.tsx'
import FirstRunSetup from './FirstRunSetup.tsx'
import { KnockPopup, OperatorDialog, PowerBanner, SessionOverlay } from './SessionUi.tsx'
import { useHotkeys, type HotkeyAction } from './hotkeys.ts'
import { AlertToasts } from './Alerts.tsx'
import { filterPresets, stepDigit } from './logic.ts'
import { dragColumns, dragDockHeight, dragSide, gridColumns } from './layout.ts'
import Splitter from './Splitter.tsx'

/** Splitter gutter width (px). */
const GUTTER = 6

/** True on screens at least Tailwind's lg wide (the dock shows its cards side by side). */
function useIsLg(): boolean {
  const q = typeof window !== 'undefined' && window.matchMedia ? window.matchMedia('(min-width: 1024px)') : null
  const [on, setOn] = useState(q?.matches ?? true)
  useEffect(() => {
    if (!q) return
    const f = () => setOn(q.matches)
    q.addEventListener('change', f)
    return () => q.removeEventListener('change', f)
  }, [q])
  return on
}

const DOCK_TABS = ['RX', 'TX', 'Amp'] as const

/** Runs a hotkey action against the live store / session. */
function useHotkeyRunner(): (a: HotkeyAction) => void {
  const spaceTx = useRef(false)
  return useCallback((a: HotkeyAction) => {
    const s = getSession()
    const st = useRadio.getState()
    const bandplanBlocked = st.bandplan.block_tx_outside && !inBandplan(st.bandplan.region, st.txHz) // incl. split and XIT
    switch (a.kind) {
      case 'tx-off':
        spaceTx.current = false
        s?.emergencyOff()
        return
      case 'ptt':
        if (a.on) {
          if (st.mox || st.tune) return
          if (bandplanBlocked) {
            st.pushAlert('bandplan', `TX blocked outside the IARU R${st.bandplan.region} band plan`)
            return
          }
          spaceTx.current = true
          void s?.ptt(true)
        } else if (spaceTx.current) {
          spaceTx.current = false
          void s?.ptt(false)
        }
        return
      case 'ptt-toggle':
        if (st.txMine || spaceTx.current) {
          spaceTx.current = false
          void s?.ptt(false)
        } else if (!st.mox && !st.tune) {
          if (bandplanBlocked) {
            st.pushAlert('bandplan', `TX blocked outside the IARU R${st.bandplan.region} band plan`)
            return
          }
          spaceTx.current = true
          void s?.ptt(true)
        }
        return
      case 'mute-toggle':
        sendCommand('set_master_af', { mute: !(st.server?.master_mute ?? false) })
        return
      case 'vfo-step': {
        if (tuneBlocked()) return
        const step = useDisplay.getState().stepHz
        const vfo = st.activeVfo === 'B' ? 'b' : 'a'
        const cur = vfo === 'b' ? st.vfoB : st.vfoA
        sendCommand('set_freq', { vfo, hz: stepDigit(cur, step, a.dir) })
        return
      }
      case 'filter': {
        const p = filterPresets(st.mode, st.rx?.CWPitch || 600)[a.index]
        if (p) sendCommand('set_filter', { low: p.low, high: p.high })
        return
      }
    }
  }, [])
}

export default function Cockpit({ onLogout, onAccessChange }: { onLogout?: () => void; onAccessChange?: () => void }) {
  const autoplayBlocked = useRadio((s) => s.conn.autoplayBlocked)
  const wideband = useRadio((s) => s.server?.wideband ?? false)
  const pttMode = useDisplay((s) => s.pttMode)
  const [settingsTab, setSettingsTab] = useState<SettingsTab | null>(null)
  const [antOpen, setAntOpen] = useState(false)
  const [dockTab, setDockTab] = useState<(typeof DOCK_TABS)[number]>('RX')
  const [cwOpen, setCwOpen] = useState(false)

  // resizable layout (per browser): dock column widths, dock height, and the
  // widget panel either in the dock or the full height on the right
  const isLg = useIsLg()
  const dockFr = useDisplay((s) => s.dockFr)
  const dockHeightPx = useDisplay((s) => s.dockHeightPx)
  const tall = useDisplay((s) => s.ampTall) && isLg
  const setDisplay = useDisplay((s) => s.set)
  const bodyRef = useRef<HTMLDivElement>(null)
  const dockRef = useRef<HTMLElement>(null)
  const dockCols = tall ? [dockFr[0], dockFr[1]] : dockFr
  const dockPx = () => dockRef.current?.getBoundingClientRect().height ?? 300
  const gutters = (el: HTMLElement | null, n: number) => (el ? el.getBoundingClientRect().width - n * GUTTER : 0)
  const dragDock = (i: number, dx: number) => {
    const cur = useDisplay.getState().dockFr
    const cols = tall ? [cur[0], cur[1]] : [...cur]
    const next = dragColumns(cols, i, dx, gutters(dockRef.current, cols.length - 1))
    setDisplay({ dockFr: [next[0], next[1], tall ? cur[2] : next[2]] })
  }
  const dragAmpSide = (dx: number) => {
    const next = dragSide(useDisplay.getState().dockFr, 2, dx, gutters(bodyRef.current, 1))
    setDisplay({ dockFr: [next[0], next[1], next[2]] })
  }
  const resetCols = () => setDisplay({ dockFr: DEFAULT_DOCK_FR })

  useEffect(() => {
    const s = startSession()
    void usePanelConfig.getState().load()
    document.body.appendChild(s.rtc.audio)
    ;(globalThis as Record<string, unknown>).__hermes = { session: s, store: useRadio, display: useDisplay, spectrum: spectrumBus, ifSpectrum: ifSpectrumBus }
    return () => {
      s.rtc.audio.remove()
      s.stop()
    }
  }, [])

  useHotkeys(pttMode, useHotkeyRunner())

  return (
    <main className="flex h-dvh flex-col gap-1.5 overflow-hidden bg-slate-950 p-1.5 text-slate-200">
      <TopBar
        onSettings={() => setSettingsTab('Radio')}
        onLogout={onLogout}
        cwConsole={cwOpen}
        onCwConsole={() => setCwOpen(!cwOpen)}
        antOpen={antOpen}
        onAntennas={() => setAntOpen(true)}
      />
      {autoplayBlocked && (
        <button type="button" onClick={() => void getSession()?.rtc.enableAudio()} className="w-full rounded-md bg-amber-500 px-4 py-2 font-semibold text-slate-950 hover:bg-amber-400" data-testid="enable-audio">
          Click to enable audio
        </button>
      )}
      {/* wide screens: the widget panel may run the full height on the right */}
      <div
        ref={bodyRef}
        className="grid min-h-0 flex-1 grid-cols-1"
        style={tall ? { gridTemplateColumns: gridColumns([dockFr[0] + dockFr[1], dockFr[2]], GUTTER) } : undefined}
      >
        <div className="flex min-h-0 min-w-0 flex-col gap-1.5">
          <MeterStrip />
          <section className="min-h-[160px] flex-1">
            <Panafall />
          </section>
          {wideband && <WidebandStrip />}
          {cwOpen && <CwConsole onClose={() => setCwOpen(false)} />}

          {/* dock: the cards side by side on wide screens, tabs below lg */}
          <div className="flex gap-1 lg:hidden">
            {DOCK_TABS.map((t) => (
              <button key={t} type="button" onClick={() => setDockTab(t)} className={`flex-1 rounded-md border px-2 py-1 text-xs ${dockTab === t ? 'border-sky-500 bg-sky-700 text-white' : 'border-slate-700 bg-slate-800 text-slate-300'}`}>
                {t}
              </button>
            ))}
          </div>
          {isLg && (
            <Splitter
              dir="row"
              className="-my-1"
              testId="dock-height"
              title="drag: dock height (the waterfall gets the rest) · double click: default"
              onDrag={(dy) => setDisplay({ dockHeightPx: dragDockHeight(dockPx(), dy, window.innerHeight) })}
              onReset={() => setDisplay({ dockHeightPx: 0 })}
            />
          )}
          <section
            ref={dockRef}
            className={`grid min-h-[160px] shrink-0 grid-cols-1 ${isLg ? '' : 'gap-1.5'}`}
            style={{ height: dockHeightPx > 0 ? dockHeightPx : '36vh', ...(isLg ? { gridTemplateColumns: gridColumns(dockCols, GUTTER) } : {}) }}
            data-testid="dock"
          >
            <div className={`min-h-0 min-w-0 ${dockTab === 'RX' ? 'flex' : 'hidden'} flex-col lg:flex`}>
              <RxDspPanel />
            </div>
            {isLg && <Splitter dir="col" testId="dock-split-0" onDrag={(dx) => dragDock(0, dx)} onReset={resetCols} />}
            <div className={`min-h-0 min-w-0 ${dockTab === 'TX' ? 'flex' : 'hidden'} flex-col lg:flex`}>
              <TxAudioPanel />
            </div>
            {isLg && !tall && <Splitter dir="col" testId="dock-split-1" onDrag={(dx) => dragDock(1, dx)} onReset={resetCols} />}
            {!tall && (
              <div className={`min-h-0 min-w-0 ${dockTab === 'Amp' ? 'flex' : 'hidden'} flex-col lg:flex`}>
                <AmpTelemetryPanel onOpenAntennas={() => setAntOpen(true)} onOpenAmpSettings={() => setSettingsTab('AMP/ATU data')} />
              </div>
            )}
          </section>
        </div>
        {tall && (
          <>
            <Splitter dir="col" testId="amp-side-split" onDrag={(dx) => dragAmpSide(dx)} onReset={resetCols} />
            <div className="flex min-h-0 min-w-0 flex-col" data-testid="amp-tall">
              <AmpTelemetryPanel onOpenAntennas={() => setAntOpen(true)} onOpenAmpSettings={() => setSettingsTab('AMP/ATU data')} />
            </div>
          </>
        )}
      </div>

      <AlertToasts />
      {settingsTab && <SettingsModal initialTab={settingsTab} onClose={() => setSettingsTab(null)} onAccessChange={onAccessChange} onLogout={onLogout} />}
      {antOpen && (
        <AntennaModal
          onClose={() => setAntOpen(false)}
          onOpenHl2Settings={() => {
            setAntOpen(false)
            setSettingsTab('HL2 / IO')
          }}
        />
      )}
      <FirstRunSetup />
      <OperatorDialog />
      <KnockPopup />
      <SessionOverlay />
      <PowerBanner />
    </main>
  )
}
