import { describe, expect, it } from "vitest";
import type { TrackPoint } from "../api/types";
import {
  buildCurtain,
  buildRibbon,
  buildTrack3D,
  CURTAIN_FLOATS_PER_VERTEX,
  RIBBON_FLOATS_PER_VERTEX,
  sampleIndices,
  mapboxCameraMatrix,
  toMercator,
  translateMatrix,
} from "./track3d";

describe("toMercator", () => {
  it("matches web mercator for the origin and the date line", () => {
    const o = toMercator(0, 0, 0);
    expect(o.x).toBeCloseTo(0.5, 12);
    expect(o.y).toBeCloseTo(0.5, 12);
    expect(toMercator(-180, 0, 0).x).toBe(0);
  });
  it("scales height by the circumference at the latitude", () => {
    const eq = toMercator(0, 0, 1000).z;
    const north = toMercator(0, 60, 1000).z;
    expect(eq).toBeCloseTo(1000 / 40030173.6, 9);
    expect(north / eq).toBeCloseTo(2, 3);
  });
});

describe("sampleIndices", () => {
  it("keeps short tracks whole and spreads long ones including both ends", () => {
    expect(sampleIndices(3, 10)).toEqual([0, 1, 2]);
    const idx = sampleIndices(10_000, 600);
    expect(idx).toHaveLength(600);
    expect(idx[0]).toBe(0);
    expect(idx.at(-1)).toBe(9999);
  });
});

describe("geometry", () => {
  it("builds two triangles per segment", () => {
    const path = new Float32Array([0, 0, 0, 1, 0, 0, 1, 1, 0]);
    expect(buildRibbon(path)).toHaveLength(2 * 6 * RIBBON_FLOATS_PER_VERTEX);
    expect(buildCurtain(path, new Float32Array(9))).toHaveLength(2 * 6 * CURTAIN_FLOATS_PER_VERTEX);
    expect(buildRibbon(new Float32Array(3))).toHaveLength(0);
  });
  it("builds a track relative to its first point", () => {
    const points: TrackPoint[] = [
      { tMs: 0, lat: 46.5, lon: 12.1 },
      { tMs: 1000, lat: 46.51, lon: 12.11 },
    ];
    const g = buildTrack3D(points, [2000, 2100], () => 1900);
    expect(g).not.toBeNull();
    expect(Array.from(g!.path.subarray(0, 2))).toEqual([0, 0]);
    // The curtain's top is higher than its ground.
    expect(g!.path[2]).toBeGreaterThan(g!.ground[2]);
    // Heights stay in metres (MapLibre's camera matrix scales z itself).
    expect([g!.path[2], g!.ground[2]]).toEqual([2000, 1900]);
    expect(buildTrack3D(points.slice(0, 1), [1], () => 0)).toBeNull();
  });
  it("translates a matrix in double precision", () => {
    const identity = [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1];
    expect(translateMatrix(identity, 0.25, 0.5).slice(12)).toEqual([0.25, 0.5, 0, 1]);
  });
});

describe("mapboxCameraMatrix", () => {
  it("turns Mapbox's mercator-unit matrix into the world-pixel one", () => {
    // Identity in Mapbox's units: x, y and z (mercator units) pass through to clip space.
    const identity = [1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1];
    const scale = 512 * 2 ** 10;
    const equator = mapboxCameraMatrix(identity, scale, 0.5);
    expect(equator[0]).toBeCloseTo(1 / scale, 15);
    expect(equator[5]).toBeCloseTo(1 / scale, 15);
    // One metre at the equator is 1 / 40075016.69 of the mercator square.
    expect(equator[10]).toBeCloseTo(1 / 40075016.68557849, 15);
    expect(equator[15]).toBe(1);
    // At 60 degrees north a metre is twice as many mercator units.
    const y60 = 0.5 - Math.log(Math.tan(Math.PI / 4 + (60 * Math.PI) / 360)) / (2 * Math.PI);
    expect(mapboxCameraMatrix(identity, scale, y60)[10]).toBeCloseTo(2 / 40075016.68557849, 14);
  });
});
