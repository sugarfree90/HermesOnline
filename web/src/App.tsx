// SPDX-License-Identifier: GPL-2.0-or-later
import { useCallback, useEffect, useState } from 'react'
import { authStatus, logout, type AuthStatus } from './api/auth.ts'
import AccessSetup from './components/AccessSetup.tsx'
import Login from './components/Login.tsx'
import Cockpit from './components/Cockpit/Cockpit.tsx'

type Gate = { kind: 'loading' } | { kind: 'error'; message: string } | { kind: 'ready'; auth: AuthStatus }

export default function App() {
  const [gate, setGate] = useState<Gate>({ kind: 'loading' })

  const check = useCallback(() => {
    authStatus()
      .then((auth) => setGate({ kind: 'ready', auth }))
      .catch((e: Error) => setGate({ kind: 'error', message: e.message }))
  }, [])
  // After Settings → Access changed the password: update the sign-out
  // button, but never drop the running station for a network hiccup.
  const refresh = useCallback(() => {
    authStatus()
      .then((auth) => setGate({ kind: 'ready', auth }))
      .catch(() => {})
  }, [])

  useEffect(check, [check])

  if (gate.kind === 'loading') {
    return <main className="flex min-h-dvh items-center justify-center bg-slate-950 text-slate-500">Connecting…</main>
  }
  if (gate.kind === 'error') {
    return (
      <main className="flex min-h-dvh flex-col items-center justify-center gap-3 bg-slate-950 text-slate-400">
        <p>Server unreachable ({gate.message})</p>
        <button type="button" onClick={check} className="rounded-md border border-slate-700 px-3 py-1.5 hover:bg-slate-800">
          Retry
        </button>
      </main>
    )
  }
  // First start: whoever opens the station first chooses a password or none.
  if (gate.auth.setup) return <AccessSetup allowNone={gate.auth.allow_none} onDone={check} />
  // The login screen appears only when the server requires it.
  if (gate.auth.required && !gate.auth.authenticated) return <Login onSuccess={check} />
  return (
    <Cockpit
      onLogout={
        gate.auth.required
          ? () => {
              void logout().then(check)
            }
          : undefined
      }
      onAccessChange={refresh}
    />
  )
}
