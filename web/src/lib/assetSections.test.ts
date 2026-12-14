import { describe, expect, it } from "vitest";
import type { AssetGroup } from "../api/types";
import { anchorAt, anchorPosition, layoutSections, navigateSectionRows, scrubberMarks, sectionName, sectionTitle } from "./assetSections";
import { rowHeight } from "./justifiedLayout";

const group = (key: string, offset: number, count: number): AssetGroup => ({ key, label: key, offset, count });
const shape = { width: 1000, small: false, rowHeight: 180, aspect: 1.5, gap: 4, smallColumns: 3 };

describe("sectionName", () => {
  it("formats date keys without shifting the day, and names missing values", () => {
    const want = new Intl.DateTimeFormat(undefined, { weekday: "short", day: "numeric", month: "short", year: "numeric", timeZone: "UTC" }).format(
      new Date("2026-08-16T00:00:00Z"),
    );
    expect(sectionName("day", group("2026-08-16", 0, 1))).toBe(want);
    expect(sectionName("year", group("2026", 0, 1))).toBe("2026");
    expect(sectionName("camera", group("none", 0, 1))).toBe("Unknown camera");
    expect(sectionName("place", group("none", 0, 1))).toBe("No location");
    expect(sectionTitle("year", group("2026", 0, 4210))).toBe(`2026 · ${(4210).toLocaleString()}`);
  });
});

describe("layoutSections", () => {
  it("estimates unloaded sections and lays one out again only when it changes", () => {
    const groups = [group("a", 0, 9), group("b", 9, 9)];
    const cache = new Map();
    const before = layoutSections(groups, new Map(), shape, cache);
    expect(before.boxes[1].top).toBe(before.boxes[0].height + 12);
    const after = layoutSections(groups, new Map([[9, { displayWidth: 1000, displayHeight: 3000 }]]), shape, cache);
    expect(after.boxes[0].rows).toBe(before.boxes[0].rows);
    expect(after.boxes[1].rows).not.toBe(before.boxes[1].rows);
  });

  it("estimates unloaded row counts and heights without laying out every tile", () => {
    // In one call, as the sections share what was laid out for the estimates.
    const counts = [1, 2, 5, 6, 7, 24, 25, 7, 100, 1001, 100, 1002];
    const groups = counts.map((count, i) => group(`g${i}`, i * 2000, count));
    for (const small of [false, true]) {
      for (const aspect of [1 / 3, 1, 1.5, 3]) {
        const layout = layoutSections(groups, new Map(), { ...shape, small, aspect }, new Map());
        let rowCount = 0;
        for (const box of layout.boxes) {
          const last = box.rows.at(-1)!;
          expect(box.height).toBeCloseTo(36 + last.top + last.tiles[0].height, 6);
          expect(box.rowOffset).toBe(rowCount);
          rowCount += box.rows.length;
        }
        expect(layout.rowCount).toBe(rowCount);
      }
    }
  });

  it("keeps an anchor on its row across a relayout", () => {
    const groups = [group("a", 0, 30), group("b", 30, 30)];
    const before = layoutSections(groups, new Map(), shape, new Map()).boxes;
    const row = before[1].rows[2];
    const anchor = anchorAt(before, before[1].top + 36 + row.top + 5)!;
    expect(anchor).toEqual({ key: "b", index: row.tiles[0].index, delta: expect.closeTo(5, 6) });
    const after = layoutSections(groups, new Map(), { ...shape, rowHeight: 100 }, new Map()).boxes;
    const moved = after[1].rows.filter((r) => r.tiles[0].index <= anchor.index).at(-1)!;
    expect(anchorPosition(after, anchor)).toBeCloseTo(after[1].top + 36 + moved.top + 5, 6);
    expect(anchorPosition(after, { key: "gone", index: 0, delta: 0 })).toBeUndefined();
  });
});

describe("layoutSections with an expanded tile", () => {
  const groups = [group("a", 0, 30), group("b", 30, 30), group("c", 60, 30)];

  it("changes only that section, whose height includes the band", () => {
    for (const small of [false, true]) {
      const cache = new Map();
      const plain = layoutSections(groups, new Map(), { ...shape, small }, cache);
      const open = layoutSections(groups, new Map(), { ...shape, small }, cache, { key: "b", index: 4 });
      expect(open.boxes[0].rows).toBe(plain.boxes[0].rows);
      expect(open.boxes[2].rows).toBe(plain.boxes[2].rows);
      expect(open.boxes[1].rows).not.toEqual(plain.boxes[1].rows);
      const last = open.boxes[1].rows.at(-1)!;
      expect(open.boxes[1].height).toBeCloseTo(36 + last.top + rowHeight(last.tiles), 6);
      expect(open.boxes[1].height).toBeGreaterThan(plain.boxes[1].height);
      expect(open.boxes[2].top).toBeCloseTo(open.boxes[1].top + open.boxes[1].height + 12, 6);
      expect(open.rowCount).toBe(open.boxes.reduce((sum, box) => sum + box.rows.length, 0));
      // The cached expanded section isn't returned once nothing is expanded.
      expect(layoutSections(groups, new Map(), { ...shape, small }, cache).boxes[1].rows).toEqual(plain.boxes[1].rows);
    }
  });

  it("keeps an anchor below the band", () => {
    const { boxes } = layoutSections(groups, new Map(), shape, new Map(), { key: "b", index: 4 });
    const band = boxes[1].rows.findIndex((r) => r.tiles.some((t) => t.left !== undefined));
    const row = boxes[1].rows[band + 1];
    const y = boxes[1].top + 36 + row.top + 5;
    const anchor = anchorAt(boxes, y)!;
    expect(anchor.index).toBe(row.tiles[0].index);
    expect(anchorPosition(boxes, anchor)).toBeCloseTo(y, 6);
  });

  it("moves up and down through the band by the listed index", () => {
    const { boxes } = layoutSections(groups, new Map(), shape, new Map(), { key: "b", index: 4 });
    const rows = boxes[1].rows;
    const band = rows.findIndex((r) => r.tiles.some((t) => t.left !== undefined));
    // As indices in the whole list; section b starts at 30.
    const listed = (row: number) => rows[row].tiles.map((t) => 30 + t.index);
    const down = (from: number) => navigateSectionRows(boxes, 4, from, "ArrowDown", 500).index;
    expect(listed(band)).toContain(down(listed(band - 1)[0]));
    expect(listed(band + 1)).toContain(down(34));
  });
});

describe("scrubberMarks", () => {
  it("marks every year and the largest months that have room", () => {
    const groups = [group("2026-08", 0, 60), group("2026-07", 60, 1), group("2026-05", 61, 39), group("2025-01", 100, 100), group("none", 200, 1)];
    const marks = scrubberMarks(groups, 201, 0.1);
    expect(marks.filter((m) => m.year).map((m) => m.label)).toEqual(["2026", "2025"]);
    expect(marks.filter((m) => !m.year).map((m) => m.index)).toEqual([2]);
  });
});
