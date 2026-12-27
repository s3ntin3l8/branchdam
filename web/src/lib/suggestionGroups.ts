import type { LocationSuggestion } from "../api/types";
import { hasCaptureOffset } from "./captureTime";
import type { ContextPoint } from "./locationPin";

// A shoot under review: the location suggestions of files taken on one day
// at one place.
export interface SuggestionGroup {
  key: string;
  // The capture day at the place of capture as YYYY-MM-DD, "" when undated.
  day: string;
  // In capture order.
  suggestions: LocationSuggestion[];
  // The longest capture-time gap between a file and its closest GPS clip,
  // in seconds; undefined when a gap is unknown.
  largestGapSeconds?: number;
}

const pad = (v: number) => String(v).padStart(2, "0");

// captureOffset is the UTC offset a suggestion's capture time is read with:
// the file's own, else that of the GPS clip shot around the same time.
export function captureOffset(s: LocationSuggestion): number | undefined {
  return s.node.captureUtcOffsetMin ?? s.basisNode.captureUtcOffsetMin;
}

// captureDay is the calendar day of a capture on the clock at the place of
// capture, or the browser's when that offset is unknown.
function captureDay(s: LocationSuggestion): string {
  const { capturedAtUnix } = s.node;
  const captureUtcOffsetMin = captureOffset(s);
  if (!capturedAtUnix) return "";
  if (hasCaptureOffset(captureUtcOffsetMin)) {
    return new Date((capturedAtUnix + captureUtcOffsetMin * 60) * 1000).toISOString().slice(0, 10);
  }
  const d = new Date(capturedAtUnix * 1000);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

// placeKey names the place of a suggestion. Points without a city are told
// apart by a grid of about 10 km, so two remote places are not one shoot.
function placeKey(s: LocationSuggestion): string {
  if (s.city) return `${s.countryCode || s.country}/${s.city}`;
  return `${s.lat.toFixed(1)},${s.lon.toFixed(1)}`;
}

// groupSuggestions sorts suggestions into shoots, the latest day first and
// the larger shoot first within a day.
export function groupSuggestions(suggestions: LocationSuggestion[]): SuggestionGroup[] {
  const byKey = new Map<string, SuggestionGroup>();
  for (const s of suggestions) {
    const day = captureDay(s);
    const key = `${day}|${placeKey(s)}`;
    const group = byKey.get(key);
    if (group) group.suggestions.push(s);
    else byKey.set(key, { key, day, suggestions: [s] });
  }
  const groups = [...byKey.values()];
  for (const g of groups) {
    g.suggestions.sort((a, b) => (a.node.capturedAtUnix ?? 0) - (b.node.capturedAtUnix ?? 0) || a.id - b.id);
    const gaps = g.suggestions.map((s) => s.captureDeltaSeconds);
    if (gaps.every((gap) => gap !== undefined)) g.largestGapSeconds = Math.max(...gaps);
  }
  return groups.sort(
    (a, b) =>
      b.day.localeCompare(a.day) || b.suggestions.length - a.suggestions.length || a.key.localeCompare(b.key),
  );
}

// groupPoints are the distinct suggested points of a group at about 10 m, the
// most common one first. Beyond `limit` it keeps the outermost points and an
// even sample of the others, so the map still shows the whole extent.
export function groupPoints(suggestions: LocationSuggestion[], limit = 60): ContextPoint[] {
  const counts = new Map<string, { point: ContextPoint; n: number }>();
  for (const { lat, lon } of suggestions) {
    const key = `${lat.toFixed(4)},${lon.toFixed(4)}`;
    const seen = counts.get(key);
    if (seen) seen.n++;
    else counts.set(key, { point: { lat, lon }, n: 1 });
  }
  const points = [...counts.values()].sort((a, b) => b.n - a.n).map((c) => c.point);
  if (points.length <= limit) return points;
  const outermost = (["lat", "lon"] as const).flatMap((axis) => {
    const sorted = [...points].sort((a, b) => a[axis] - b[axis]);
    return [sorted[0], sorted[sorted.length - 1]];
  });
  const picked = new Set([points[0], ...outermost]);
  const step = points.length / (limit - picked.size);
  for (let i = 0; i < points.length && picked.size < limit; i += step) picked.add(points[Math.floor(i)]);
  return [...picked];
}
