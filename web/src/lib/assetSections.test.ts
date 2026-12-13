import { describe, expect, it } from "vitest";
import type { AssetGroup } from "../api/types";
import { anchorAt, anchorPosition, layoutSections, scrubberMarks, sectionName, sectionTitle } from "./assetSections";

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

describe("scrubberMarks", () => {
  it("marks every year and the largest months that have room", () => {
    const groups = [group("2026-08", 0, 60), group("2026-07", 60, 1), group("2026-05", 61, 39), group("2025-01", 100, 100), group("none", 200, 1)];
    const marks = scrubberMarks(groups, 201, 0.1);
    expect(marks.filter((m) => m.year).map((m) => m.label)).toEqual(["2026", "2025"]);
    expect(marks.filter((m) => !m.year).map((m) => m.index)).toEqual([2]);
  });
});
