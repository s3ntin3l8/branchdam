// Capture times at the place of capture. An asset carrying captureUtcOffsetMin
// (minutes east of UTC at the place and moment of capture) shows the local
// wall-clock time there plus the offset; without one, the browser zone, as
// before.

export const CAPTURE_LOCAL_TITLE = "Local time at the place of capture";

// formatUtcOffset renders minutes east of UTC as "UTC+7", "UTC-3:30" or "UTC".
export function formatUtcOffset(offsetMin: number): string {
  if (offsetMin === 0) return "UTC";
  const sign = offsetMin < 0 ? "-" : "+";
  const abs = Math.abs(offsetMin);
  const h = Math.floor(abs / 60);
  const m = abs % 60;
  return `UTC${sign}${h}${m ? `:${String(m).padStart(2, "0")}` : ""}`;
}

export function hasCaptureOffset(offsetMin?: number): offsetMin is number {
  return typeof offsetMin === "number" && Number.isFinite(offsetMin);
}

const defaultOptions: Intl.DateTimeFormatOptions = {};

// formatCaptureTime formats a capture instant (unix seconds). Without an
// offset it is exactly date.toLocaleString(undefined, options).
export function formatCaptureTime(
  epoch: number,
  offsetMin?: number,
  options: Intl.DateTimeFormatOptions = defaultOptions,
): string {
  if (!hasCaptureOffset(offsetMin)) return new Date(epoch * 1000).toLocaleString(undefined, options);
  const shifted = new Date((epoch + offsetMin * 60) * 1000);
  return `${shifted.toLocaleString(undefined, { ...options, timeZone: "UTC" })} (${formatUtcOffset(offsetMin)})`;
}

// captureTimeTitle is the accessible text for a time shown by formatCaptureTime.
export function captureTimeTitle(offsetMin?: number): string | undefined {
  return hasCaptureOffset(offsetMin) ? CAPTURE_LOCAL_TITLE : undefined;
}
