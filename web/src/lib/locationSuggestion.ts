import type { LocationSuggestion } from "../api/types";
import type { ContextPoint } from "./locationPin";

// The points of the two clips an interpolated suggestion lies between, read
// from the evidence the backend stored with it. Empty for a nearest-clip
// suggestion or when the evidence has no points.
export function suggestionContextPoints(suggestion: LocationSuggestion): ContextPoint[] {
  if (suggestion.mode !== "interpolated") return [];
  let parsed: unknown;
  try {
    parsed = JSON.parse(suggestion.evidenceJson);
  } catch {
    return [];
  }
  if (typeof parsed !== "object" || parsed === null) return [];
  const out: ContextPoint[] = [];
  for (const key of ["before", "after"] as const) {
    const p = (parsed as Record<string, unknown>)[key];
    if (typeof p !== "object" || p === null) continue;
    const { lat, lon } = p as Record<string, unknown>;
    if (typeof lat === "number" && typeof lon === "number") out.push({ lat, lon });
  }
  return out;
}

// "12 min before" / "8 min after": how long a clip was shot before or after
// the asset the location is proposed for. Empty when either time is unknown.
export function formatRelativeCapture(assetUnix?: number, clipUnix?: number, side: "before" | "after" = "before"): string {
  if (assetUnix === undefined || clipUnix === undefined) return "";
  const abs = Math.abs(assetUnix - clipUnix);
  let amount: string;
  if (abs < 60) amount = `${abs} s`;
  else if (abs < 3600) amount = `${Math.round(abs / 60)} min`;
  else amount = `${Math.round(abs / 360) / 10} h`;
  return `${amount} ${side}`;
}
