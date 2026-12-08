// SPDX-License-Identifier: GPL-2.0-or-later
// GLSL ES 3.00 for the waterfall.
//
// u_wf     R8 ring texture (width x history); row r holds one frame of u8 power
// u_meta   RGBA32F, history x 1: (row centre - u_base, row span, min dB, max dB)
//          span 0 marks an empty row
// u_lut    256x1 RGBA palette
//
// Anti-smearing: every row is re-mapped from its own centre / span into the
// current view, so retuning or zooming moves the whole history sideways
// instead of smearing it (Thetis prepareWaterfallBitmapShift, done per
// pixel on the GPU).

export const WATERFALL_VS = /* glsl */ `#version 300 es
out vec2 v_uv;
void main() {
  // one oversized triangle covering the viewport: p = (0,0), (2,0), (0,2)
  vec2 p = vec2(float((gl_VertexID << 1) & 2), float(gl_VertexID & 2));
  v_uv = vec2(p.x, 1.0 - p.y); // (0,0) top-left .. (1,1) bottom-right
  gl_Position = vec4(p * 2.0 - 1.0, 0.0, 1.0);
}
`

export const WATERFALL_FS = /* glsl */ `#version 300 es
precision highp float;
precision highp int;
in vec2 v_uv;
out vec4 o;
uniform sampler2D u_wf;
uniform highp sampler2D u_meta;
uniform sampler2D u_lut;
uniform int u_history;      // rows in the ring
uniform int u_write;        // next row to be written
uniform int u_filled;       // rows written so far (<= history)
uniform float u_rows;       // rows shown on screen (1 per device pixel)
uniform float u_viewCenter; // view centre - u_base (Hz)
uniform float u_viewSpan;   // view span (Hz)
uniform float u_low;        // waterfall black level (dBm)
uniform float u_high;       // waterfall top (dBm)
uniform vec3 u_bg;

void main() {
  // v_uv.y = 0 at the top (newest row)
  float age = floor(v_uv.y * u_rows);
  if (age >= float(u_filled)) { o = vec4(u_bg, 1.0); return; }
  int row = (u_write - 1 - int(age) + u_history * 2) % u_history;
  vec4 m = texelFetch(u_meta, ivec2(row, 0), 0);
  if (m.g <= 0.0) { o = vec4(u_bg, 1.0); return; }
  float f = u_viewCenter + (v_uv.x - 0.5) * u_viewSpan;
  float u = (f - m.r) / m.g + 0.5;
  if (u < 0.0 || u > 1.0) { o = vec4(u_bg, 1.0); return; }
  float q = texture(u_wf, vec2(u, (float(row) + 0.5) / float(u_history))).r;
  float db = m.b + q * (m.a - m.b);
  float n = clamp((db - u_low) / max(u_high - u_low, 1.0), 0.0, 1.0);
  o = vec4(texture(u_lut, vec2((n * 255.0 + 0.5) / 256.0, 0.5)).rgb, 1.0);
}
`
