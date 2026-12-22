import type { Asset, AssetSort } from "../../api/types";
import { localDayStart } from "../../lib/fileMetadata";
import type { FilterKey } from "./filterDefs";

// The server's whitelist (internal/httpapi's ListAssetsInput.Sort). A
// ?sort= outside it falls back to "newest" here instead of a 422.
export const SORT_OPTIONS: { value: AssetSort; label: string }[] = [
  { value: "newest", label: "Newest first" },
  { value: "relevance", label: "Relevance" },
  { value: "name_asc", label: "File name (A-Z)" },
  { value: "name_desc", label: "File name (Z-A)" },
  { value: "created_desc", label: "Indexed (newest)" },
  { value: "created_asc", label: "Indexed (oldest)" },
  { value: "captured_desc", label: "Captured (newest)" },
  { value: "captured_asc", label: "Captured (oldest)" },
  { value: "size_desc", label: "Size (largest)" },
  { value: "size_asc", label: "Size (smallest)" },
  { value: "camera_asc", label: "Camera (A-Z)" },
  { value: "camera_desc", label: "Camera (Z-A)" },
  { value: "quality", label: "Best quality first" },
];

export const SECTION_SORT_HINT = "Each section is ordered newest capture first";
export const SECTIONS_OFF_HINT = "Sections are off while results are ordered by relevance";

export const QUALITY_THRESHOLDS = [40, 60, 80];

// The colour labels Lightroom and Bridge write to XMP:Label. A file can
// carry any other string; the select keeps an unknown ?label= as an option.
export const LABEL_OPTIONS = ["Red", "Yellow", "Green", "Blue", "Purple"];

// The dynamic range classes ffprobe:hdr records (docs/schema.md "Video
// production fields").
export const HDR_OPTIONS: { value: string; label: string }[] = [
  { value: "pq", label: "HDR (PQ)" },
  { value: "hlg", label: "HDR (HLG)" },
  { value: "none", label: "SDR" },
];

// Camera-recorded colour profiles (internal:color_profile).
export const COLOR_PROFILE_OPTIONS: { value: string; label: string }[] = [
  { value: "log", label: "Log (needs LUT)" },
  { value: "hlg", label: "HLG" },
  { value: "normal", label: "Standard" },
];

export const ORIENTATION_OPTIONS: { value: string; label: string }[] = [
  { value: "landscape", label: "Landscape" },
  { value: "portrait", label: "Portrait" },
  { value: "square", label: "Square" },
];

// Common frame rates. The server matches ffprobe:fps at 2 decimals; a
// ?fps= outside this list (a link from an asset's own rate) is kept as an
// extra option.
export const FPS_OPTIONS = ["23.976", "24", "25", "29.97", "30", "50", "59.94", "60"];

export function sameFps(a: string, b: string): boolean {
  return Math.round(Number(a) * 100) === Math.round(Number(b) * 100);
}

// canTrash reports whether a row may be trashed, individually or as part of
// the bulk selection. ARCHIVED/TRASHED rows are already out (they offer
// Restore instead), and a MISSING row's file is gone from its recorded
// path, so there is nothing for Trash to move -- the row is kept per
// invariant 1 and relinks itself if the file reappears.
export function canTrash(a: Asset): boolean {
  return a.lifecycleState !== "ARCHIVED" && a.lifecycleState !== "TRASHED" && a.lifecycleState !== "MISSING";
}

export const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

// capturedLabel words the capture range of the chip: "2–25 Aug",
// "28 Jul – 3 Aug", "from 2 Aug". Both days are valid YYYY-MM-DD or empty;
// the year is shown only when it is not the current one.
export function capturedLabel(from: string, to: string): string {
  const thisYear = new Date().getFullYear();
  const parts = (day: string) => {
    const [year, month, date] = day.split("-").map(Number);
    return { year, month: MONTHS[month - 1], date };
  };
  const text = (day: string, withYear: boolean) => {
    const { year, month, date } = parts(day);
    return `${date} ${month}${withYear ? ` ${year}` : ""}`;
  };
  const single = (day: string) => text(day, parts(day).year !== thisYear);
  if (!from) return `until ${single(to)}`;
  if (!to) return `from ${single(from)}`;
  if (from === to) return single(from);
  const a = parts(from);
  const b = parts(to);
  if (a.year !== b.year) return `${text(from, true)} – ${text(to, true)}`;
  if (a.month === b.month && from < to) return `${a.date}–${single(to)}`;
  return `${text(from, false)} – ${single(to)}`;
}

export function isISOInstant(raw: string): boolean {
  return raw.includes("T") && !Number.isNaN(Date.parse(raw));
}

export function formatAddedInstant(d: Date, withYear: boolean): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getDate()} ${MONTHS[d.getMonth()]}${withYear ? ` ${d.getFullYear()}` : ""} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export function addedChipLabel(from: string, to: string): string {
  if ((!from || localDayStart(from)) && (!to || localDayStart(to))) {
    return `Added: ${capturedLabel(from, to)}`;
  }
  const thisYear = new Date().getFullYear();
  const fromMs = from ? Date.parse(from) : NaN;
  const toMs = to ? Date.parse(to) : NaN;
  const fromDate = !Number.isNaN(fromMs) ? new Date(fromMs) : undefined;
  const toDate = !Number.isNaN(toMs)
    ? new Date(fromDate && toMs > fromMs ? toMs - 1000 : toMs)
    : undefined;
  const fmt = (d: Date) => formatAddedInstant(d, d.getFullYear() !== thisYear);
  if (fromDate && toDate) return `Added ${fmt(fromDate)} – ${fmt(toDate)}`;
  if (fromDate) return `Added from ${fmt(fromDate)}`;
  if (toDate) return `Added until ${fmt(toDate)}`;
  return "Added";
}

// One active filter of the list, shown as a removable (and, when editable,
// clickable) chip. `updates` is what its ✕ hands to updateFilters.
export interface ActiveFilter {
  key: FilterKey;
  name: string;
  text: string;
  updates: Record<string, null>;
  editable?: boolean;
}

export const MEDIA_TYPE_OPTIONS = [
  { value: "", label: "All" },
  { value: "photo", label: "Photos" },
  { value: "video", label: "Videos" },
  { value: "audio", label: "Audio" },
  { value: "timelapse", label: "Timelapses" },
  { value: "panorama", label: "Panoramas" },
] as const;

export const DURATION_FIELDS = [
  { key: "minDuration", label: "Min length" },
  { key: "maxDuration", label: "Max length" },
] as const;
