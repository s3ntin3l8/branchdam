import { describe, expect, it } from "vitest";
import { captureTimeTitle, formatCaptureTime, formatUtcOffset, isValidTimeZone, wallTimeInZone, wallTimeToRfc3339 } from "./captureTime";

// 2026-08-07 22:22:42 UTC, which is 05:22:42 on 8 Aug at UTC+7.
const EPOCH = Date.UTC(2026, 7, 7, 22, 22, 42) / 1000;
const opts: Intl.DateTimeFormatOptions = { dateStyle: "medium", timeStyle: "medium" };

// What the wall clock reads at an offset, formatted in UTC.
const wall = (offsetMin: number) =>
  new Date((EPOCH + offsetMin * 60) * 1000).toLocaleString(undefined, { ...opts, timeZone: "UTC" });

describe("formatUtcOffset", () => {
  it.each([
    [420, "UTC+7"],
    [-180, "UTC-3"],
    [330, "UTC+5:30"],
    [-210, "UTC-3:30"],
    [345, "UTC+5:45"],
    [0, "UTC"],
  ])("renders %i minutes as %s", (min, label) => {
    expect(formatUtcOffset(min)).toBe(label);
  });
});

describe("formatCaptureTime", () => {
  it("shows the local time at a positive offset", () => {
    const out = formatCaptureTime(EPOCH, 420, opts);
    expect(out).toBe(`${wall(420)} (UTC+7)`);
    expect(out).toMatch(/5:22:42/);
  });

  it("shows the local time at a negative offset", () => {
    const out = formatCaptureTime(EPOCH, -300, opts);
    expect(out).toBe(`${wall(-300)} (UTC-5)`);
    expect(out).toMatch(/5:22:42 PM|17:22:42/);
  });

  it("handles half-hour offsets", () => {
    const out = formatCaptureTime(EPOCH, 330, opts);
    expect(out).toBe(`${wall(330)} (UTC+5:30)`);
    expect(out).toMatch(/3:52:42/);
  });

  it("crosses midnight relative to UTC", () => {
    // 22:22 UTC on the 7th is already the 8th at UTC+7, still the 7th at UTC-5.
    expect(formatCaptureTime(EPOCH, 420, opts)).toContain("8");
    expect(formatCaptureTime(EPOCH, 420, opts)).not.toBe(formatCaptureTime(EPOCH, 0, opts));
    expect(wall(420)).not.toBe(wall(-300));
    expect(new Date((EPOCH + 420 * 60) * 1000).getUTCDate()).toBe(8);
    expect(new Date((EPOCH - 300 * 60) * 1000).getUTCDate()).toBe(7);
  });

  it("is the old browser-zone output without an offset", () => {
    expect(formatCaptureTime(EPOCH, undefined)).toBe(new Date(EPOCH * 1000).toLocaleString());
    expect(formatCaptureTime(EPOCH, undefined, opts)).toBe(new Date(EPOCH * 1000).toLocaleString(undefined, opts));
    expect(formatCaptureTime(EPOCH, undefined)).not.toContain("UTC");
  });

  it("treats a zero offset as known", () => {
    expect(formatCaptureTime(EPOCH, 0, opts)).toBe(`${wall(0)} (UTC)`);
  });
});

describe("captureTimeTitle", () => {
  it("only names the place of capture when the offset is known", () => {
    expect(captureTimeTitle(420)).toMatch(/place of capture/i);
    expect(captureTimeTitle(0)).toMatch(/place of capture/i);
    expect(captureTimeTitle(undefined)).toBeUndefined();
  });
});

describe("wall time in a zone", () => {
  it.each([
    ["2024-05-06T07:08:09", "Europe/Berlin", "2024-05-06T07:08:09+02:00"],
    ["2024-01-06T07:08", "Europe/Berlin", "2024-01-06T07:08:00+01:00"],
    ["2024-05-06T07:08:09", "UTC", "2024-05-06T07:08:09+00:00"],
    ["2024-05-06T07:08:09", "Asia/Kolkata", "2024-05-06T07:08:09+05:30"],
    ["2024-05-06T07:08:09", "America/St_Johns", "2024-05-06T07:08:09-02:30"],
    // The hour 02:00-03:00 on 2024-03-31 does not exist in Berlin.
    ["2024-03-31T02:30:00", "Europe/Berlin", "2024-03-31T02:30:00+02:00"],
    // 02:30 happens twice on 2024-10-27 in Berlin; either is a real instant, and
    // the later (winter) one is always the one chosen.
    ["2024-10-27T02:30:00", "Europe/Berlin", "2024-10-27T02:30:00+01:00"],
  ])("%s in %s is %s", (wallTime, zone, want) => {
    expect(wallTimeToRfc3339(wallTime, zone)).toBe(want);
  });

  it("rejects what is not a date and time or a zone", () => {
    expect(wallTimeToRfc3339("", "UTC")).toBeUndefined();
    expect(wallTimeToRfc3339("2024-05-06", "UTC")).toBeUndefined();
    expect(wallTimeToRfc3339("2024-05-06T07:08:09", "Mars/Olympus")).toBeUndefined();
    expect(isValidTimeZone("Europe/Berlin")).toBe(true);
    expect(isValidTimeZone("Mars/Olympus")).toBe(false);
  });

  it("round-trips an instant through a zone's wall clock", () => {
    const epoch = Date.UTC(2026, 7, 7, 22, 22, 42) / 1000;
    const wall = wallTimeInZone(epoch, "Asia/Tokyo");
    expect(wall).toBe("2026-08-08T07:22:42");
    expect(Date.parse(wallTimeToRfc3339(wall, "Asia/Tokyo")!) / 1000).toBe(epoch);
  });
});
