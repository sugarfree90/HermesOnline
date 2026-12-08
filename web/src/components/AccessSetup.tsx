// SPDX-License-Identifier: GPL-2.0-or-later
// First start of a station whose server sets no AUTH_MODE / ADMIN_PASSWORD:
// the first visitor chooses how it is protected, with one shared password
// or explicitly without one. Until then the server refuses every radio
// request. Settings → Access changes the choice later.
import { useState, type FormEvent, type ReactNode } from 'react'
import { MIN_PASSWORD_LEN, passwordProblem, setupAccess } from '../api/auth.ts'

type Choice = 'password' | 'none'

/** The line under the password fields. */
export function newPasswordHint(password: string, repeat: string): string {
  if (password !== '' && repeat === '' && passwordProblem(password, password) === null) return 'Now repeat the password.'
  return passwordProblem(password, repeat) ?? 'The passwords match.'
}

function Option({ on, onSelect, title, text, warn, testId, children }: {
  on: boolean
  onSelect: () => void
  title: string
  text: string
  warn?: boolean
  testId: string
  children?: ReactNode
}) {
  const frame = on ? (warn ? 'border-amber-500/70 bg-amber-500/5' : 'border-sky-500/70 bg-sky-500/5') : 'border-slate-700 bg-slate-950/60 hover:border-slate-500'
  return (
    <div className={`rounded-lg border p-3 ${frame}`}>
      <label className="flex cursor-pointer items-start gap-3">
        <input type="radio" name="access" checked={on} onChange={onSelect} className="mt-1 h-4 w-4 accent-sky-500" data-testid={testId} />
        <span>
          <span className="block text-sm font-semibold text-slate-100">{title}</span>
          <span className={`block text-xs ${warn ? 'text-amber-300/90' : 'text-slate-400'}`}>{text}</span>
        </span>
      </label>
      {children}
    </div>
  )
}

const field = 'w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 font-mono outline-none focus:border-sky-500'

export default function AccessSetup({ allowNone, onDone }: { allowNone: boolean; onDone: () => void }) {
  const [choice, setChoice] = useState<Choice>('password')
  const [password, setPassword] = useState('')
  const [repeat, setRepeat] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const problem = choice === 'password' ? passwordProblem(password, repeat) : null

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (problem) {
      setError(problem)
      return
    }
    setBusy(true)
    setError(null)
    const r = await setupAccess(choice === 'password' ? { password } : { no_password: true })
    setBusy(false)
    // 409: another browser finished the setup first; the app then shows
    // the login (or the station, if that browser chose no password).
    if (r.ok || r.status === 409) onDone()
    else setError(r.error ?? 'Setup failed')
  }

  const passwordFields = (
    <div className={`space-y-2 ${allowNone ? 'mt-3 pl-7' : ''}`}>
      <input
        type="password"
        autoFocus
        autoComplete="new-password"
        value={password}
        onChange={(e) => setPassword(e.target.value)}
        placeholder={`Password (at least ${MIN_PASSWORD_LEN} characters)`}
        className={field}
        data-testid="access-setup-new"
      />
      <input
        type="password"
        autoComplete="new-password"
        value={repeat}
        onChange={(e) => setRepeat(e.target.value)}
        placeholder="Repeat the password"
        className={field}
        data-testid="access-setup-repeat"
      />
      <p className={`text-xs ${problem ? 'text-slate-500' : 'text-emerald-400'}`}>{newPasswordHint(password, repeat)}</p>
    </div>
  )

  return (
    <main className="flex min-h-dvh items-center justify-center bg-slate-950 p-6 text-slate-200">
      <form onSubmit={submit} className="w-full max-w-md rounded-xl border border-slate-800 bg-slate-900/70 p-6 shadow-xl" data-testid="access-setup">
        <h1 className="mb-1 text-2xl font-semibold tracking-tight text-sky-400">HermesOnline</h1>
        {allowNone ? (
          <>
            <p className="mb-5 text-sm text-slate-400">First start: choose how this station is protected. Nobody can use the radio until this is done.</p>
            <div className="space-y-2">
              <Option
                on={choice === 'password'}
                onSelect={() => setChoice('password')}
                title="Password (recommended)"
                text="Everybody signs in with one shared password."
                testId="access-setup-password"
              >
                {choice === 'password' && passwordFields}
              </Option>
              <Option
                on={choice === 'none'}
                onSelect={() => setChoice('none')}
                title="No password"
                text="Anyone who can reach this server can operate the radio and transmit. Choose this only on a trusted home network or behind a VPN."
                warn
                testId="access-setup-none"
              />
            </div>
          </>
        ) : (
          <>
            <p className="mb-5 text-sm text-slate-400">First start: set the password everybody signs in with. Nobody can use the radio until this is done.</p>
            {passwordFields}
            <p className="mt-3 text-xs text-slate-500" data-testid="access-setup-password-only">
              “No password” is turned off on this server: its <span className="font-mono">.env</span> sets <span className="font-mono">AUTH_MODE=password</span>. To allow it,
              leave AUTH_MODE empty there and restart the server.
            </p>
          </>
        )}
        {error && (
          <p className="mt-3 text-sm text-rose-400" role="alert">
            {error}
          </p>
        )}
        <button
          type="submit"
          disabled={busy || problem !== null}
          className="mt-5 w-full rounded-md bg-sky-600 px-3 py-2 font-medium text-white hover:bg-sky-500 disabled:opacity-50"
          data-testid="access-setup-submit"
        >
          {busy ? 'Saving…' : choice === 'password' ? 'Set password and continue' : 'Continue without a password'}
        </button>
        <p className="mt-3 text-xs text-slate-500">You can change this later in Settings → Access.</p>
      </form>
    </main>
  )
}
