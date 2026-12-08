// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { feedbackTone } from './PureSignalSection.tsx'

describe('PureSignal feedback level colour', () => {
  it('green around 150, amber at the edges, red when calcc struggles', () => {
    expect(feedbackTone(152)).toContain('emerald')
    expect(feedbackTone(128)).toContain('emerald')
    expect(feedbackTone(110)).toContain('amber')
    expect(feedbackTone(190)).toContain('amber')
    expect(feedbackTone(60)).toContain('rose')
    expect(feedbackTone(230)).toContain('rose')
    expect(feedbackTone(0)).toContain('slate')
  })
})
