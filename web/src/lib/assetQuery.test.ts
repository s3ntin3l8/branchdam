import { describe, expect, it } from "vitest";
import { parseAssetFilterParams } from "./assetQuery";
import { localDayStart } from "./fileMetadata";

describe("parseAssetFilterParams", () => {
  it("parses clock and unit durations like the asset list", () => {
    const got = parseAssetFilterParams(new URLSearchParams("minDuration=1:30&maxDuration=5m"));
    expect(got.minDuration).toBe(90);
    expect(got.maxDuration).toBe(300);
  });

  it("drops invalid duration ranges", () => {
    const got = parseAssetFilterParams(new URLSearchParams("minDuration=5m&maxDuration=30s"));
    expect(got.minDuration).toBeUndefined();
    expect(got.maxDuration).toBeUndefined();
  });

  it("converts bare-day capturedFrom and capturedTo using localDayStart", () => {
    const got = parseAssetFilterParams(new URLSearchParams("capturedFrom=2026-09-01&capturedTo=2026-09-02"));
    expect(got.capturedFrom).toBe(localDayStart("2026-09-01"));
    expect(got.capturedTo).toBe(localDayStart("2026-09-02", 1));
  });

  it("preserves RFC 3339 capturedFrom and capturedTo instants", () => {
    const got = parseAssetFilterParams(
      new URLSearchParams("capturedFrom=2026-09-01T00:00:00Z&capturedTo=2026-10-01T00:00:00Z"),
    );
    expect(got.capturedFrom).toBe("2026-09-01T00:00:00Z");
    expect(got.capturedTo).toBe("2026-10-01T00:00:00Z");
  });

  it("ignores invalid hdr, fps, mediaType, minRating and minQuality", () => {
    const got = parseAssetFilterParams(
      new URLSearchParams("hdr=bogus&fps=1e3&mediaType=bogus&minRating=9&minQuality=101"),
    );
    expect(got).toEqual({});
  });

  it("accepts valid hdr and fps", () => {
    const got = parseAssetFilterParams(new URLSearchParams("hdr=pq&fps=29.97"));
    expect(got.hdr).toBe("pq");
    expect(got.fps).toBe("29.97");
  });
});
