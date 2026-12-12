import { describe, expect, it } from "vitest";
import { justifiedLayout, squareLayout, type LayoutTile } from "./justifiedLayout";

const GAP = 4;
const rowWidth = (row: LayoutTile[]) => row.reduce((sum, t) => sum + t.width, 0) + GAP * (row.length - 1);
const mixed = Array.from({ length: 41 }, (_, i) => ({ aspect: [1.5, 0.667, 1.778, 1, 4, undefined][i % 6] }));

describe("justifiedLayout", () => {
  it("fills the width exactly with every row but the last", () => {
    for (const width of [640, 977, 1280, 1913]) {
      const rows = justifiedLayout(mixed, width, 180, GAP);
      expect(rows.length).toBeGreaterThan(2);
      for (const row of rows.slice(0, -1)) {
        expect(Math.abs(rowWidth(row) - width)).toBeLessThan(1);
        expect(row[0].height).toBeGreaterThan(180 * 0.75);
        expect(row[0].height).toBeLessThanOrEqual(180 * 1.25);
      }
      expect(rows.flat().map((t) => t.index)).toEqual(mixed.map((_, i) => i));
    }
  });

  it("caps a row that a following panorama can't join, still filling the width", () => {
    const items = [{ aspect: 1 }, { aspect: 1.5 }, { aspect: 3 }, { aspect: 1.5 }];
    const [row] = justifiedLayout(items, 640, 180, GAP);
    expect(row.map((t) => t.index)).toEqual([0, 1]);
    expect(row[0].height).toBe(225);
    expect(rowWidth(row)).toBeCloseTo(640);
  });

  it("leaves the last row at the target height", () => {
    const rows = justifiedLayout([{ aspect: 1.5 }, { aspect: 1.5 }], 1200, 180, GAP);
    expect(rows).toHaveLength(1);
    expect(rows[0].map((t) => [t.width, t.height])).toEqual([[270, 180], [270, 180]]);
  });

  it("keeps the rows already laid out when more items are appended", () => {
    const first = justifiedLayout(mixed.slice(0, 20), 977, 180, GAP);
    const all = justifiedLayout(mixed, 977, 180, GAP);
    expect(all.slice(0, first.length - 1)).toEqual(first.slice(0, -1));
  });

  it("clamps a 6:1 panorama to 3:1", () => {
    const [[tile]] = justifiedLayout([{ aspect: 6 }], 1200, 180, GAP);
    expect(tile.width / tile.height).toBeCloseTo(3);
  });

  it("lays out an unknown aspect as 3:2", () => {
    const [[tile]] = justifiedLayout([{}], 1200, 180, GAP);
    expect(tile.width / tile.height).toBeCloseTo(1.5);
  });

  it("gives one tile per row in a container narrower than one tile", () => {
    const rows = justifiedLayout([{ aspect: 1.5 }, { aspect: 1.5 }, { aspect: 1 }], 100, 180, GAP);
    expect(rows.map((row) => row.length)).toEqual([1, 1, 1]);
    for (const [tile] of rows) expect(tile.width).toBeCloseTo(100);
  });

  it("returns nothing before the width is known", () => {
    expect(justifiedLayout(mixed, 0, 180, GAP)).toEqual([]);
  });
});

describe("squareLayout", () => {
  it("builds three columns of squares", () => {
    const rows = squareLayout(7, 308, 3, GAP);
    expect(rows.map((row) => row.length)).toEqual([3, 3, 1]);
    expect(rows.flat().every((t) => t.width === 100 && t.height === 100)).toBe(true);
  });
});
