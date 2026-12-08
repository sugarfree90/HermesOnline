// SPDX-License-Identifier: GPL-2.0-or-later
// Data sources configurator in Settings -> AMP/ATU data for the editable Amp & ATU panel.

import {
  BUILTIN_SOURCES_CATALOG,
  type AlarmTrigger,
  type AmpPanelConfig,
  type DataSourceKind,
  type PanelDataSource,
} from './ampPanelModel.ts'
import { NumericInput, Pill } from './ui.tsx'

const TEMPLATES: { label: string; make: (n: number) => PanelDataSource }[] = [
  {
    label: '+ ATU setting',
    make: (n) => ({ id: `atu_cfg_${n}`, label: 'ATU setting', kind: 'amp_custom', target: `atu_cfg_${n}`, json_path: 'atu.lc', unit: '', precision: 0 }),
  },
  {
    label: '+ Power',
    make: (n) => ({ id: `pwr_${n}`, label: 'Power', kind: 'builtin', target: 'amp.fwd_w', unit: 'W', min: 0, max: 1000, precision: 0, warn_above: 800, crit_above: 1000 }),
  },
  {
    label: '+ SWR ATU',
    make: (n) => ({ id: `swr_atu_${n}`, label: 'SWR ATU', kind: 'amp_custom', target: `swr_atu_${n}`, json_path: 'atu.swr', unit: '', min: 1, max: 3.5, precision: 2, warn_above: 1.8, crit_above: 2.5, alarm_when: 'crit' }),
  },
  {
    label: '+ SWR PA',
    make: (n) => ({ id: `swr_pa_${n}`, label: 'SWR PA', kind: 'builtin', target: 'amp.swr', unit: '', min: 1, max: 3.5, precision: 2, warn_above: 1.8, crit_above: 2.5, alarm_when: 'crit' }),
  },
  {
    label: '+ SWR Meter',
    make: (n) => ({ id: `swr_m_${n}`, label: 'SWR Meter', kind: 'builtin', target: 'hl2.swr', unit: '', min: 1, max: 3.5, precision: 2, warn_above: 1.8, crit_above: 2.5, alarm_when: 'crit' }),
  },
  {
    label: '+ Pico I2C register',
    make: (n) => ({ id: `pico_${n}`, label: 'Pico Reg 7', kind: 'pico_reg', target: '7', unit: '', min: 0, max: 255, precision: 0 }),
  },
]

const input = 'w-full rounded border border-slate-700 bg-slate-950 px-1.5 py-1 font-mono text-xs text-slate-100 outline-none focus:border-sky-500'

