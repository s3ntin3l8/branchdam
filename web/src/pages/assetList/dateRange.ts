// The Date filter's presets and compact labels. Everything here works in
// the browser's local calendar days (YYYY-MM-DD): a day picked in the URL
// becomes an instant only through localDayStart at the API boundary.
const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

export type DatePreset = "today" | "yesterday" | "last7" | "last30" | "thisYear" | "lastYear";

export const DATE_PRESETS: { id: DatePreset; label: string }[] = [
  { id: "today", label: "Today" },
  { id: "yesterday", label: "Yesterday" },
  { id: "last7", label: "Last 7 days" },
  { id: "last30", label: "Last 30 days" },
  { id: "thisYear", label: "This year" },
  { id: "lastYear", label: "Last year" },
];

export type DateFilterMode = "captured" | "added";

// localDayString formats a Date's local calendar day as YYYY-MM-DD.
export function localDayString(date: Date): string {
  const month = String(date.getMonth() + 1).padStart(2, "0");
  const day = String(date.getDate()).padStart(2, "0");
  return `${date.getFullYear()}-${month}-${day}`;
}

// localDayFromInstant maps an RFC 3339 instant (Latest ingest sets these)
// to the local day it falls on.
export function localDayFromInstant(raw: string): string {
  const ms = Date.parse(raw);
  if (Number.isNaN(ms)) return "";
  return localDayString(new Date(ms));
}

// presetRange turns a preset into inclusive local YYYY-MM-DD days. Day
// arithmetic goes through the local Date constructor (never UTC or
// 86_400_000 ms steps), so month lengths and DST changes stay correct.
export function presetRange(preset: DatePreset, now: Date = new Date()): { from: string; to: string } {
  const year = now.getFullYear();
  const month = now.getMonth();
  const date = now.getDate();
  // Noon keeps the calendar fields stable on days where local midnight
  // does not exist (a DST transition at 00:00).
  const day = (offset: number) => localDayString(new Date(year, month, date + offset, 12));
  switch (preset) {
    case "today":
      return { from: day(0), to: day(0) };
    case "yesterday":
      return { from: day(-1), to: day(-1) };
    case "last7":
      return { from: day(-6), to: day(0) };
    case "last30":
      return { from: day(-29), to: day(0) };
    case "thisYear":
      return { from: `${year}-01-01`, to: `${year}-12-31` };
    case "lastYear":
      return { from: `${year - 1}-01-01`, to: `${year - 1}-12-31` };
  }
}

interface DayParts {
  year: number;
  month: number;
  date: number;
}

function parseDay(day: string): DayParts | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day);
  if (!m) return null;
  const year = Number(m[1]);
  const month = Number(m[2]);
  const date = Number(m[3]);
  const check = new Date(year, month - 1, date, 12);
  if (check.getFullYear() !== year || check.getMonth() !== month - 1 || check.getDate() !== date) return null;
  return { year, month, date };
}

function daysInMonth(year: number, month: number): number {
  return new Date(year, month, 0, 12).getDate();
}

// compactDateRange words a day range as the Date button and the epic's
// examples do: "Jun 2024", "3 – 17 Jun 2024", "Since 1 Mar 2025".
export function compactDateRange(from: string, to: string): string {
  const a = parseDay(from);
  const b = parseDay(to);
  const single = (p: DayParts) => `${p.date} ${MONTHS[p.month - 1]} ${p.year}`;
  if (!a && !b) return "";
  if (a && !b) return `Since ${single(a)}`;
  if (!a && b) return `Until ${single(b)}`;
  if (!a || !b) return "";
  if (from === to) return single(a);
  if (a.year === b.year) {
    if (a.month === b.month) {
      if (a.date === 1 && b.date === daysInMonth(a.year, a.month)) {
        return `${MONTHS[a.month - 1]} ${a.year}`;
      }
      return `${a.date} – ${b.date} ${MONTHS[a.month - 1]} ${a.year}`;
    }
    if (a.month === 1 && a.date === 1 && b.month === 12 && b.date === 31) return `${a.year}`;
    return `${a.date} ${MONTHS[a.month - 1]} – ${b.date} ${MONTHS[b.month - 1]} ${a.year}`;
  }
  return `${single(a)} – ${single(b)}`;
}

export function dateButtonLabel(mode: DateFilterMode, from: string, to: string): string {
  const range = compactDateRange(from, to);
  if (!range) return "Any date";
  return mode === "added" ? `Added: ${range}` : range;
}
