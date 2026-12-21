import { afterEach, describe, expect, it } from "vitest";
import { compactDateRange, dateButtonLabel, DATE_PRESETS, localDayFromInstant, localDayString, presetRange } from "./dateRange";

describe("dateRange presets", () => {
  const originalTZ = process.env.TZ;
  afterEach(() => {
    process.env.TZ = originalTZ;
  });

  it("computes every preset from a fixed local now", () => {
    // 23:59 local: a local-calendar calculation must not roll to the next day.
    const now = new Date(2026, 2, 8, 23, 59);
    expect(presetRange("today", now)).toEqual({ from: "2026-03-08", to: "2026-03-08" });
    expect(presetRange("yesterday", now)).toEqual({ from: "2026-03-07", to: "2026-03-07" });
    expect(presetRange("last7", now)).toEqual({ from: "2026-03-02", to: "2026-03-08" });
    expect(presetRange("last30", now)).toEqual({ from: "2026-02-07", to: "2026-03-08" });
    expect(presetRange("thisYear", now)).toEqual({ from: "2026-01-01", to: "2026-12-31" });
    expect(presetRange("lastYear", now)).toEqual({ from: "2025-01-01", to: "2025-12-31" });
    expect(DATE_PRESETS.map((p) => p.label)).toEqual([
      "Today",
      "Yesterday",
      "Last 7 days",
      "Last 30 days",
      "This year",
      "Last year",
    ]);
  });

  it("keeps a date near midnight on its local calendar day", () => {
    const late = new Date(2026, 11, 31, 23, 59, 59);
    expect(presetRange("today", late)).toEqual({ from: "2026-12-31", to: "2026-12-31" });
    expect(presetRange("yesterday", late)).toEqual({ from: "2026-12-30", to: "2026-12-30" });
    expect(presetRange("last7", late)).toEqual({ from: "2026-12-25", to: "2026-12-31" });
    expect(presetRange("last30", late)).toEqual({ from: "2026-12-02", to: "2026-12-31" });
    expect(presetRange("thisYear", late)).toEqual({ from: "2026-01-01", to: "2026-12-31" });
    expect(presetRange("lastYear", late)).toEqual({ from: "2025-01-01", to: "2025-12-31" });
  });

  it("spans a DST change day in local time", () => {
    // 2026-03-08 is the US spring-forward day (02:00 local does not exist).
    process.env.TZ = "America/New_York";
    const d = new Date(2026, 2, 8, 23, 30);
    expect(d.getTimezoneOffset()).toBe(240);
    expect(new Date(2026, 2, 2, 12).getTimezoneOffset()).toBe(300);
    expect(localDayString(d)).toBe("2026-03-08");
    expect(presetRange("last7", d)).toEqual({ from: "2026-03-02", to: "2026-03-08" });
    expect(presetRange("last30", d)).toEqual({ from: "2026-02-07", to: "2026-03-08" });
    expect(presetRange("yesterday", d)).toEqual({ from: "2026-03-07", to: "2026-03-07" });
  });

  it("maps an RFC 3339 instant to its local day", () => {
    process.env.TZ = "America/New_York";
    expect(localDayFromInstant("2026-03-09T02:30:00Z")).toBe("2026-03-08");
    expect(localDayFromInstant("not-a-date")).toBe("");
  });
});

describe("compact date labels", () => {
  it("words a whole month, a partial month, an open end and a single day", () => {
    expect(compactDateRange("2024-06-01", "2024-06-30")).toBe("Jun 2024");
    expect(compactDateRange("2024-06-03", "2024-06-17")).toBe("3 – 17 Jun 2024");
    expect(compactDateRange("2025-03-01", "")).toBe("Since 1 Mar 2025");
    expect(compactDateRange("", "2024-06-30")).toBe("Until 30 Jun 2024");
    expect(compactDateRange("2025-03-01", "2025-03-01")).toBe("1 Mar 2025");
  });

  it("words ranges across months, years and a whole year", () => {
    expect(compactDateRange("2024-06-03", "2024-07-17")).toBe("3 Jun – 17 Jul 2024");
    expect(compactDateRange("2024-12-03", "2025-01-17")).toBe("3 Dec 2024 – 17 Jan 2025");
    expect(compactDateRange("2026-01-01", "2026-12-31")).toBe("2026");
    expect(compactDateRange("2024-02-01", "2024-02-29")).toBe("Feb 2024");
  });

  it("shows Any date when unset and prefixes Added when the added field is in use", () => {
    expect(dateButtonLabel("captured", "", "")).toBe("Any date");
    expect(dateButtonLabel("added", "", "")).toBe("Any date");
    expect(dateButtonLabel("captured", "2024-06-01", "2024-06-30")).toBe("Jun 2024");
    expect(dateButtonLabel("added", "2024-06-01", "2024-06-30")).toBe("Added: Jun 2024");
  });
});
