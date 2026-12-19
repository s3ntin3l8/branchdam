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

// isValidTimeZone reports whether the browser knows an IANA zone name.
export function isValidTimeZone(zone: string): boolean {
  if (!zone) return false;
  try {
    new Intl.DateTimeFormat(undefined, { timeZone: zone });
    return true;
  } catch {
    return false;
  }
}

export function browserTimeZone(): string {
  return new Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
}

// zoneOffsetMinutes is the zone's offset (minutes east of UTC) at an instant.
function zoneOffsetMinutes(utcMs: number, zone: string): number {
  const parts = new Intl.DateTimeFormat("en-US", {
    timeZone: zone, hourCycle: "h23", year: "numeric", month: "numeric", day: "numeric",
    hour: "numeric", minute: "numeric", second: "numeric",
  }).formatToParts(new Date(Math.floor(utcMs / 1000) * 1000));
  const n = (type: string) => Number(parts.find((p) => p.type === type)?.value);
  const wallAsUtc = Date.UTC(n("year"), n("month") - 1, n("day"), n("hour"), n("minute"), n("second"));
  return Math.round((wallAsUtc - Math.floor(utcMs / 1000) * 1000) / 60000);
}

const pad = (v: number, width = 2) => String(v).padStart(width, "0");

// wallTimeInZone renders an instant (unix seconds) as "YYYY-MM-DDTHH:mm:ss" on
// the wall clock of a zone, the value a datetime-local input takes.
export function wallTimeInZone(epoch: number, zone: string): string {
  const shifted = new Date((epoch + zoneOffsetMinutes(epoch * 1000, zone) * 60) * 1000);
  return `${pad(shifted.getUTCFullYear(), 4)}-${pad(shifted.getUTCMonth() + 1)}-${pad(shifted.getUTCDate())}`
    + `T${pad(shifted.getUTCHours())}:${pad(shifted.getUTCMinutes())}:${pad(shifted.getUTCSeconds())}`;
}

// wallTimeToRfc3339 turns a datetime-local value read on a zone's wall clock
// into an RFC 3339 time with that zone's offset at that moment. A wall time a
// zone skips (the hour a clock springs forward) lands on the offset after the
// gap. Returns undefined for a value that is not a date and time.
export function wallTimeToRfc3339(wall: string, zone: string): string | undefined {
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?$/.exec(wall);
  if (!m || !isValidTimeZone(zone)) return undefined;
  const [year, month, day, hour, minute, second] = [m[1], m[2], m[3], m[4], m[5], m[6] ?? "0"].map(Number);
  const wallAsUtc = Date.UTC(year, month - 1, day, hour, minute, second);
  if (!Number.isFinite(wallAsUtc)) return undefined;
  const first = zoneOffsetMinutes(wallAsUtc, zone);
  let offset = zoneOffsetMinutes(wallAsUtc - first * 60000, zone);
  if (offset !== first) offset = zoneOffsetMinutes(wallAsUtc - offset * 60000, zone);
  const abs = Math.abs(offset);
  const sign = offset < 0 ? "-" : "+";
  return `${pad(year, 4)}-${m[2]}-${m[3]}T${m[4]}:${m[5]}:${pad(second)}${sign}${pad(Math.floor(abs / 60))}:${pad(abs % 60)}`;
}