export default function PanelSourcesEditor({
  panel,
  onChange,
  onFocusPathInput,
}: {
  panel: AmpPanelConfig
  onChange: (next: AmpPanelConfig) => void
  onFocusPathInput?: (setter: (path: string) => void) => void
}) {
  const sources = panel.sources

  const updateSource = (idx: number, patch: Partial<PanelDataSource>) => {
    const next = [...sources]
    const merged = { ...next[idx], ...patch }
    if (patch.kind === 'builtin' && !BUILTIN_SOURCES_CATALOG.some((b) => b.target === merged.target)) {
      const first = BUILTIN_SOURCES_CATALOG[0]
      merged.target = first.target
      merged.unit = first.unit
      merged.min = first.min
      merged.max = first.max
    }
    if (patch.target && merged.kind === 'builtin') {
      const cat = BUILTIN_SOURCES_CATALOG.find((b) => b.target === patch.target)
      if (cat) {
        merged.unit = cat.unit
        merged.min = cat.min
        merged.max = cat.max
        merged.precision = cat.precision
        merged.warn_above = cat.warn_above
        merged.crit_above = cat.crit_above
        merged.alarm_when = cat.alarm_when
      }
    }
    next[idx] = merged
    onChange({ ...panel, sources: next })
  }

  const addTemplate = (make: (n: number) => PanelDataSource) => {
    const n = sources.length + 1
    onChange({ ...panel, sources: [...sources, make(n)] })
  }

  const removeSource = (idx: number) => {
    onChange({ ...panel, sources: sources.filter((_, i) => i !== idx) })
  }

  return (
    <div className="mt-5 rounded-xl border border-slate-800 bg-slate-950/50 p-3" data-testid="panel-sources-editor">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="text-xs font-semibold uppercase tracking-wider text-sky-300">
            Data sources of the widget panel (PA · ATU · meters)
          </h3>
          <p className="text-[11px] text-slate-400">
            The data sources the amplifier / ATU panel editor offers (built-in HL2 / PA / IO / CAT meters, JSON paths from MQTT / HTTP, or Pico I2C registers).
          </p>
        </div>
      </div>

      <div className="mb-2.5 flex flex-wrap gap-1">
        {TEMPLATES.map((t) => (
          <Pill key={t.label} onClick={() => addTemplate(t.make)}>
            {t.label}
          </Pill>
        ))}
      </div>

      <div className="max-h-72 overflow-y-auto pr-1 space-y-1.5">
        {sources.map((s, idx) => (
          <div key={s.id} className="grid grid-cols-1 gap-1.5 rounded-lg border border-slate-800/90 bg-slate-900/70 p-2 sm:grid-cols-12 items-center text-xs">
            <div className="sm:col-span-2">
              <span className="block text-[10px] text-slate-500">Name</span>
              <input className={input} value={s.label} onChange={(e) => updateSource(idx, { label: e.target.value })} placeholder="np. SWR ATU" />
            </div>
            <div className="sm:col-span-2">
              <span className="block text-[10px] text-slate-500">Source type</span>
              <select className={input} value={s.kind} onChange={(e) => updateSource(idx, { kind: e.target.value as DataSourceKind })}>
                <option value="builtin">Built in (HL2/PA/IO)</option>
                <option value="amp_custom">JSON (MQTT / HTTP)</option>
                <option value="pico_reg">Pico I2C Reg (0..35)</option>
              </select>
            </div>
            <div className="sm:col-span-3">
              <span className="block text-[10px] text-slate-500">
                {s.kind === 'builtin' ? 'Station value' : s.kind === 'pico_reg' ? 'Register (0..35)' : 'JSON path / key'}
              </span>
              {s.kind === 'builtin' ? (
                <select className={input} value={s.target} onChange={(e) => updateSource(idx, { target: e.target.value })}>
                  {BUILTIN_SOURCES_CATALOG.map((b) => (
                    <option key={b.target} value={b.target}>
                      {b.label} ({b.target})
                    </option>
                  ))}
                </select>
              ) : s.kind === 'pico_reg' ? (
                <NumericInput className={input} min={0} max={35} step={1} value={Number(s.target) || 0} onCommit={(v) => updateSource(idx, { target: String(Math.round(v ?? 0)) })} />
              ) : (
                <input
                  className={input}
                  placeholder="e.g. atu.swr or pa.fwd"
                  value={s.json_path ?? s.target}
                  onFocus={() =>
                    onFocusPathInput?.((path) => {
                      const cleanKey = s.target || path.replace(/[^a-zA-Z0-9_]/g, '_')
                      updateSource(idx, { json_path: path, target: cleanKey })
                    })
                  }
                  onChange={(e) => {
                    const p = e.target.value
                    const cleanKey = p.replace(/[^a-zA-Z0-9_]/g, '_') || s.id
                    updateSource(idx, { json_path: p, target: cleanKey })
                  }}
                />
              )}
            </div>
            <div className="sm:col-span-1">
              <span className="block text-[10px] text-slate-500">Unit</span>
              <input className={input} value={s.unit ?? ''} onChange={(e) => updateSource(idx, { unit: e.target.value })} placeholder="W" />
            </div>
            <div className="sm:col-span-1">
              <span className="block text-[10px] text-slate-500">Min..Max</span>
              <div className="flex gap-0.5">
                <NumericInput className={input} allowEmpty placeholder="0" value={s.min} onCommit={(v) => updateSource(idx, { min: v })} />
                <NumericInput className={input} allowEmpty placeholder="100" value={s.max} onCommit={(v) => updateSource(idx, { max: v })} />
              </div>
            </div>
            <div className="sm:col-span-2">
              <span className="block text-[10px] text-slate-500">Warn / Crit / Alarm</span>
              <div className="flex gap-0.5">
                <NumericInput className={input} allowEmpty placeholder="warn" value={s.warn_above} onCommit={(v) => updateSource(idx, { warn_above: v })} />
                <NumericInput className={input} allowEmpty placeholder="crit" value={s.crit_above} onCommit={(v) => updateSource(idx, { crit_above: v })} />
                <select
                  className={input}
                  title="When the alarm lights"
                  value={s.alarm_when ?? 'crit'}
                  onChange={(e) => updateSource(idx, { alarm_when: e.target.value as AlarmTrigger })}
                >
                  <option value="crit">&ge; Crit</option>
                  <option value="warn">&ge; Warn</option>
                  <option value="nonzero">&ne; 0</option>
                  <option value="truthy">Active</option>
                  <option value="fault_text">FAULT/TUNE</option>
                </select>
              </div>
            </div>
            <div className="sm:col-span-1 flex justify-end pt-3">
              <button
                type="button"
                onClick={() => removeSource(idx)}
                className="rounded px-2 py-0.5 text-slate-500 hover:bg-rose-950 hover:text-rose-300"
                title="Remove the data source"
              >
                ×
              </button>
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}
