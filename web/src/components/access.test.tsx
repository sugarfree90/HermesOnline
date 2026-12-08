// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { passwordProblem, type AuthStatus } from '../api/auth.ts'
import AccessSetup, { newPasswordHint } from './AccessSetup.tsx'
import { AccessPanel, accessSummary } from './Cockpit/AccessSettings.tsx'

const status = (p: Partial<AuthStatus>): AuthStatus => ({
  mode: 'password',
  required: true,
  authenticated: true,
  setup: false,
  allow_none: true,
  managed: false,
  ...p,
})
const noop = () => {}

describe('a new password', () => {
  it('follows the server limits', () => {
    expect(passwordProblem('short', 'short')).toMatch(/at least 8/)
    expect(passwordProblem('é'.repeat(8), 'é'.repeat(8))).toBeNull() // characters, not bytes
    expect(passwordProblem('é'.repeat(37), 'é'.repeat(37))).toMatch(/at most 72 bytes/) // 74 bytes
    expect(passwordProblem('long enough', 'long enougH')).toMatch(/do not match/)
    expect(passwordProblem('long enough', 'long enough')).toBeNull()
  })

  it('hints what to do next', () => {
    expect(newPasswordHint('', '')).toMatch(/at least 8/)
    expect(newPasswordHint('long enough', '')).toBe('Now repeat the password.')
    expect(newPasswordHint('long enough', 'long')).toMatch(/do not match/)
    expect(newPasswordHint('long enough', 'long enough')).toBe('The passwords match.')
  })
})

describe('first start', () => {
  it('offers a password, and no password only when the server allows it', () => {
    const both = renderToStaticMarkup(<AccessSetup allowNone onDone={noop} />)
    expect(both).toContain('Password (recommended)')
    expect(both).toContain('access-setup-none')
    expect(both).toMatch(/<button type="submit" disabled=""[^>]*>Set password and continue/) // nothing typed yet
    expect(both).toContain('type="radio"')
    const passwordOnly = renderToStaticMarkup(<AccessSetup allowNone={false} onDone={noop} />)
    expect(passwordOnly).not.toContain('access-setup-none')
    // no lone radio button that cannot be unticked: plain fields and the reason
    expect(passwordOnly).not.toContain('type="radio"')
    expect(passwordOnly).toContain('access-setup-new')
    expect(passwordOnly).toContain('AUTH_MODE=password')
  })
})

describe('Settings → Access', () => {
  it('says what protects the station', () => {
    expect(accessSummary(status({}))).toMatch(/^Password: /)
    expect(accessSummary(status({ mode: 'none', required: false }))).toMatch(/anyone who can reach/)
    expect(accessSummary(status({ managed: true }))).toMatch(/ADMIN_PASSWORD/)
  })

  it('asks for the current password only while one is set', () => {
    const withPassword = renderToStaticMarkup(<AccessPanel status={status({})} onChanged={noop} />)
    expect(withPassword).toContain('access-current')
    expect(withPassword).toContain('access-choice-none')
    expect(withPassword).toContain('Change the password')
    const open = renderToStaticMarkup(<AccessPanel status={status({ mode: 'none', required: false })} onChanged={noop} />)
    expect(open).not.toContain('access-current')
    expect(open).toContain('Set a password')
  })

  it('cannot remove a required password or change one set by the server', () => {
    const required = renderToStaticMarkup(<AccessPanel status={status({ allow_none: false })} onChanged={noop} />)
    expect(required).not.toContain('access-choice-none')
    expect(required).toContain('AUTH_MODE=password') // says why
    const managed = renderToStaticMarkup(<AccessPanel status={status({ managed: true })} onChanged={noop} />)
    expect(managed).not.toContain('<form')
    expect(managed).toContain('.env')
  })

  it('offers to sign out wherever a password is required', () => {
    expect(renderToStaticMarkup(<AccessPanel status={status({})} onChanged={noop} onSignOut={noop} />)).toContain('access-sign-out')
    expect(renderToStaticMarkup(<AccessPanel status={status({ managed: true })} onChanged={noop} onSignOut={noop} />)).toContain('access-sign-out')
    const open = renderToStaticMarkup(<AccessPanel status={status({ mode: 'none', required: false })} onChanged={noop} onSignOut={noop} />)
    expect(open).not.toContain('access-sign-out')
    expect(renderToStaticMarkup(<AccessPanel status={status({})} onChanged={noop} />)).not.toContain('access-sign-out')
  })
})
