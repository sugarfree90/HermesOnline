// SPDX-License-Identifier: GPL-2.0-or-later
import { describe, expect, it } from 'vitest'
import { startFrameLoop, type LoopEnv } from './frameLoop.ts'

/** A hand-driven clock, rAF and timer. */
function fakeEnv() {
  const st = {
    t: 0,
    rafCb: null as null | (() => void),
    timerCb: null as null | (() => void),
    timers: 0,
    focused: true,
    visible: true,
    onChange: null as null | (() => void),
  }
  const env: LoopEnv = {
    raf: (cb) => {
      st.rafCb = cb
      return 1
    },
    caf: () => {
      st.rafCb = null
    },
    setInterval: (cb) => {
      st.timerCb = cb
      st.timers++
      return 7
    },
    clearInterval: () => {
      st.timerCb = null
    },
    now: () => st.t,
    standby: () => st.visible && !st.focused,
    listen: (fn) => {
      st.onChange = fn
      return () => {
        st.onChange = null
      }
    },
  }
  const frame = (dt: number) => {
    st.t += dt
    const cb = st.rafCb
    st.rafCb = null
    cb?.()
  }
  const timer = (dt: number) => {
    st.t += dt
    st.timerCb?.()
  }
  return { st, env, frame, timer }
}

describe('frame loop', () => {
  it('runs on rAF only while the window has focus', () => {
    const f = fakeEnv()
    const ticks: [number, boolean][] = []
    const stop = startFrameLoop((now, fromTimer) => ticks.push([now, fromTimer]), 50, 16, f.env)
    f.frame(16)
    f.frame(16)
    expect(ticks).toEqual([
      [16, false],
      [32, false],
    ])
    expect(f.st.timers).toBe(0)
    stop()
    expect(f.st.rafCb).toBeNull()
    expect(f.st.onChange).toBeNull()
  })

  it('ticks from the stand-by timer while rAF stalls in an unfocused window', () => {
    const f = fakeEnv()
    const ticks: [number, boolean][] = []
    startFrameLoop((now, fromTimer) => ticks.push([now, fromTimer]), 50, 16, f.env)
    f.st.focused = false
    f.st.onChange!()
    expect(f.st.timerCb).not.toBeNull()
    f.frame(16) // rAF still alive: the timer stays quiet
    f.timer(16)
    f.timer(16)
    expect(ticks.filter(([, t]) => t)).toHaveLength(0)
    f.timer(16) // 48 ms since the last rAF
    f.timer(16) // 64 ms: stalled
    f.timer(16) // and again 16 ms later, not only every stallMs
    expect(ticks.filter(([, t]) => t).map(([n]) => n)).toEqual([80, 96])
    f.frame(16) // rAF back
    f.timer(16)
    expect(ticks.filter(([, t]) => t)).toHaveLength(2)
    f.st.focused = true
    f.st.onChange!()
    expect(f.st.timerCb).toBeNull()
  })

  it('leaves a hidden page alone', () => {
    const f = fakeEnv()
    startFrameLoop(() => {}, 50, 16, f.env)
    f.st.focused = false
    f.st.visible = false
    f.st.onChange!()
    expect(f.st.timerCb).toBeNull()
  })
})
