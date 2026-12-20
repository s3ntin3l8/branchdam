import type { TrackPoint } from "../api/types";

// Geometry for the 3D flight path: web-mercator positions with real heights,
// relative to an origin so float32 vertices stay precise at street zoom. x and y are
// mercator units; z is metres, which is what MapLibre's camera matrix takes.

const EARTH_CIRCUMFERENCE_M = 2 * Math.PI * 6371008.8;
/** The 3D geometry keeps at most this many samples of a track. */
export const MAX_3D_SAMPLES = 600;

export interface Mercator {
  x: number;
  y: number;
  /** Height in mercator units (the same scale as x and y). */
  z: number;
}

/** What MapLibre's MercatorCoordinate.fromLngLat gives for a position and a height in metres. */
export function toMercator(lon: number, lat: number, heightM: number): Mercator {
  const latRad = (lat * Math.PI) / 180;
  return {
    x: (180 + lon) / 360,
    y: (180 - (180 / Math.PI) * Math.log(Math.tan(Math.PI / 4 + (lat * Math.PI) / 360))) / 360,
    z: heightM / (EARTH_CIRCUMFERENCE_M * Math.cos(latRad)),
  };
}

/** Indices of at most `max` points, evenly spread and always including the first and last. */
export function sampleIndices(count: number, max = MAX_3D_SAMPLES): number[] {
  if (count <= max) return Array.from({ length: count }, (_, i) => i);
  const out: number[] = [];
  for (let k = 0; k < max; k++) out.push(Math.round((k * (count - 1)) / (max - 1)));
  return out;
}

/** A ribbon corner is (t, side): t picks the segment's start or end, side the left or right edge. */
const RIBBON_CORNERS = [
  [0, -1],
  [0, 1],
  [1, -1],
  [1, -1],
  [0, 1],
  [1, 1],
];
export const RIBBON_FLOATS_PER_VERTEX = 8;

/**
 * Vertices (start xyz, end xyz, corner t and side) of a polyline as screen-space
 * ribbons: two triangles per segment, widened in the vertex shader.
 */
export function buildRibbon(path: Float32Array): Float32Array {
  const n = path.length / 3;
  if (n < 2) return new Float32Array(0);
  const out = new Float32Array((n - 1) * 6 * RIBBON_FLOATS_PER_VERTEX);
  let o = 0;
  for (let i = 0; i < n - 1; i++) {
    for (const [t, side] of RIBBON_CORNERS) {
      out.set(path.subarray(i * 3, i * 3 + 3), o);
      out.set(path.subarray(i * 3 + 3, i * 3 + 6), o + 3);
      out[o + 6] = t;
      out[o + 7] = side;
      o += RIBBON_FLOATS_PER_VERTEX;
    }
  }
  return out;
}

export const CURTAIN_FLOATS_PER_VERTEX = 4;

/** Vertices (xyz, then 1 at the flight height and 0 at the ground) of the wall under a path. */
export function buildCurtain(top: Float32Array, ground: Float32Array): Float32Array {
  const n = top.length / 3;
  if (n < 2 || ground.length !== top.length) return new Float32Array(0);
  const out = new Float32Array((n - 1) * 6 * CURTAIN_FLOATS_PER_VERTEX);
  let o = 0;
  const put = (src: Float32Array, i: number, v: number) => {
    out.set(src.subarray(i * 3, i * 3 + 3), o);
    out[o + 3] = v;
    o += CURTAIN_FLOATS_PER_VERTEX;
  };
  for (let i = 0; i < n - 1; i++) {
    put(top, i, 1);
    put(top, i + 1, 1);
    put(ground, i, 0);
    put(ground, i, 0);
    put(top, i + 1, 1);
    put(ground, i + 1, 0);
  }
  return out;
}

export interface Track3DGeometry {
  /** Mercator x and y of the origin every position is relative to. */
  origin: [number, number];
  /** Positions of the flight path (x and y relative to the origin in mercator units, z in metres). */
  path: Float32Array;
  /** The same lon/lat on the ground. */
  ground: Float32Array;
  ribbon: Float32Array;
  shadow: Float32Array;
  curtain: Float32Array;
}

/**
 * The 3D flight path from track points, the height of each (see trackHeights)
 * and a ground elevation lookup for the curtain and the shadow line.
 */
export function buildTrack3D(
  points: TrackPoint[],
  heights: number[],
  groundAt: (lon: number, lat: number) => number,
): Track3DGeometry | null {
  const idx = sampleIndices(points.length);
  if (idx.length < 2 || heights.length !== points.length) return null;
  const first = toMercator(points[idx[0]].lon, points[idx[0]].lat, 0);
  const path = new Float32Array(idx.length * 3);
  const ground = new Float32Array(idx.length * 3);
  idx.forEach((pi, k) => {
    const p = points[pi];
    const top = toMercator(p.lon, p.lat, heights[pi]);
    const groundM = groundAt(p.lon, p.lat);
    const bottom = toMercator(p.lon, p.lat, 0);
    path.set([top.x - first.x, top.y - first.y, heights[pi]], k * 3);
    ground.set([bottom.x - first.x, bottom.y - first.y, groundM], k * 3);
  });
  return {
    origin: [first.x, first.y],
    path,
    ground,
    ribbon: buildRibbon(path),
    shadow: buildRibbon(ground),
    curtain: buildCurtain(path, ground),
  };
}

/** `m` (column-major 4x4) times a translation by (x, y, 0), in double precision. */
export function translateMatrix(m: ArrayLike<number>, x: number, y: number): number[] {
  const out = Array.from(m);
  for (let r = 0; r < 4; r++) out[12 + r] = m[r] * x + m[4 + r] * y + m[12 + r];
  return out;
}

/**
 * Mapbox GL's custom-layer matrix, rewritten to the camera matrix MapLibre
 * hands a custom layer. Mapbox's takes mercator units on all three axes
 * (heights as `metres * meterInMercatorCoordinateUnits`); MapLibre's takes
 * world pixels (the mercator square scaled by `scale`) for x and y and metres
 * for z, which is what the 3D flight path's vertices and shaders use. So the
 * first two columns shrink by `scale` and the third turns metres into mercator
 * units at the latitude of mercator `originY`.
 */
export function mapboxCameraMatrix(m: ArrayLike<number>, scale: number, originY: number): number[] {
  const lat = Math.atan(Math.sinh(Math.PI * (1 - 2 * originY)));
  const metreInMercator = 1 / (40075016.68557849 * Math.cos(lat));
  const out = Array.from(m);
  for (let r = 0; r < 4; r++) {
    out[r] = m[r] / scale;
    out[4 + r] = m[4 + r] / scale;
    out[8 + r] = m[8 + r] * metreInMercator;
  }
  return out;
}
