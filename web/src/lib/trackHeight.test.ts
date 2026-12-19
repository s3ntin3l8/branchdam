import { describe, expect, it } from "vitest";
import type { TrackPoint } from "../api/types";
import { heightAtTime, takeoffPoint, trackHeights } from "./trackHeight";

const pt = (tMs: number, extra: Partial<TrackPoint> = {}): TrackPoint => ({ tMs, lat: 46.5, lon: 12.1, ...extra });

describe("trackHeights", () => {
  it("is the take-off ground elevation plus altRel, including a descent below take-off", () => {
    const points = [pt(0, { altRel: 0 }), pt(1000, { altRel: 120 }), pt(2000, { altRel: -35 })];
    expect(trackHeights(points, 1800)).toEqual([1800, 1920, 1765]);
  });

  it("takes the take-off from the first point that has altRel, not the first point", () => {
    const points = [pt(0), pt(1000, { altRel: 0 }), pt(2000, { altRel: 10 })];
    expect(takeoffPoint(points)).toBe(points[1]);
    // A point without altRel keeps the height of the one before it; leading ones take the first known.
    expect(trackHeights(points, 500)).toEqual([500, 500, 510]);
  });

  it("prefers altRel over altAbs when both exist", () => {
    const points = [pt(0, { altRel: 0, altAbs: 3000 }), pt(1000, { altRel: 50, altAbs: 3050 })];
    expect(trackHeights(points, 200)).toEqual([200, 250]);
  });

  it("falls back to altAbs only when no point has altRel, clamped at sea level", () => {
    const points = [pt(0, { altAbs: 2400 }), pt(1000, { altAbs: -12 }), pt(2000, { altAbs: 2500 })];
    expect(trackHeights(points, null)).toEqual([2400, 0, 2500]);
    expect(trackHeights(points, 999)).toEqual([2400, 0, 2500]);
  });

  it("is null without any altitude, without points, or with altRel but an unknown take-off elevation", () => {
    expect(trackHeights([pt(0), pt(1000)], 100)).toBeNull();
    expect(trackHeights([], 100)).toBeNull();
    expect(trackHeights([pt(0, { altRel: 0 })], null)).toBeNull();
    expect(trackHeights([pt(0, { altRel: 0 })], Number.NaN)).toBeNull();
  });
});

describe("heightAtTime", () => {
  const points = [pt(0), pt(1000), pt(3000)];
  const heights = [100, 200, 0];
  it("interpolates between the surrounding points and clamps at the ends", () => {
    expect(heightAtTime(points, heights, -5)).toBe(100);
    expect(heightAtTime(points, heights, 500)).toBe(150);
    expect(heightAtTime(points, heights, 2000)).toBe(100);
    expect(heightAtTime(points, heights, 9000)).toBe(0);
  });
  it("is null for mismatched input", () => {
    expect(heightAtTime(points, [1], 0)).toBeNull();
    expect(heightAtTime([], [], 0)).toBeNull();
  });
});
