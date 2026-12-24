import { describe, expect, it } from "vitest";
import type { Asset } from "../api/types";
import { streamVersion } from "./streamVersion";

const asset = (fields: Partial<Asset>) => fields as Asset;

describe("streamVersion", () => {
  it("joins the hash, generation version and regeneration stamp", () => {
    expect(streamVersion(asset({ fullHash: "abc", thumbVersion: "1", thumbUpdatedAt: 100 }))).toBe("abc-1-100");
  });

  it("falls back to the fast hash and omits what is missing", () => {
    expect(streamVersion(asset({ fastHash: "f00" }))).toBe("f00");
    expect(streamVersion(asset({}))).toBeUndefined();
  });
});
