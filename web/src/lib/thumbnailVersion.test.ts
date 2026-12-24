import { describe, expect, it } from "vitest";
import cases from "./thumbnailVersion.cases.json";
import { thumbnailVersion } from "./thumbnailVersion";

describe("thumbnailVersion", () => {
  // internal/httpapi/thumbnail_cache_test.go runs the same cases against the server's match.
  it.each(cases)("builds the server's version for stamp $thumbUpdatedAt", ({ thumbUpdatedAt, version }) => {
    expect(thumbnailVersion({ thumbUpdatedAt })).toBe(version || undefined);
  });

  it("is undefined without a thumbnail", () => {
    expect(thumbnailVersion({})).toBeUndefined();
    expect(thumbnailVersion(undefined)).toBeUndefined();
  });
});
