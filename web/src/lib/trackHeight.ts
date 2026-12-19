import type { TrackPoint } from "../api/types";

/** The first point with a relative altitude: where the drone took off. */
export function takeoffPoint(points: TrackPoint[]): TrackPoint | undefined {
  return points.find((p) => Number.isFinite(p.altRel));
}

/**
 * The height above sea level at which each track point is drawn on 3D terrain,
 * in metres, aligned with `points`.
 *
 * `altRel` (metres above the take-off point) is the reliable altitude, so a
 * point's height is the ground elevation at take-off plus its `altRel`; a
 * negative `altRel` (flying down a valley) goes below the take-off ground. A
 * point without `altRel` keeps the height of the one before it (the first
 * ones take the first known height). Only a track with no `altRel` at all
 * falls back to the barometric/GPS `altAbs`, clamped at sea level because some
 * flights report negative values.
 *
 * Returns null when no height can be derived: no altitude at all, or `altRel`
 * but an unknown take-off elevation (the terrain has not loaded).
 */
export function trackHeights(points: TrackPoint[], takeoffGroundM: number | null): number[] | null {
  if (points.length === 0) return null;
  const hasRel = points.some((p) => Number.isFinite(p.altRel));
  let raw: Array<number | null>;
  if (hasRel) {
    if (takeoffGroundM == null || !Number.isFinite(takeoffGroundM)) return null;
    raw = points.map((p) => (Number.isFinite(p.altRel) ? takeoffGroundM + (p.altRel as number) : null));
  } else if (points.some((p) => Number.isFinite(p.altAbs))) {
    raw = points.map((p) => (Number.isFinite(p.altAbs) ? Math.max(0, p.altAbs as number) : null));
  } else {
    return null;
  }
  const firstKnown = raw.find((h): h is number => h != null) as number;
  let last = firstKnown;
  return raw.map((h) => {
    if (h != null) last = h;
    return last;
  });
}

/** The height at `tMs`, interpolated between the two points around it (clamped to the ends). */
export function heightAtTime(points: TrackPoint[], heights: number[], tMs: number): number | null {
  if (points.length === 0 || heights.length !== points.length) return null;
  if (tMs <= points[0].tMs) return heights[0];
  const last = points.length - 1;
  if (tMs >= points[last].tMs) return heights[last];
  let i = 0;
  while (i < last - 1 && points[i + 1].tMs <= tMs) i++;
  const span = points[i + 1].tMs - points[i].tMs;
  const t = span > 0 ? (tMs - points[i].tMs) / span : 0;
  return heights[i] + (heights[i + 1] - heights[i]) * t;
}
