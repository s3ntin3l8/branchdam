import type { CustomLayerInterface, Map as MapLibreMap } from "maplibre-gl";
import {
  CURTAIN_FLOATS_PER_VERTEX,
  RIBBON_FLOATS_PER_VERTEX,
  mapboxCameraMatrix,
  toMercator,
  translateMatrix,
  type Track3DGeometry,
} from "./track3d";

export const TRACK_3D_LAYER = "bdam-track-3d";

const RIBBON_VS = `#version 300 es
uniform mat4 u_matrix;
uniform vec2 u_viewport;
uniform float u_width;
uniform float u_scale;
in vec3 a_start;
in vec3 a_end;
in vec2 a_corner;
void main() {
  vec4 cs = u_matrix * vec4(a_start.xy * u_scale, a_start.z, 1.0);
  vec4 ce = u_matrix * vec4(a_end.xy * u_scale, a_end.z, 1.0);
  vec2 ss = cs.xy / cs.w * u_viewport * 0.5;
  vec2 se = ce.xy / ce.w * u_viewport * 0.5;
  vec2 d = se - ss;
  float len = length(d);
  vec2 dir = len > 0.0001 ? d / len : vec2(1.0, 0.0);
  vec2 n = vec2(-dir.y, dir.x);
  vec4 c = a_corner.x < 0.5 ? cs : ce;
  c.xy += n * a_corner.y * u_width * 0.5 * 2.0 / u_viewport * c.w;
  gl_Position = c;
}`;
const FLAT_FS = `#version 300 es
precision mediump float;
uniform vec4 u_color;
out vec4 o;
void main() { o = u_color; }`;
const CURTAIN_VS = `#version 300 es
uniform mat4 u_matrix;
uniform float u_scale;
in vec3 a_pos;
in float a_v;
out float v_v;
void main() { v_v = a_v; gl_Position = u_matrix * vec4(a_pos.xy * u_scale, a_pos.z, 1.0); }`;
const CURTAIN_FS = `#version 300 es
precision mediump float;
uniform vec3 u_rgb;
uniform float u_alpha;
in float v_v;
out vec4 o;
void main() { float a = u_alpha * v_v; o = vec4(u_rgb * a, a); }`;
const DOT_VS = `#version 300 es
uniform mat4 u_matrix;
uniform float u_scale;
uniform float u_size;
in vec3 a_pos;
void main() { gl_Position = u_matrix * vec4(a_pos.xy * u_scale, a_pos.z, 1.0); gl_PointSize = u_size; }`;
const DOT_FS = `#version 300 es
precision mediump float;
uniform vec3 u_rgb;
out vec4 o;
void main() {
  float r = length(gl_PointCoord - vec2(0.5)) * 2.0;
  if (r > 1.0) discard;
  vec3 c = r > 0.7 ? vec3(0.047, 0.29, 0.43) : u_rgb;
  o = vec4(c, 1.0);
}`;

// Premultiplied RGBA: MapLibre's custom layers blend with ONE, ONE_MINUS_SRC_ALPHA.
const LINE_RGB = [0.976, 0.451, 0.086]; // #f97316
const LINE_ALPHA = 0.95;
const SHADOW_ALPHA = 0.35;
const CURTAIN_ALPHA = 0.28;
const DOT_RGB = [0.22, 0.741, 0.973]; // #38bdf8

interface Program {
  program: WebGLProgram;
  uniforms: Record<string, WebGLUniformLocation | null>;
}

interface Buffer {
  vao: WebGLVertexArrayObject;
  buffer: WebGLBuffer;
  count: number;
}

function compile(gl: WebGL2RenderingContext, vs: string, fs: string, uniforms: string[]): Program | null {
  const build = (type: number, src: string) => {
    const s = gl.createShader(type);
    if (!s) return null;
    gl.shaderSource(s, src);
    gl.compileShader(s);
    if (gl.getShaderParameter(s, gl.COMPILE_STATUS)) return s;
    console.error("3D flight path shader:", gl.getShaderInfoLog(s));
    return null;
  };
  const v = build(gl.VERTEX_SHADER, vs);
  const f = build(gl.FRAGMENT_SHADER, fs);
  const program = gl.createProgram();
  if (!v || !f || !program) return null;
  gl.attachShader(program, v);
  gl.attachShader(program, f);
  gl.linkProgram(program);
  gl.deleteShader(v);
  gl.deleteShader(f);
  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) {
    console.error("3D flight path program:", gl.getProgramInfoLog(program));
    return null;
  }
  return { program, uniforms: Object.fromEntries(uniforms.map((u) => [u, gl.getUniformLocation(program, u)])) };
}

