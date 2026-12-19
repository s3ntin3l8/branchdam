// WebGL2 display-LUT grading: the video frame is sampled through a 3D
// texture holding the camera's .cube LUT, with trilinear filtering.
import type { CubeLut } from "./cubeLut";

const VERTEX = `#version 300 es
out vec2 vUv;
void main() {
  // One triangle that covers the clip space.
  vec2 p = vec2(float((gl_VertexID << 1) & 2), float(gl_VertexID & 2));
  vUv = vec2(p.x, 1.0 - p.y);
  gl_Position = vec4(p * 2.0 - 1.0, 0.0, 1.0);
}`;

const FRAGMENT = `#version 300 es
precision highp float;
precision highp sampler3D;
in vec2 vUv;
out vec4 outColor;
uniform sampler2D uVideo;
uniform sampler3D uLut;
uniform vec3 uDomainMin;
uniform vec3 uDomainMax;
uniform float uSize;
void main() {
  vec3 c = texture(uVideo, vUv).rgb;
  c = clamp((c - uDomainMin) / (uDomainMax - uDomainMin), 0.0, 1.0);
  // Sample texel centres: the cube's corners are the first and last texel.
  vec3 uvw = c * ((uSize - 1.0) / uSize) + 0.5 / uSize;
  outColor = vec4(texture(uLut, uvw).rgb, 1.0);
}`;

export interface LutGrader {
  // draw renders the video's current frame, graded, onto the canvas. It
  // returns whether a frame was drawn (no size yet or a GL error: false).
  draw(video: HTMLVideoElement): boolean;
  dispose(): void;
}

function compile(gl: WebGL2RenderingContext, type: number, source: string): WebGLShader {
  const shader = gl.createShader(type);
  if (!shader) throw new Error("could not create shader");
  gl.shaderSource(shader, source);
  gl.compileShader(shader);
  if (!gl.getShaderParameter(shader, gl.COMPILE_STATUS)) {
    throw new Error(`shader: ${gl.getShaderInfoLog(shader) ?? "compile failed"}`);
  }
  return shader;
}

// createLutGrader sets the canvas up for grading with lut. It throws when the
// browser has no WebGL2 or the shaders don't build; the caller then plays the
// plain video.
export function createLutGrader(canvas: HTMLCanvasElement, lut: CubeLut): LutGrader {
  const gl = canvas.getContext("webgl2", { alpha: false, antialias: false, premultipliedAlpha: false });
  if (!gl) throw new Error("WebGL2 is not available");

  const program = gl.createProgram();
  if (!program) throw new Error("could not create program");
  gl.attachShader(program, compile(gl, gl.VERTEX_SHADER, VERTEX));
  gl.attachShader(program, compile(gl, gl.FRAGMENT_SHADER, FRAGMENT));
  gl.linkProgram(program);
  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) {
    throw new Error(`program: ${gl.getProgramInfoLog(program) ?? "link failed"}`);
  }
  gl.useProgram(program);

  const lutTexture = gl.createTexture();
  gl.activeTexture(gl.TEXTURE1);
  gl.bindTexture(gl.TEXTURE_3D, lutTexture);
  gl.texParameteri(gl.TEXTURE_3D, gl.TEXTURE_MIN_FILTER, gl.LINEAR);
  gl.texParameteri(gl.TEXTURE_3D, gl.TEXTURE_MAG_FILTER, gl.LINEAR);
  gl.texParameteri(gl.TEXTURE_3D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
  gl.texParameteri(gl.TEXTURE_3D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
  gl.texParameteri(gl.TEXTURE_3D, gl.TEXTURE_WRAP_R, gl.CLAMP_TO_EDGE);
  // RGBA16F is filterable in every WebGL2; RGB32F needs an extension.
  gl.texImage3D(gl.TEXTURE_3D, 0, gl.RGBA16F, lut.size, lut.size, lut.size, 0, gl.RGBA, gl.FLOAT, lut.data);

  const videoTexture = gl.createTexture();
  gl.activeTexture(gl.TEXTURE0);
  gl.bindTexture(gl.TEXTURE_2D, videoTexture);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
  gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);

  gl.uniform1i(gl.getUniformLocation(program, "uVideo"), 0);
  gl.uniform1i(gl.getUniformLocation(program, "uLut"), 1);
  gl.uniform3fv(gl.getUniformLocation(program, "uDomainMin"), lut.domainMin);
  gl.uniform3fv(gl.getUniformLocation(program, "uDomainMax"), lut.domainMax);
  gl.uniform1f(gl.getUniformLocation(program, "uSize"), lut.size);
  const vao = gl.createVertexArray();
  gl.bindVertexArray(vao);

  return {
    draw(video) {
      const w = video.videoWidth;
      const h = video.videoHeight;
      if (!w || !h) return false;
      if (canvas.width !== w || canvas.height !== h) {
        canvas.width = w;
        canvas.height = h;
      }
      gl.viewport(0, 0, w, h);
      gl.activeTexture(gl.TEXTURE0);
      gl.bindTexture(gl.TEXTURE_2D, videoTexture);
      gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, video);
      gl.drawArrays(gl.TRIANGLES, 0, 3);
      return gl.getError() === gl.NO_ERROR;
    },
    dispose() {
      gl.deleteTexture(lutTexture);
      gl.deleteTexture(videoTexture);
      gl.deleteVertexArray(vao);
      gl.deleteProgram(program);
    },
  };
}
