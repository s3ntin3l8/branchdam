import { describe, expect, it } from "vitest";
import { captureTimeTitle, formatCaptureTime, formatUtcOffset } from "./captureTime";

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
