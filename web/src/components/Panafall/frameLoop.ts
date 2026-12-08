// SPDX-License-Identifier: GPL-2.0-or-later
// Animation loop shared by the panafall and the IF spectrum.
//
// requestAnimationFrame drives the drawing. Only while the window is visible
// but not focused (radio on another monitor, operator typing elsewhere) does
// a timer stand by, ticking for as long as rAF has stalled, so a browser that
// stops servicing rAF for an unfocused window cannot freeze the display. With
// focus there is no timer at all. A hidden page paints nothing, so it gets no
// timer either (the panafall keeps its history up to date by itself).

export interface LoopEnv {
  raf: (cb: () => void) => number
  caf: (id: number) => void
  setInterval: (cb: () => void, ms: number) => number
  clearInterval: (id: number) => void
  now: () => number
  /** visible but not focused: the stand-by timer runs */
  standby: () => boolean
  /** subscribes to focus / visibility changes; returns the unsubscribe */
  listen: (onChange: () => void) => () => void
}

function browserEnv(): LoopEnv {
  return {
    raf: (cb) => requestAnimationFrame(cb),
    caf: (id) => cancelAnimationFrame(id),
    setInterval: (cb, ms) => window.setInterval(cb, ms),
    clearInterval: (id) => window.clearInterval(id),
    now: () => performance.now(),
    standby: () => document.visibilityState === 'visible' && !document.hasFocus(),
    listen: (fn) => {
      window.addEventListener('focus', fn)
      window.addEventListener('blur', fn)
      document.addEventListener('visibilitychange', fn)
      return () => {
        window.removeEventListener('focus', fn)
        window.removeEventListener('blur', fn)
        document.removeEventListener('visibilitychange', fn)
      }
    },
  }
}

/**
 * Calls tick(now, fromTimer) once per animation frame, or from the stand-by
 * timer every periodMs while rAF has been silent for more than stallMs.
 * Returns the stop function.
 */
export function startFrameLoop(tick: (now: number, fromTimer: boolean) => void, stallMs = 50, periodMs = 16, env: LoopEnv = browserEnv()): () => void {
  let raf = 0
  let timer = 0
  let lastRaf = env.now()
  const frame = () => {
    raf = env.raf(frame)
    lastRaf = env.now()
    tick(lastRaf, false)
  }
  const onTimer = () => {
    const now = env.now()
    if (now - lastRaf > stallMs) tick(now, true)
  }
  const arm = () => {
    const want = env.standby()
    if (want && !timer) timer = env.setInterval(onTimer, periodMs)
    else if (!want && timer) {
      env.clearInterval(timer)
      timer = 0
    }
  }
  const unlisten = env.listen(arm)
  raf = env.raf(frame)
  arm()
  return () => {
    env.caf(raf)
    if (timer) env.clearInterval(timer)
    unlisten()
  }
}
