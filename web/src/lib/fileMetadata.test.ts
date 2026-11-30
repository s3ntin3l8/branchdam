import { describe, expect, it } from "vitest";
import { localDayStart, parseKeywords, summarizeFileMetadata } from "./fileMetadata";

describe("localDayStart", () => {
  it("returns the local midnight of the day as an instant", () => {
    const got = localDayStart("2025-06-01");
    expect(got).toBe(new Date(2025, 5, 1).toISOString());
    expect(localDayStart("2025-06-30", 1)).toBe(new Date(2025, 6, 1).toISOString());
  });
  it("rejects malformed days", () => {
    expect(localDayStart("June 1")).toBeUndefined();
    expect(localDayStart("")).toBeUndefined();
    expect(localDayStart("2025-13-01")).toBeUndefined();
    expect(localDayStart("2025-02-30")).toBeUndefined();
    expect(localDayStart("2024-02-29")).toBe(new Date(2024, 1, 29).toISOString());
  });
});

describe("parseKeywords", () => {
  it("splits the JSON form and keeps a scalar", () => {
    expect(parseKeywords('["seagull","old town"]')).toEqual(["seagull", "old town"]);
    expect(parseKeywords("lighthouse")).toEqual(["lighthouse"]);
  });
  it("drops the legacy bracket form", () => {
    expect(parseKeywords("[seagull old town]")).toEqual([]);
  });
});

describe("summarizeFileMetadata", () => {
  it("collects rating, label and de-duplicated keywords", () => {
    expect(
      summarizeFileMetadata([
        { key: "XMP:Rating", value: "4" },
        { key: "XMP:Label", value: "Red" },
        { key: "XMP:Subject", value: '["Lisbon","tram"]' },
        { key: "XMP:HierarchicalSubject", value: '["Places|Portugal|Lisbon","Things|Boat"]' },
        { key: "EXIF:Make", value: "Fujifilm" },
      ])
    ).toEqual({ rating: 4, label: "Red", keywords: ["Lisbon", "tram", "Boat"] });
  });
  it("is empty without rows", () => {
    expect(summarizeFileMetadata([])).toEqual({ rating: null, label: "", keywords: [] });
  });
});