function upload(
  gl: WebGL2RenderingContext,
  p: Program,
  data: Float32Array,
  attributes: Array<[name: string, size: number]>,
  stride: number,
): Buffer | null {
  if (data.length === 0) return null;
  const vao = gl.createVertexArray();
  const buffer = gl.createBuffer();
  if (!vao || !buffer) return null;
  gl.bindVertexArray(vao);
  gl.bindBuffer(gl.ARRAY_BUFFER, buffer);
  gl.bufferData(gl.ARRAY_BUFFER, data, gl.STATIC_DRAW);
  let offset = 0;
  for (const [name, size] of attributes) {
    const loc = gl.getAttribLocation(p.program, name);
    if (loc >= 0) {
      gl.enableVertexAttribArray(loc);
      gl.vertexAttribPointer(loc, size, gl.FLOAT, false, stride * 4, offset * 4);
    }
    offset += size;
  }
  gl.bindVertexArray(null);
  return { vao, buffer, count: data.length / stride };
}

export interface Track3DLayer extends CustomLayerInterface {
  /** Replaces the drawn flight path; null clears it. */
  setTrack(geometry: Track3DGeometry | null): void;
  /** The playback position (lon, lat and height in metres); null hides it. */
  setMarker(position: { lon: number; lat: number; heightM: number } | null): void;
}

/**
 * A MapLibre (or Mapbox GL) custom layer, plain WebGL2, that draws the flight path as a
 * 3D line at its real height, a faint curtain down to the ground, a shadow line
 * on the ground and the playback position. Everything is positioned relative to
 * the path's first point, so float32 keeps its precision at street zoom.
 * `onPaint` runs after each frame that drew the path's line.
 */
