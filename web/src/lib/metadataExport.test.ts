import { describe, expect, it } from "vitest";
import {
  MAX_EXPORT_IDS_LENGTH,
  MAX_EXPORT_SELECTION,
  metadataExportUrl,
  selectionFitsExport,
} from "./metadataExport";

describe("metadataExportUrl", () => {
  it("encodes the asset list's filters and omits paging", () => {
    const url = metadataExportUrl("csv", {
      tag: "seagull",
      minRating: 4,
      label: "Red",
      hdr: "hlg",
      fps: "29.97",
      capturedFrom: "2025-06-01T00:00:00.000Z",
      sort: "name_asc",
      limit: 50,
      offset: 100,
    });
    expect(url.startsWith("/api/v1/export/metadata.csv?")).toBe(true);
    expect(url).toContain("tag=seagull");
    expect(url).toContain("minRating=4");
    expect(url).toContain("label=Red");
    expect(url).toContain("hdr=hlg");
    expect(url).toContain("fps=29.97");
    expect(url).toContain("capturedFrom=2025-06-01T00%3A00%3A00.000Z");
    expect(url).toContain("sort=name_asc");
    expect(url).not.toContain("limit=");
    expect(url).not.toContain("offset=");
  });

  it("omits the implicit newest sort, like the asset list does", () => {
    expect(metadataExportUrl("zip", { sort: "newest" })).toBe("/api/v1/export/metadata.zip");
    expect(metadataExportUrl("zip", { smart: "red car", sort: "newest" })).toContain("sort=newest");
  });

  it("sends a selection instead of the filters", () => {
    const url = metadataExportUrl("zip", { ids: [7, 3], tag: "seagull" });
    expect(url).toBe("/api/v1/export/metadata.zip?ids=7%2C3");
  });

  it("falls back to the filter when the selection is empty", () => {
    expect(metadataExportUrl("csv", { ids: [], tag: "seagull" })).toBe("/api/v1/export/metadata.csv?tag=seagull");
  });
});

describe("selectionFitsExport", () => {
  // 818 nine-digit ids and commas make 8179 characters; the last id has `digits` digits.
  const withLastId = (digits: number) => [
    ...Array.from({ length: 818 }, (_, i) => 100000000 + i),
    10 ** (digits - 1),
  ];

  it("accepts exactly MAX_EXPORT_SELECTION ids whose list fits", () => {
    expect(selectionFitsExport(Array.from({ length: MAX_EXPORT_SELECTION }, (_, i) => i + 1))).toBe(true);
  });

  it("rejects more than MAX_EXPORT_SELECTION ids", () => {
    expect(selectionFitsExport(Array.from({ length: MAX_EXPORT_SELECTION + 1 }, (_, i) => i + 1))).toBe(false);
  });

  it("accepts a joined list of exactly MAX_EXPORT_IDS_LENGTH characters", () => {
    const ids = withLastId(12);
    expect(ids.join(",").length).toBe(MAX_EXPORT_IDS_LENGTH);
    expect(selectionFitsExport(ids)).toBe(true);
  });

  it("rejects a joined list one character over MAX_EXPORT_IDS_LENGTH", () => {
    const ids = withLastId(13);
    expect(ids.join(",").length).toBe(MAX_EXPORT_IDS_LENGTH + 1);
    expect(selectionFitsExport(ids)).toBe(false);
  });
});
