import { describe, expect, it } from "vitest";
import type { Asset, AssetGroup } from "../api/types";
import { foldVersionsIntoSections, placeVersions, spliceVersions } from "./stackTiles";

const a = (id: number) => ({ id, fileName: `f${id}` }) as Asset;
const group = (key: string, offset: number, count: number) => ({ key, label: key, offset, count }) as AssetGroup;

describe("spliceVersions", () => {
  it("puts the versions after their root and skips ones the list holds", () => {
    const out = spliceVersions([a(1), a(2), a(3)], new Map([[1, [a(10), a(3)]]]));
    expect(out.map((x) => x.id)).toEqual([1, 10, 2, 3]);
  });
  it("shows a version two open roots return once, under the first", () => {
    const out = spliceVersions([a(1), a(2)], new Map([[1, [a(10)]], [2, [a(10), a(11)]]]));
    expect(out.map((x) => x.id)).toEqual([1, 10, 2, 11]);
  });
  it("returns the list itself when nothing is open", () => {
    const list = [a(1)];
    expect(spliceVersions(list, new Map())).toBe(list);
  });
});

describe("foldVersionsIntoSections", () => {
  const groups = [group("d1", 0, 2), group("d2", 2, 2)];
  const assets = new Map([[0, a(1)], [1, a(2)], [2, a(3)], [3, a(4)]]);
  const folded = foldVersionsIntoSections(groups, assets, new Map([[1, [a(10), a(11)]], [4, [a(12)]]]));

  it("grows the group and moves the ones after it", () => {
    expect(folded.groups.map((g) => [g.key, g.offset, g.count])).toEqual([["d1", 0, 4], ["d2", 4, 3]]);
    expect([...folded.assets].map(([at, x]) => [at, x.id])).toEqual([[0, 1], [1, 10], [2, 11], [3, 2], [4, 3], [5, 4], [6, 12]]);
  });
  it("places a version two open roots return once", () => {
    const f = foldVersionsIntoSections(groups, assets, new Map([[1, [a(10)]], [2, [a(10)]]]));
    expect([...f.assets].filter(([, x]) => x.id === 10)).toHaveLength(1);
    expect(f.groups.map((g) => g.count)).toEqual([3, 2]);
  });
  it("leaves a version listed in another section where the list put it", () => {
    const g = [group("d1", 0, 1), group("d2", 1, 1)];
    const f = foldVersionsIntoSections(g, new Map([[0, a(1)], [1, a(11)]]), new Map([[1, [a(11)]]]));
    expect([...f.assets].map(([, x]) => x.id)).toEqual([1, 11]);
    expect(f.groups.map((x) => x.count)).toEqual([1, 1]);
  });
  it("maps a folded position back to the server's", () => {
    expect([0, 1, 2, 3, 4, 5, 6].map(folded.serverPosition)).toEqual([0, 0, 0, 1, 2, 3, 3]);
    expect(folded.original("d2")).toBe(groups[1]);
  });
});

describe("placeVersions", () => {
  it("gives a shared version to the first root in display order", () => {
    const r = placeVersions([a(1), a(3)], new Map([[3, [a(11)]], [1, [a(11), a(12)]]]));
    expect(r.versionOf.get(11)).toBe(1);
    expect(r.versionOf.get(12)).toBe(1);
    expect(r.shownRoots.has(3)).toBe(false);
  });
  it("skips a version the list holds as a row, in any section", () => {
    const r = placeVersions([a(1), a(11)], new Map([[1, [a(11)]]]));
    expect(r.versionOf.size).toBe(0);
    expect(r.shownRoots.size).toBe(0);
  });
});
