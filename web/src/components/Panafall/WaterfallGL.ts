// SPDX-License-Identifier: GPL-2.0-or-later
// Imperative WebGL2 waterfall renderer: R8 ring texture with one
// texSubImage2D row per frame, per-row centre / span metadata for
// anti-smearing and a palette LUT applied in the shader.

import type { SpectrumFrame } from '../../net/spectrum.ts'
import type { FreqView } from './scale.ts'
import { paletteLUT, type PaletteName } from './palettes.ts'
import { WATERFALL_FS, WATERFALL_VS } from './waterfallShaders.ts'

const REBASE_HZ = 1e6

function compile(gl: WebGL2RenderingContext, type: number, src: string): WebGLShader {
  const s = gl.createShader(type)!
  gl.shaderSource(s, src)
  gl.compileShader(s)
  if (!gl.getShaderParameter(s, gl.COMPILE_STATUS)) throw new Error(`shader: ${gl.getShaderInfoLog(s)}`)
  return s
}

export class WaterfallGL {
  readonly history: number
  private canvas: HTMLCanvasElement
  private gl: WebGL2RenderingContext
  private prog!: WebGLProgram
  private vao!: WebGLVertexArrayObject
  private wfTex!: WebGLTexture
  private metaTex!: WebGLTexture
  private lutTex!: WebGLTexture
  private u: Record<string, WebGLUniformLocation | null> = {}
  private paletteName: PaletteName = 'Enhanced'
  private width = 0
  private write = 0
  private filled = 0
  private base = Number.NaN
  /** Per-row metadata (float64 on the CPU side). */
  readonly rowCenter: Float64Array
  readonly rowSpan: Float64Array
  readonly rowTime: Float64Array
  private meta: Float32Array
  private metaRow = new Float32Array(4)
  private onLost: (e: Event) => void
  private onRestored: () => void
  lost = false

  constructor(canvas: HTMLCanvasElement, history = 1024) {
    // Do NOT set desynchronized: true — under a stacked transparent 2D overlay
    // canvas on Windows Chromium/ANGLE, desynchronized causes DWM swapchain stalls.
    const gl = canvas.getContext('webgl2', { antialias: false, alpha: false, preserveDrawingBuffer: false })
    if (!gl) throw new Error('WebGL2 not available')
    this.canvas = canvas
    this.gl = gl
    this.history = history
    this.rowCenter = new Float64Array(history)
    this.rowSpan = new Float64Array(history)
    this.rowTime = new Float64Array(history)
    this.meta = new Float32Array(history * 4)

    this.initGL()

    this.onLost = (e: Event) => {
      e.preventDefault()
      this.lost = true
    }
    this.onRestored = () => {
      this.lost = false
      this.width = 0
      this.write = 0
      this.filled = 0
      this.base = Number.NaN
      this.rowSpan.fill(0)
      this.meta.fill(0)
      this.initGL()
    }
    canvas.addEventListener('webglcontextlost', this.onLost)
    canvas.addEventListener('webglcontextrestored', this.onRestored)
  }

