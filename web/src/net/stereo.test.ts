// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { preferStereoOpus } from './WebRTCClient.ts'

const offer = [
  'v=0',
  'm=audio 9 UDP/TLS/RTP/SAVPF 111 63 0',
  'a=rtpmap:111 opus/48000/2',
  'a=fmtp:111 minptime=10;useinbandfec=1',
  'a=rtpmap:63 red/48000/2',
  'a=fmtp:63 111/111',
  'a=rtpmap:0 PCMU/8000',
  '',
].join('\r\n')

describe('preferStereoOpus', () => {
  it('adds stereo=1 to the Opus fmtp only', () => {
    const out = preferStereoOpus(offer)
    expect(out).toContain('a=fmtp:111 minptime=10;useinbandfec=1;stereo=1\r\n')
    expect(out).toContain('a=fmtp:63 111/111\r\n')
    expect(out.split('\r\n').length).toBe(offer.split('\r\n').length)
  })
  it('is idempotent and leaves SDP without Opus alone', () => {
    const once = preferStereoOpus(offer)
    expect(preferStereoOpus(once)).toBe(once)
    const pcmu = 'v=0\r\nm=audio 9 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n'
    expect(preferStereoOpus(pcmu)).toBe(pcmu)
  })
  it('handles LF-only SDP', () => {
    const lf = offer.replaceAll('\r\n', '\n')
    expect(preferStereoOpus(lf)).toContain('useinbandfec=1;stereo=1\n')
  })
})
