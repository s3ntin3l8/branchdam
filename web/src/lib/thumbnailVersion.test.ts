import { describe, expect, it } from "vitest";
import cases from "./thumbnailVersion.cases.json";
import { thumbnailVersion } from "./thumbnailVersion";

describe("thumbnailVersion", () => {
  // internal/httpapi/thumbnail_cache_test.go runs the same cases against the server's match.
  // The cases are asset-shaped: the hashes and thumbVersion must not leak into the version.
  it.each(cases)("builds the server's version for stamp $thumbUpdatedAt", ({ version, ...asset }) => {
    expect(thumbnailVersion(asset)).toBe(version || undefined);
  });

  it("is undefined without a thumbnail", () => {
    expect(thumbnailVersion({})).toBeUndefined();
    expect(thumbnailVersion(undefined)).toBeUndefined();
  });
});
