export function hasPosition(lat?: number | null, lon?: number | null): lat is number {
  return typeof lat === "number" && typeof lon === "number" && Number.isFinite(lat) && Number.isFinite(lon);
}

// Dragging or clicking past the antimeridian yields longitudes outside ±180.
export function normalizePick(lat: number, lon: number): [number, number] {
  return [Math.max(-90, Math.min(90, lat)), ((((lon + 180) % 360) + 360) % 360) - 180];
}

export type PinVariant = "set" | "suggested";

export function pinSvg(variant: PinVariant): string {
  return variant === "suggested"
    ? `<svg aria-hidden="true" width="28" height="36" viewBox="0 0 28 36" fill="none"><path d="M14 1C7 1 2 6.2 2 12.8 2 21.5 14 35 14 35s12-13.5 12-22.2C26 6.2 21 1 14 1Z" fill="#dbeafe" fill-opacity="0.9" stroke="#1d4ed8" stroke-width="2.5" stroke-dasharray="4 3"/><circle cx="14" cy="13" r="4.5" fill="#1d4ed8"/></svg>`
    : `<svg aria-hidden="true" width="28" height="36" viewBox="0 0 28 36" fill="none"><path d="M14 1C7 1 2 6.2 2 12.8 2 21.5 14 35 14 35s12-13.5 12-22.2C26 6.2 21 1 14 1Z" fill="#f97316" stroke="#9a3412" stroke-width="2"/><circle cx="14" cy="13" r="4.5" fill="#fff7ed"/></svg>`;
}

export function pinTitle(variant: PinVariant): string {
  return variant === "suggested" ? "Suggested location pin (drag to move)" : "Location pin (drag to move)";
}

/** A point the map shows for context (a clip a suggestion was estimated from), apart from the pin. */
export interface ContextPoint {
  lat: number;
  lon: number;
}

export function contextDotSvg(): string {
  return `<svg aria-hidden="true" width="14" height="14" viewBox="0 0 14 14" fill="none"><circle cx="7" cy="7" r="5" fill="#10b981" stroke="#064e3b" stroke-width="2"/></svg>`;
}

/** A stable key for a list of context points, so effects do not rerun on a new array of the same points. */
export function contextPointsKey(points?: ContextPoint[]): string {
  return (points ?? []).map((p) => `${p.lat},${p.lon}`).join(";");
}
