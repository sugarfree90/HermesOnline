// SPDX-License-Identifier: GPL-2.0-or-later
import { useState, type FormEvent } from 'react'
import { login } from '../api/auth.ts'

export default function Login({ onSuccess }: { onSuccess: () => void }) {
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      if (await login(password)) onSuccess()
      else setError('Wrong password')
    } catch {
      setError('Server unreachable')
    } finally {
      setBusy(false)
    }
  }

  return (
    <main className="flex min-h-dvh items-center justify-center bg-slate-950 p-6 text-slate-200">
      <form onSubmit={submit} className="w-full max-w-xs rounded-xl border border-slate-800 bg-slate-900/70 p-6 shadow-xl">
        <h1 className="mb-1 text-2xl font-semibold tracking-tight text-sky-400">HermesOnline</h1>
        <p className="mb-5 text-sm text-slate-400">This station is password protected.</p>
        <input
          type="password"
          autoFocus
          autoComplete="current-password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          placeholder="Password / PIN"
          className="mb-3 w-full rounded-md border border-slate-700 bg-slate-950 px-3 py-2 font-mono outline-none focus:border-sky-500"
        />
        {error && <p className="mb-3 text-sm text-rose-400">{error}</p>}
        <button
          type="submit"
          disabled={busy || password === ''}
          className="w-full rounded-md bg-sky-600 px-3 py-2 font-medium text-white hover:bg-sky-500 disabled:opacity-50"
        >
          {busy ? 'Signing in…' : 'Sign in'}
        </button>
      </form>
    </main>
  )
}
