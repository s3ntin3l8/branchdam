import { describe, expect, it } from "vitest";
import type { Asset } from "../api/types";
import { thumbnailVersion } from "./thumbnailVersion";

const asset = (fields: Partial<Asset>) => fields as Asset;

describe("thumbnailVersion", () => {
  it("changes when the thumbnail is regenerated", () => {
    expect(thumbnailVersion(asset({ fullHash: "abc", thumbVersion: "1" }))).toBe("abc-1");
    expect(thumbnailVersion(asset({ fullHash: "abc", thumbVersion: "1;edge=1024" }))).toBe("abc-1;edge=1024");
  });

  it("falls back to the fast hash and omits what is missing", () => {
    expect(thumbnailVersion(asset({ fastHash: "f00" }))).toBe("f00");
    expect(thumbnailVersion(asset({}))).toBeUndefined();
  });
});