  private initGL(): void {
    const gl = this.gl
    const p = gl.createProgram()!
    gl.attachShader(p, compile(gl, gl.VERTEX_SHADER, WATERFALL_VS))
    gl.attachShader(p, compile(gl, gl.FRAGMENT_SHADER, WATERFALL_FS))
    gl.linkProgram(p)
    if (!gl.getProgramParameter(p, gl.LINK_STATUS)) throw new Error(`link: ${gl.getProgramInfoLog(p)}`)
    this.prog = p
    for (const n of ['u_wf', 'u_meta', 'u_lut', 'u_history', 'u_write', 'u_filled', 'u_rows', 'u_viewCenter', 'u_viewSpan', 'u_low', 'u_high', 'u_bg']) {
      this.u[n] = gl.getUniformLocation(p, n)
    }
    this.vao = gl.createVertexArray()!

    this.wfTex = gl.createTexture()!
    this.metaTex = gl.createTexture()!
    gl.bindTexture(gl.TEXTURE_2D, this.metaTex)
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA32F, this.history, 1, 0, gl.RGBA, gl.FLOAT, this.meta)
    this.nearest()
    this.lutTex = gl.createTexture()!
    this.setPalette(this.paletteName)
  }

  private nearest(): void {
    const gl = this.gl
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.NEAREST)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.NEAREST)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE)
  }

  setPalette(name: PaletteName): void {
    this.paletteName = name
    if (this.lost) return
    const gl = this.gl
    gl.bindTexture(gl.TEXTURE_2D, this.lutTex)
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA8, 256, 1, 0, gl.RGBA, gl.UNSIGNED_BYTE, paletteLUT(name))
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE)
  }

  private allocate(width: number): void {
    const gl = this.gl
    this.width = width
    this.write = 0
    this.filled = 0
    this.rowSpan.fill(0)
    this.meta.fill(0)
    gl.bindTexture(gl.TEXTURE_2D, this.wfTex)
    gl.pixelStorei(gl.UNPACK_ALIGNMENT, 1)
    gl.texImage2D(gl.TEXTURE_2D, 0, gl.R8, width, this.history, 0, gl.RED, gl.UNSIGNED_BYTE, null)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE)
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE)
    gl.bindTexture(gl.TEXTURE_2D, this.metaTex)
    gl.texSubImage2D(gl.TEXTURE_2D, 0, 0, 0, this.history, 1, gl.RGBA, gl.FLOAT, this.meta)
  }

  /** Rewrites all row centres relative to a new base (float32 precision). */
  private rebase(base: number): void {
    this.base = base
    for (let r = 0; r < this.history; r++) this.meta[r * 4] = this.rowCenter[r] - base
    const gl = this.gl
    gl.bindTexture(gl.TEXTURE_2D, this.metaTex)
    gl.texSubImage2D(gl.TEXTURE_2D, 0, 0, 0, this.history, 1, gl.RGBA, gl.FLOAT, this.meta)
  }

  /** Uploads one waterfall row (only rows with wf data). */
  push(f: SpectrumFrame, timeMs: number): void {
    if (this.lost || !f.wf) return
    if (f.width !== this.width) this.allocate(f.width)
    if (Number.isNaN(this.base) || Math.abs(f.centerHz - this.base) > REBASE_HZ) this.rebase(f.centerHz)
    const gl = this.gl
    const r = this.write
    gl.bindTexture(gl.TEXTURE_2D, this.wfTex)
    gl.pixelStorei(gl.UNPACK_ALIGNMENT, 1)
    gl.texSubImage2D(gl.TEXTURE_2D, 0, 0, r, f.width, 1, gl.RED, gl.UNSIGNED_BYTE, f.wf)
    this.rowCenter[r] = f.centerHz
    this.rowSpan[r] = f.spanHz
    this.rowTime[r] = timeMs
    const m = this.metaRow
    m[0] = f.centerHz - this.base
    m[1] = f.spanHz
    m[2] = f.minDb
    m[3] = f.maxDb
    this.meta.set(m, r * 4)
    gl.bindTexture(gl.TEXTURE_2D, this.metaTex)
    gl.texSubImage2D(gl.TEXTURE_2D, 0, r, 0, 1, 1, gl.RGBA, gl.FLOAT, m)
    this.write = (r + 1) % this.history
    this.filled = Math.min(this.history, this.filled + 1)
  }

  /** Time of the row `age` rows back from the newest (NaN if empty). */
  timeOfAge(age: number): number {
    if (age >= this.filled) return Number.NaN
    return this.rowTime[(this.write - 1 - age + 2 * this.history) % this.history]
  }

  get rowsFilled(): number {
    return this.filled
  }

  clear(): void {
    this.write = 0
    this.filled = 0
    this.rowSpan.fill(0)
    this.meta.fill(0)
    if (!this.lost) {
      const gl = this.gl
      gl.bindTexture(gl.TEXTURE_2D, this.metaTex)
      gl.texSubImage2D(gl.TEXTURE_2D, 0, 0, 0, this.history, 1, gl.RGBA, gl.FLOAT, this.meta)
    }
  }

  render(view: FreqView, lowDb: number, highDb: number, bg: [number, number, number] = [0, 0, 0]): void {
    if (this.lost) return
    const gl = this.gl
    const c = gl.canvas as HTMLCanvasElement
    gl.viewport(0, 0, c.width, c.height)
    gl.useProgram(this.prog)
    gl.bindVertexArray(this.vao)
    gl.activeTexture(gl.TEXTURE0)
    gl.bindTexture(gl.TEXTURE_2D, this.wfTex)
    gl.activeTexture(gl.TEXTURE1)
    gl.bindTexture(gl.TEXTURE_2D, this.metaTex)
    gl.activeTexture(gl.TEXTURE2)
    gl.bindTexture(gl.TEXTURE_2D, this.lutTex)
    gl.uniform1i(this.u.u_wf, 0)
    gl.uniform1i(this.u.u_meta, 1)
    gl.uniform1i(this.u.u_lut, 2)
    gl.uniform1i(this.u.u_history, this.history)
    gl.uniform1i(this.u.u_write, this.write)
    gl.uniform1i(this.u.u_filled, this.width > 0 ? this.filled : 0)
    gl.uniform1f(this.u.u_rows, Math.min(this.history, c.height))
    gl.uniform1f(this.u.u_viewCenter, Number.isNaN(this.base) ? 0 : view.centerHz - this.base)
    gl.uniform1f(this.u.u_viewSpan, view.spanHz)
    gl.uniform1f(this.u.u_low, lowDb)
    gl.uniform1f(this.u.u_high, highDb)
    gl.uniform3f(this.u.u_bg, bg[0], bg[1], bg[2])
    gl.drawArrays(gl.TRIANGLES, 0, 3)
  }

  dispose(): void {
    this.canvas.removeEventListener('webglcontextlost', this.onLost)
    this.canvas.removeEventListener('webglcontextrestored', this.onRestored)
    const gl = this.gl
    gl.deleteTexture(this.wfTex)
    gl.deleteTexture(this.metaTex)
    gl.deleteTexture(this.lutTex)
    gl.deleteProgram(this.prog)
    gl.deleteVertexArray(this.vao)
  }
}
