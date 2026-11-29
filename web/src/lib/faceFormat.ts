// Display helpers of the face recognition UI (docs/people.md).

/** m:ss of a clip offset in milliseconds. */
export function formatFaceTime(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  return `${Math.floor(total / 60)}:${String(total % 60).padStart(2, "0")}`;
}

/** The span a face is on screen ("0:04–0:12"), or "" for a still (no span). */
export function faceTimeRange(firstMs: number, lastMs: number): string {
  if (lastMs > firstMs) return `${formatFaceTime(firstMs)}–${formatFaceTime(lastMs)}`;
  if (firstMs > 0) return formatFaceTime(firstMs);
  return "";
}

/** A person's display name; the API sends "" for an unnamed person. */
export function personLabel(name?: string): string {
  return name ? name : "Unnamed";
}