export function createTrack3DLayer(onPaint?: () => void): Track3DLayer {
  let map: MapLibreMap | null = null;
  let geometry: Track3DGeometry | null = null;
  let marker: { x: number; y: number; z: number } | null = null;
  let dirty = true;
  let ribbonProg: Program | null = null;
  let curtainProg: Program | null = null;
  let dotProg: Program | null = null;
  let ribbon: Buffer | null = null;
  let shadow: Buffer | null = null;
  let curtain: Buffer | null = null;
  let dot: Buffer | null = null;
  let dotData: Float32Array | null = null;

  const free = (gl: WebGL2RenderingContext, b: Buffer | null) => {
    if (!b) return;
    gl.deleteVertexArray(b.vao);
    gl.deleteBuffer(b.buffer);
  };
  const freeAll = (gl: WebGL2RenderingContext) => {
    free(gl, ribbon);
    free(gl, shadow);
    free(gl, curtain);
    free(gl, dot);
    ribbon = shadow = curtain = dot = null;
  };

  const layer: Track3DLayer = {
    id: TRACK_3D_LAYER,
    type: "custom",
    renderingMode: "3d",
    setTrack(g) {
      geometry = g;
      dirty = true;
      map?.triggerRepaint();
    },
    setMarker(position) {
      if (!position) marker = null;
      else {
        const m = toMercator(position.lon, position.lat, position.heightM);
        marker = { x: m.x, y: m.y, z: position.heightM };
      }
      dirty = true;
      map?.triggerRepaint();
    },
    onAdd(m, gl) {
      map = m;
      ribbonProg = compile(gl, RIBBON_VS, FLAT_FS, ["u_matrix", "u_scale", "u_viewport", "u_width", "u_color"]);
      curtainProg = compile(gl, CURTAIN_VS, CURTAIN_FS, ["u_matrix", "u_scale", "u_rgb", "u_alpha"]);
      dotProg = compile(gl, DOT_VS, DOT_FS, ["u_matrix", "u_scale", "u_size", "u_rgb"]);
    },
    onRemove(_m, gl) {
      freeAll(gl);
      for (const p of [ribbonProg, curtainProg, dotProg]) if (p) gl.deleteProgram(p.program);
      ribbonProg = curtainProg = dotProg = null;
      map = null;
    },
    // MapLibre calls render(gl, { modelViewProjectionMatrix, ... }); Mapbox GL calls render(gl, matrix, ...).
    render(gl, args: { modelViewProjectionMatrix: ArrayLike<number> } | ArrayLike<number>) {
      if (!ribbonProg || !curtainProg || !dotProg || !geometry) return;
      const origin = geometry.origin;
      if (dirty) {
        freeAll(gl);
        const ribbonAttrs: Array<[string, number]> = [
          ["a_start", 3],
          ["a_end", 3],
          ["a_corner", 2],
        ];
        ribbon = upload(gl, ribbonProg, geometry.ribbon, ribbonAttrs, RIBBON_FLOATS_PER_VERTEX);
        shadow = upload(gl, ribbonProg, geometry.shadow, ribbonAttrs, RIBBON_FLOATS_PER_VERTEX);
        curtain = upload(
          gl,
          curtainProg,
          geometry.curtain,
          [
            ["a_pos", 3],
            ["a_v", 1],
          ],
          CURTAIN_FLOATS_PER_VERTEX,
        );
        dotData = marker ? new Float32Array([marker.x - origin[0], marker.y - origin[1], marker.z]) : null;
        dot = dotData ? upload(gl, dotProg, dotData, [["a_pos", 3]], 3) : null;
        dirty = false;
      }
      // The camera matrix takes world pixels (the mercator square scaled by 512 * 2^zoom); the vertices are
      // mercator x/y relative to the origin (heights stay in metres, as the matrix expects), scaled in the shader and moved by the origin here in double precision.
      const scale = 512 * Math.pow(2, map?.getZoom() ?? 0);
      const camera = "modelViewProjectionMatrix" in args ? args.modelViewProjectionMatrix : mapboxCameraMatrix(args, scale, origin[1]);
      const matrix = new Float32Array(translateMatrix(camera, origin[0] * scale, origin[1] * scale));
      const ratio = typeof window === "undefined" ? 1 : window.devicePixelRatio || 1;

      // MapLibre leaves state set for its own layers (terrain tiles cull and stencil-clip): set what we need.
      gl.disable(gl.CULL_FACE);
      gl.disable(gl.STENCIL_TEST);
      gl.disable(gl.SCISSOR_TEST);
      gl.colorMask(true, true, true, true);
      gl.enable(gl.BLEND);
      gl.blendFunc(gl.ONE, gl.ONE_MINUS_SRC_ALPHA);
      gl.enable(gl.DEPTH_TEST);
      gl.depthFunc(gl.LEQUAL);

      if (curtain) {
        gl.useProgram(curtainProg.program);
        gl.uniformMatrix4fv(curtainProg.uniforms.u_matrix, false, matrix);
        gl.uniform1f(curtainProg.uniforms.u_scale, scale);
        gl.uniform3fv(curtainProg.uniforms.u_rgb, LINE_RGB);
        gl.uniform1f(curtainProg.uniforms.u_alpha, CURTAIN_ALPHA);
        gl.depthMask(false);
        gl.bindVertexArray(curtain.vao);
        gl.drawArrays(gl.TRIANGLES, 0, curtain.count);
      }
      const drawRibbon = (b: Buffer | null, width: number, alpha: number, rgb: number[]) => {
        if (!b || !ribbonProg) return;
        gl.useProgram(ribbonProg.program);
        gl.uniformMatrix4fv(ribbonProg.uniforms.u_matrix, false, matrix);
        gl.uniform1f(ribbonProg.uniforms.u_scale, scale);
        gl.uniform2f(ribbonProg.uniforms.u_viewport, gl.drawingBufferWidth, gl.drawingBufferHeight);
        gl.uniform1f(ribbonProg.uniforms.u_width, width * ratio);
        gl.uniform4f(ribbonProg.uniforms.u_color, rgb[0] * alpha, rgb[1] * alpha, rgb[2] * alpha, alpha);
        gl.depthMask(false);
        gl.bindVertexArray(b.vao);
        gl.drawArrays(gl.TRIANGLES, 0, b.count);
      };
      drawRibbon(shadow, 2, SHADOW_ALPHA, [0, 0, 0]);
      drawRibbon(ribbon, 3, LINE_ALPHA, LINE_RGB);
      if (dot) {
        gl.useProgram(dotProg.program);
        gl.uniformMatrix4fv(dotProg.uniforms.u_matrix, false, matrix);
        gl.uniform1f(dotProg.uniforms.u_scale, scale);
        gl.uniform1f(dotProg.uniforms.u_size, 14 * ratio);
        gl.uniform3fv(dotProg.uniforms.u_rgb, DOT_RGB);
        gl.depthMask(true);
        gl.bindVertexArray(dot.vao);
        gl.drawArrays(gl.POINTS, 0, 1);
      }
      gl.bindVertexArray(null);
      gl.depthMask(true);
      if (ribbon) onPaint?.();
    },
  };
  return layer;
}
