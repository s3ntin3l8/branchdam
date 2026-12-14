import { describe, expect, it } from "vitest";
import type { TrackPoint } from "../api/types";
import {
  findNearestPointByTime,
  findNearestTrackPoint,
  interpolateAngleDeg,
  interpolateTrackPoint,
  selectHeadingArrows,
} from "./trackPlayback";

describe("interpolateAngleDeg", () => {
  it("interpolates across the 360/0 wrap-around via the shortest path", () => {
    expect(interpolateAngleDeg(350, 10, 0.5)).toBeCloseTo(0, 6);
    expect(interpolateAngleDeg(350, 10, 0.25)).toBeCloseTo(355, 6);
    expect(interpolateAngleDeg(350, 10, 0.75)).toBeCloseTo(5, 6);
  });

  it("interpolates in the reverse direction across 0", () => {
    expect(interpolateAngleDeg(10, 350, 0.5)).toBeCloseTo(0, 6);
    expect(interpolateAngleDeg(10, 350, 0.25)).toBeCloseTo(5, 6);
    expect(interpolateAngleDeg(10, 350, 0.75)).toBeCloseTo(355, 6);
  });

  it("interpolates normally without wrap-around", () => {
    expect(interpolateAngleDeg(90, 180, 0.5)).toBeCloseTo(135, 6);
  });
});

describe("interpolateTrackPoint", () => {
  const points: TrackPoint[] = [
    { tMs: 1000, lat: 46.5, lon: 12.1, yaw: 350 },
    { tMs: 3000, lat: 46.7, lon: 12.3, yaw: 10 },
    { tMs: 5000, lat: 46.9, lon: 12.5, yaw: 90 },
  ];

  it("returns null for an empty track", () => {
    expect(interpolateTrackPoint([], 1000)).toBeNull();
  });

  it("clamps before the first point", () => {
    expect(interpolateTrackPoint(points, 0)).toEqual({
      tMs: 1000,
      lat: 46.5,
      lon: 12.1,
      yaw: 350,
    });
  });

  it("clamps after the last point", () => {
    expect(interpolateTrackPoint(points, 10000)).toEqual({
      tMs: 5000,
      lat: 46.9,
      lon: 12.5,
      yaw: 90,
    });
  });

  it("interpolates position and yaw between two points including 350 -> 10 wrap-around", () => {
    const mid = interpolateTrackPoint(points, 2000);
    expect(mid).not.toBeNull();
    expect(mid!.lat).toBeCloseTo(46.6, 6);
    expect(mid!.lon).toBeCloseTo(12.2, 6);
    expect(mid!.yaw).toBeCloseTo(0, 6);

    const quarter = interpolateTrackPoint(points, 1500);
    expect(quarter!.lat).toBeCloseTo(46.55, 6);
    expect(quarter!.lon).toBeCloseTo(12.15, 6);
    expect(quarter!.yaw).toBeCloseTo(355, 6);
  });

  it("omits yaw when points do not carry yaw", () => {
    const noYaw: TrackPoint[] = [
      { tMs: 0, lat: 46.5, lon: 12.1 },
      { tMs: 2000, lat: 46.7, lon: 12.3 },
    ];
    const mid = interpolateTrackPoint(noYaw, 1000);
    expect(mid).toEqual({
      tMs: 1000,
      lat: 46.6,
      lon: 12.2,
      yaw: undefined,
    });
  });
});

describe("selectHeadingArrows", () => {
  it("selects arrows at least 5s apart and at least 24px apart", () => {
    const points: TrackPoint[] = [
      { tMs: 0, lat: 0, lon: 0, yaw: 0 },
      { tMs: 3000, lat: 0, lon: 1, yaw: 45 }, // < 5s
      { tMs: 5000, lat: 0, lon: 0.1, yaw: 90 }, // >= 5s, but only 10px away
      { tMs: 10000, lat: 0, lon: 0.5, yaw: 180 }, // >= 5s and 50px away
    ];
    const arrows = selectHeadingArrows(points, (_lat, lon) => ({ x: lon * 100, y: 0 }));
    expect(arrows.map((p) => p.tMs)).toEqual([0, 10000]);
  });

  it("skips points without yaw", () => {
    const points: TrackPoint[] = [
      { tMs: 0, lat: 0, lon: 0 },
      { tMs: 5000, lat: 0, lon: 1 },
    ];
    expect(selectHeadingArrows(points)).toEqual([]);
  });
});

describe("findNearestTrackPoint & findNearestPointByTime", () => {
  const points: TrackPoint[] = [
    { tMs: 0, lat: 46.5, lon: 12.1 },
    { tMs: 2000, lat: 46.6, lon: 12.2 },
    { tMs: 4000, lat: 46.7, lon: 12.3 },
  ];

  it("returns null when outside maxPx", () => {
    const toPixel = (lat: number, lon: number) => ({ x: lon * 100, y: lat * 100 });
    expect(findNearestTrackPoint(points, 47.5, 13.5, { toPixel, maxPx: 24 })).toBeNull();
  });

  it("returns the nearest point when within maxPx", () => {
    const toPixel = (lat: number, lon: number) => ({ x: lon * 100, y: lat * 100 });
    expect(findNearestTrackPoint(points, 46.61, 12.21, { toPixel, maxPx: 24 })?.tMs).toBe(2000);
  });

  it("finds the nearest point by time", () => {
    expect(findNearestPointByTime(points, 900)?.tMs).toBe(0);
    expect(findNearestPointByTime(points, 1200)?.tMs).toBe(2000);
    expect(findNearestPointByTime(points, 9000)?.tMs).toBe(4000);
  });
});
