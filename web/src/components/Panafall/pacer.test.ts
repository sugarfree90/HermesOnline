// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { FramePacer } from './pacer.ts'

/** Simulates frames every `period` ms with arrival jitter, rAF at 60 Hz. */
function run(jitterMs: number, seconds = 20, period = 1000 / 30) {
  const p = new FramePacer<number>()
  let seed = 12345
  const rnd = () => ((seed = (seed * 1103515245 + 12345) & 0x7fffffff) / 0x7fffffff)
  const arrivals: number[] = []
  for (let k = 0; k < (seconds * 1000) / period; k++) arrivals.push(k * period + rnd() * jitterMs)
  arrivals.sort((a, b) => a - b) // unordered delivery is still in-time order here
  const shown: number[] = []
  let ai = 0
  for (let t = 0; t < seconds * 1000; t += 1000 / 60) {
    while (ai < arrivals.length && arrivals[ai] <= t) p.push(ai, arrivals[ai++])
    for (const _ of p.take(t)) shown.push(t)
  }
  // gaps between shown rows after a 2 s warm-up
  const gaps: number[] = []
  for (let i = 1; i < shown.length; i++) if (shown[i] > 2000) gaps.push(shown[i] - shown[i - 1])
  return { p, shown, gaps }
}

describe('FramePacer', () => {
  it('passes a clean 30 fps stream one frame per two vsyncs', () => {
    const { gaps, p } = run(0)
    const zero = gaps.filter((g) => g === 0).length
    expect(zero).toBe(0) // never two rows in one animation frame
    expect(p.stats().target).toBe(1)
  })

  it('smooths 60 ms of arrival jitter (no clumps, no long holes)', () => {
    const raw = run(60)
    const zero = raw.gaps.filter((g) => g === 0).length
    const long = raw.gaps.filter((g) => g > 60).length
    expect(zero / raw.gaps.length).toBeLessThan(0.03)
    expect(long / raw.gaps.length).toBeLessThan(0.03)
    expect(raw.p.stats().target).toBeGreaterThanOrEqual(2)
    expect(raw.p.depth).toBeLessThanOrEqual(8)
  })

  it('does not lose frames or grow without bound', () => {
    const { shown, p } = run(40, 30)
    expect(shown.length).toBeGreaterThan(30 * 30 - 12)
    expect(p.depth).toBeLessThan(10)
  })

  it('releases a backlog at once after a long stall', () => {
    const p = new FramePacer<number>()
    for (let i = 0; i < 5; i++) p.push(i, i * 33)
    expect(p.take(200).length).toBeGreaterThan(0)
    for (let i = 5; i < 20; i++) p.push(i, 300)
    expect(p.take(2000).length).toBeGreaterThan(10)
  })

  it('drains everything in order and rebuffers after', () => {
    const p = new FramePacer<number>()
    for (let i = 0; i < 4; i++) p.push(i, i * 33)
    expect(p.drain()).toEqual([0, 1, 2, 3])
    expect(p.depth).toBe(0)
    p.push(4, 200)
    p.push(5, 233)
    expect(p.take(233)).toEqual([4]) // starts over from its own backlog
  })
})
