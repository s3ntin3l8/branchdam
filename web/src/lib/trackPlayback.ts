import type { TrackPoint } from "../api/types";

export interface InterpolatedTrackPoint {
  tMs: number;
  lat: number;
  lon: number;
  yaw?: number;
}

export interface PixelPoint {
  x: number;
  y: number;
}

const HEADING_ARROW_INTERVAL_MS = 5000;
const HEADING_ARROW_MIN_PX = 24;

/**
 * Shortest-arc linear interpolation between two angles in degrees,
 * returning a value in [0, 360).
 */
export function interpolateAngleDeg(a: number, b: number, t: number): number {
  const diff = ((((b - a) % 360) + 540) % 360) - 180;
  return (((a + diff * t) % 360) + 360) % 360;
}

function normalizeDeg(deg: number): number {
  return ((deg % 360) + 360) % 360;
}

/**
 * Interpolate lat, lon, and optional yaw along a sorted TrackPoint array at tMs,
 * clamping to the first point before start and the last point after end.
 */
export function interpolateTrackPoint(
  points: TrackPoint[],
  tMs: number,
): InterpolatedTrackPoint | null {
  if (points.length === 0) return null;

  const first = points[0];
  if (points.length === 1 || tMs <= first.tMs) {
    return {
      tMs: first.tMs,
      lat: first.lat,
      lon: first.lon,
      yaw: first.yaw != null && Number.isFinite(first.yaw) ? normalizeDeg(first.yaw) : undefined,
    };
  }

  const last = points[points.length - 1];
  if (tMs >= last.tMs) {
    return {
      tMs: last.tMs,
      lat: last.lat,
      lon: last.lon,
      yaw: last.yaw != null && Number.isFinite(last.yaw) ? normalizeDeg(last.yaw) : undefined,
    };
  }

  // Binary search for the rightmost point with tMs <= target.
  let lo = 0;
  let hi = points.length - 1;
  while (lo + 1 < hi) {
    const mid = (lo + hi) >> 1;
    if (points[mid].tMs <= tMs) lo = mid;
    else hi = mid;
  }

  const a = points[lo];
  const b = points[hi];
  const span = b.tMs - a.tMs;
  const alpha = span > 0 ? (tMs - a.tMs) / span : 0;

  const aYaw = a.yaw != null && Number.isFinite(a.yaw) ? a.yaw : undefined;
  const bYaw = b.yaw != null && Number.isFinite(b.yaw) ? b.yaw : undefined;
  let yaw: number | undefined;
  if (aYaw !== undefined && bYaw !== undefined) {
    yaw = interpolateAngleDeg(aYaw, bYaw, alpha);
  } else if (aYaw !== undefined || bYaw !== undefined) {
    yaw = normalizeDeg((aYaw ?? bYaw)!);
  }

  return {
    tMs,
    lat: a.lat + (b.lat - a.lat) * alpha,
    lon: a.lon + (b.lon - a.lon) * alpha,
    yaw,
  };
}

/**
 * Pick track points for heading arrows: at least 5 seconds of flight apart
 * and never closer than 24 px on screen.
 */
export function selectHeadingArrows(
  points: TrackPoint[],
  toPixel?: (lat: number, lon: number) => PixelPoint,
): TrackPoint[] {
  const arrows: TrackPoint[] = [];
  let lastTimeMs = -Infinity;
  let lastPixel: PixelPoint | null = null;

  for (const pt of points) {
    if (pt.yaw == null || !Number.isFinite(pt.yaw)) continue;
    if (pt.tMs - lastTimeMs < HEADING_ARROW_INTERVAL_MS) continue;

    let px: PixelPoint | null = null;
    if (toPixel) {
      px = toPixel(pt.lat, pt.lon);
      if (lastPixel && Math.hypot(px.x - lastPixel.x, px.y - lastPixel.y) < HEADING_ARROW_MIN_PX) {
        continue;
      }
    }

    arrows.push(pt);
    lastTimeMs = pt.tMs;
    lastPixel = px;
  }

  return arrows;
}

/**
 * Find the TrackPoint nearest to a target lat/lon (or pixel coordinate if
 * toPixel and maxPx are provided). Returns null if no point is within maxPx.
 */
export function findNearestTrackPoint(
  points: TrackPoint[],
  targetLat: number,
  targetLon: number,
  options?: {
    toPixel?: (lat: number, lon: number) => PixelPoint;
    maxPx?: number;
  },
): TrackPoint | null {
  if (points.length === 0) return null;

  const toPixel = options?.toPixel;
  if (toPixel) {
    const targetPx = toPixel(targetLat, targetLon);
    let best: TrackPoint | null = null;
    let bestDistSq = Infinity;
    for (const pt of points) {
      const px = toPixel(pt.lat, pt.lon);
      const dx = px.x - targetPx.x;
      const dy = px.y - targetPx.y;
      const distSq = dx * dx + dy * dy;
      if (distSq < bestDistSq) {
        bestDistSq = distSq;
        best = pt;
      }
    }
    if (options?.maxPx != null && bestDistSq > options.maxPx * options.maxPx) {
      return null;
    }
    return best;
  }

  let best: TrackPoint = points[0];
  let bestDistSq = Infinity;
  for (const pt of points) {
    const dLat = pt.lat - targetLat;
    const dLon = pt.lon - targetLon;
    const distSq = dLat * dLat + dLon * dLon;
    if (distSq < bestDistSq) {
      bestDistSq = distSq;
      best = pt;
    }
  }
  return best;
}

/**
 * Find the TrackPoint closest in time to tMs.
 */
export function findNearestPointByTime(points: TrackPoint[], tMs: number): TrackPoint | null {
  if (points.length === 0) return null;
  if (tMs <= points[0].tMs) return points[0];
  const last = points[points.length - 1];
  if (tMs >= last.tMs) return last;

  let lo = 0;
  let hi = points.length - 1;
  while (lo + 1 < hi) {
    const mid = (lo + hi) >> 1;
    if (points[mid].tMs <= tMs) lo = mid;
    else hi = mid;
  }
  return Math.abs(tMs - points[lo].tMs) <= Math.abs(points[hi].tMs - tMs) ? points[lo] : points[hi];
}
