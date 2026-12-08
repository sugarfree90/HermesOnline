// SPDX-License-Identifier: GPL-2.0-or-later
// Settings → Access: the station's shared password (or none), as chosen on
// the first start. Applies at once through /api/auth/password, not with the
// Save button; every other browser has to sign in again afterwards.
import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { authStatus, changeAccess, passwordProblem, type AuthStatus } from '../../api/auth.ts'
import { newPasswordHint } from '../AccessSetup.tsx'

const input = 'w-full rounded border border-slate-700 bg-slate-950 px-1.5 py-1 font-mono text-xs text-slate-100 outline-none focus:border-sky-500'

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="mb-2 grid grid-cols-[160px_1fr] items-center gap-2 text-xs text-slate-400">
      <span>{label}</span>
      {children}
    </label>
  )
}

/** What protects the station now, in one sentence. */
export function accessSummary(s: AuthStatus): string {
  if (s.managed) {
    return s.mode === 'none'
      ? 'No password, set by the server environment (AUTH_MODE=none).'
      : 'Password, set by the server environment (ADMIN_PASSWORD / ADMIN_PASSWORD_HASH).'
  }
  return s.mode === 'none'
    ? 'No password: anyone who can reach this server can operate the station.'
    : 'Password: everybody signs in with the shared password.'
}

export default function AccessSettings({ onChanged, onSignOut }: { onChanged?: () => void; onSignOut?: () => void }) {
  const [status, setStatus] = useState<AuthStatus | null>(null)
  const [error, setError] = useState<string | null>(null)
  useEffect(() => {
    authStatus()
      .then(setStatus)
      .catch((e: Error) => setError(e.message))
  }, [])
  if (!status) return <p className="text-xs text-slate-500">{error ? `Cannot load the access settings: ${error}` : 'Loading…'}</p>
  return (
    <AccessPanel
      status={status}
      onChanged={(s) => {
        setStatus(s)
        onChanged?.()
      }}
      onSignOut={onSignOut}
    />
  )
}

/** Ends the session in this browser (only where a password is required). */
function SignOut({ onSignOut }: { onSignOut: () => void }) {
  return (
    <div className="mb-4 flex items-center gap-3 rounded-md border border-slate-800 bg-slate-950/60 p-2">
      <button
        type="button"
        onClick={onSignOut}
        className="shrink-0 whitespace-nowrap rounded-md border border-slate-600 bg-slate-800 px-3 py-1 text-xs font-medium text-slate-100 hover:bg-slate-700"
        data-testid="access-sign-out"
      >
        Sign out
      </button>
      <span className="text-xs text-slate-400">Ends the session in this browser: the next visit asks for the password. The same button sits next to ⚙ in the top bar.</span>
    </div>
  )
}

export function AccessPanel({ status, onChanged, onSignOut }: { status: AuthStatus; onChanged: (s: AuthStatus) => void; onSignOut?: () => void }) {
  const hasPassword = status.mode === 'password'
  const [choice, setChoice] = useState<'password' | 'none'>('password')
  const [current, setCurrent] = useState('')
  const [password, setPassword] = useState('')
  const [repeat, setRepeat] = useState('')
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null)

  const summary = (
    <>
      {status.required && onSignOut && <SignOut onSignOut={onSignOut} />}
      <p className={`mb-3 text-sm ${status.mode === 'none' ? 'text-amber-300' : 'text-slate-200'}`} data-testid="access-summary">
        {accessSummary(status)}
      </p>
    </>
  )
  if (status.managed) {
    return (
      <div className="max-w-lg text-xs text-slate-400">
        {summary}
        <p>
          Change it in the server’s <span className="font-mono">.env</span> file and restart the server. Without AUTH_MODE, ADMIN_PASSWORD and
          ADMIN_PASSWORD_HASH there, access is managed here instead.
        </p>
      </div>
    )
  }

  const removing = hasPassword && choice === 'none'
  const problem = removing ? (current === '' ? 'Enter the current password.' : null) : passwordProblem(password, repeat) ?? (hasPassword && current === '' ? 'Enter the current password.' : null)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (problem) {
      setResult({ ok: false, text: problem })
      return
    }
    setBusy(true)
    setResult(null)
    const r = await changeAccess(removing ? { current, no_password: true } : { current, password })
    setBusy(false)
    if (!r.ok) {
      setResult({ ok: false, text: r.error ?? 'Failed' })
      return
    }
    setCurrent('')
    setPassword('')
    setRepeat('')
    setChoice('password')
    setResult({
      ok: true,
      text: removing ? 'Password removed: the station is open to anyone who can reach it.' : 'Password saved. Other browsers have to sign in again.',
    })
    const next = await authStatus().catch(() => null)
    if (next) onChanged(next)
  }

  return (
    <form onSubmit={submit} className="max-w-lg" data-testid="access-settings">
      {summary}
      {hasPassword && (
        <Row label="Current password">
          <input type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} className={input} data-testid="access-current" />
        </Row>
      )}
      {hasPassword && status.allow_none && (
        <div className="mb-2 flex gap-4 pl-[168px] text-xs text-slate-300">
          <label className="flex cursor-pointer items-center gap-1.5">
            <input type="radio" name="access-choice" checked={choice === 'password'} onChange={() => setChoice('password')} className="accent-sky-500" />
            New password
          </label>
          <label className="flex cursor-pointer items-center gap-1.5">
            <input type="radio" name="access-choice" checked={choice === 'none'} onChange={() => setChoice('none')} className="accent-amber-500" data-testid="access-choice-none" />
            No password
          </label>
        </div>
      )}
      {hasPassword && !status.allow_none && (
        <p className="mb-2 pl-[168px] text-xs text-slate-500" data-testid="access-password-only">
          “No password” is turned off on this server: its <span className="font-mono">.env</span> sets <span className="font-mono">AUTH_MODE=password</span>. To allow it, leave
          AUTH_MODE empty there and restart the server.
        </p>
      )}
      {removing ? (
        <p className="mb-2 pl-[168px] text-xs text-amber-300/90">
          Anyone who can reach this server will be able to operate the radio and transmit. Do this only on a trusted home network or behind a VPN.
        </p>
      ) : (
        <>
          <Row label={hasPassword ? 'New password' : 'Password'}>
            <input type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} className={input} data-testid="access-new" />
          </Row>
          <Row label="Repeat">
            <input type="password" autoComplete="new-password" value={repeat} onChange={(e) => setRepeat(e.target.value)} className={input} data-testid="access-repeat" />
          </Row>
          <p className="mb-2 pl-[168px] text-xs text-slate-500">{newPasswordHint(password, repeat)}</p>
        </>
      )}
      <div className="flex items-center gap-3 pl-[168px]">
        <button
          type="submit"
          disabled={busy}
          className={`shrink-0 whitespace-nowrap rounded-md border px-3 py-1 text-xs font-medium text-white disabled:opacity-40 ${removing ? 'border-amber-500 bg-amber-600 hover:bg-amber-500' : 'border-sky-500 bg-sky-600 hover:bg-sky-500'}`}
          data-testid="access-apply"
        >
          {busy ? 'Saving…' : removing ? 'Remove the password' : hasPassword ? 'Change the password' : 'Set a password'}
        </button>
        {result && <span className={`text-xs ${result.ok ? 'text-emerald-400' : 'text-rose-400'}`}>{result.text}</span>}
      </div>
      <p className="mt-4 text-xs text-slate-500">
        Applies at once (the Save button is not needed). Password forgotten? Delete <span className="font-mono">auth.json</span> in the server’s data directory and restart it: the first-start setup comes back.
      </p>
    </form>
  )
}
