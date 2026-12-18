import { describe, expect, it } from "vitest";
import {
  clampAspect,
  justifiedLayout,
  rowHeight,
  squareLayout,
  type LayoutTile,
} from "./justifiedLayout";

const GAP = 4;
const rowWidth = (row: LayoutTile[]) =>
  row.reduce((sum, t) => sum + t.width, 0) + GAP * (row.length - 1);
const mixed = Array.from({ length: 41 }, (_, i) => ({
  aspect: [1.5, 0.667, 1.778, 1, 4, undefined][i % 6],
}));

// The gaps (px) at the end of the spaces beside the expanded tile that don't
// end at their right edge.
function gaps(rows: LayoutTile[][], expanded: number, width: number) {
  const found: number[] = [];
  const band = rows[bandOf(rows, expanded)];
  const tile = band.find((t) => t.index === expanded)!;
  const spaces: [number, number][] = [];
  for (const top of [0, T + GAP]) {
    spaces.push([0, tile.left! - GAP], [tile.left! + tile.width + GAP, width]);
    const inRow = (t: LayoutTile) => t.top === top && t !== tile;
    for (const [from, to] of spaces.slice(-2)) {
      const tiles = band
        .filter(inRow)
        .filter((t) => t.left! >= from - 0.5 && t.left! < to - 0.5);
      if (to - from < 0.5 * T - 0.5 || !tiles.length) continue;
      const last = tiles.reduce((a, b) => (a.left! > b.left! ? a : b));
      expect(tiles[0].left!).toBeCloseTo(from, 0);
      if (Math.abs(last.left! + last.width - to) >= 0.5)
        found.push(to - (last.left! + last.width));
    }
  }
  return found;
}

// Whether items follow the band, so every item in it is loaded.
const complete = (rows: LayoutTile[][], expanded: number) =>
  bandOf(rows, expanded) < rows.length - 1;

// Whether two rows or more follow the band: loading more can't change it then.
// With one, it can change once (docs/asset-list.md).
const settled = (rows: LayoutTile[][], expanded: number) =>
  bandOf(rows, expanded) < rows.length - 2;

// How many spaces beside the expanded tile don't end at their right edge.
const unfilled = (rows: LayoutTile[][], expanded: number, width: number) =>
  gaps(rows, expanded, width).length;

// Every space beside the expanded tile ends at its right edge.
function expectFilled(rows: LayoutTile[][], expanded: number, width: number) {
  expect(unfilled(rows, expanded, width)).toBe(0);
}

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
    const items = [
      { aspect: 1 },
      { aspect: 1.5 },
      { aspect: 3 },
      { aspect: 1.5 },
    ];
    const [row] = justifiedLayout(items, 640, 180, GAP);
    expect(row.map((t) => t.index)).toEqual([0, 1]);
    expect(row[0].height).toBe(225);
    expect(rowWidth(row)).toBeCloseTo(640);
  });

  it("leaves the last row at the target height", () => {
    const rows = justifiedLayout(
      [{ aspect: 1.5 }, { aspect: 1.5 }],
      1200,
      180,
      GAP,
    );
    expect(rows).toHaveLength(1);
    expect(rows[0].map((t) => [t.width, t.height])).toEqual([
      [270, 180],
      [270, 180],
    ]);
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
    const rows = justifiedLayout(
      [{ aspect: 1.5 }, { aspect: 1.5 }, { aspect: 1 }],
      100,
      180,
      GAP,
    );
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
    expect(rows.flat().every((t) => t.width === 100 && t.height === 100)).toBe(
      true,
    );
  });
});

const T = 180;
const BAND = 2 * T + GAP;
const of = (...aspects: number[]) => aspects.map((aspect) => ({ aspect }));
const many = (count: number, aspect = 1.5) =>
  of(...Array<number>(count).fill(aspect));
const bandOf = (rows: LayoutTile[][], index: number) =>
  rows.findIndex((row) =>
    row.some((t) => t.index === index && t.left !== undefined),
  );
const boxes = (row: LayoutTile[]) =>
  row.map((t) => [t.index, Math.round(t.left!), t.top]);

// Every item once and in order, inside the container, without overlap.
function check(
  rows: LayoutTile[][],
  items: { aspect?: number }[],
  width: number,
  expanded: number,
) {
  expect(rows.flat().map((t) => t.index)).toEqual(items.map((_, i) => i));
  const band = rows[bandOf(rows, expanded)];
  // The preview grows by at most 15 %, plus a sliver at an edge it closes.
  const tile = band.find((t) => t.index === expanded)!;
  const natural = clampAspect(items[expanded].aspect) * BAND;
  const sliver = T / 2 + GAP;
  // (A tile too wide to leave room beside it takes the full width instead.)
  if (Math.abs(tile.height - BAND) < 0.01)
    expect(tile.width).toBeLessThanOrEqual(
      1.15 * natural +
        (tile.left! < 0.01 ? sliver : 0) +
        (tile.left! + tile.width > width - 0.01 ? sliver : 0) +
        0.01,
    );
  for (const a of band) {
    expect(a.left!).toBeGreaterThanOrEqual(-0.001);
    expect(a.left! + a.width).toBeLessThanOrEqual(width + 0.001);
    for (const b of band) {
      if (a === b) continue;
      const apart =
        a.left! + a.width <= b.left! + 0.001 ||
        b.left! + b.width <= a.left! + 0.001;
      expect(
        apart || a.top! + a.height <= b.top! || b.top! + b.height <= a.top!,
      ).toBe(true);
    }
    if (a.index !== expanded) {
      expect(a.height).toBe(T);
      const natural = clampAspect(items[a.index].aspect) * T;
      // A space no count closes within the limit is stretched, but never past
      // twice the natural width.
      expect(a.width / natural).toBeLessThanOrEqual(2 + 1e-9);
      // Only a lone tile in a space too narrow for it is squeezed further.
      if (a.width / natural < 0.65 - 1e-9)
        expect(a.width).toBeGreaterThanOrEqual(0.5 * T - 1e-9);
    }
  }
}

describe("justifiedLayout with an expanded tile", () => {
  const items = many(30);
  const plain = justifiedLayout(items, 1200, T, GAP);
  const perRow = plain[0].length;

  it("returns the usual layout for an index outside the list", () => {
    expect(justifiedLayout(items, 1200, T, GAP, 30)).toEqual(plain);
    expect(justifiedLayout(items, 1200, T, GAP, -1)).toEqual(plain);
  });

  it("leaves the rows above unchanged and makes the band two rows tall", () => {
    const expanded = 2 * perRow + 1;
    const rows = justifiedLayout(items, 1200, T, GAP, expanded);
    expect(rows.slice(0, 2)).toEqual(plain.slice(0, 2));
    expect(bandOf(rows, expanded)).toBe(2);
    expect(rowHeight(rows[2])).toBe(BAND);
    const tile = rows[2].find((t) => t.index === expanded)!;
    expect([tile.width, tile.height]).toEqual([1.5 * BAND, BAND]);
  });

  it("places a tile at the left edge, in the middle and at the right edge", () => {
    for (const column of [0, 1, perRow - 1]) {
      const expanded = perRow + column;
      const rows = justifiedLayout(items, 1200, T, GAP, expanded);
      check(rows, items, 1200, expanded);
      const band = rows[1];
      const tile = band.find((t) => t.index === expanded)!;
      if (column === 0) expect(tile.left).toBe(0);
      if (column === perRow - 1)
        expect(tile.left! + tile.width).toBeCloseTo(1200);
      // Reading order: top left, top right, bottom left, bottom right.
      const rank = (t: LayoutTile) =>
        t.top! * 2 + (t.left! > tile.left! ? 1 : 0);
      const others = band.filter((t) => t !== tile);
      expect(others).toEqual(
        [...others].sort((a, b) => rank(a) - rank(b) || a.left! - b.left!),
      );
    }
  });

  it("keeps the preceding tile to the left", () => {
    const rows = justifiedLayout(items, 1200, T, GAP, 1);
    const tile = rows[0].find((t) => t.index === 1)!;
    expect(rows[0][0]).toMatchObject({ index: 0, left: 0, top: 0 });
    expect(Math.abs(tile.left! - plain[0][1].width)).toBeLessThanOrEqual(T);
  });

  it("closes a space narrower than half a row", () => {
    // 1:3 first leaves 60 px and a gap before the second tile.
    const narrow = of(1 / 3, 1.5, 1.5, 1.5, 1.5, 1.5, 1.5, 1.5, 1.5, 1.5);
    const rows = justifiedLayout(narrow, 1000, T, GAP, 1);
    check(rows, narrow, 1000, 1);
    expect(rows[0].find((t) => t.index === 1)!.left).toBe(0);
  });

  it("gives a panorama the full width, after the items before it", () => {
    const wide = of(1.5, 1.5, 3, 1.5, 1.5, 1.5);
    const rows = justifiedLayout(wide, 1000, T, GAP, 2);
    expect(rows.flat().map((t) => t.index)).toEqual([0, 1, 2, 3, 4, 5]);
    const band = rows[bandOf(rows, 2)];
    expect(band).toEqual([
      { index: 2, width: 1000, height: 1000 / 3, left: 0, top: 0 },
    ]);
  });

  it("leaves the spaces partly empty when the items run out", () => {
    const rows = justifiedLayout(many(2), 1200, T, GAP, 0);
    expect(rows).toHaveLength(1);
    expect(rowHeight(rows[0])).toBe(BAND);
    expect(boxes(rows[0])).toEqual([
      [0, 0, 0],
      [1, 550, 0],
    ]);
    expect(rows[0][1].width).toBe(270);
  });

  it("never moves the tile, or what is left of it, once its row is full", () => {
    const mix = Array.from({ length: 30 }, (_, i) => ({
      aspect: [1.5, 0.667, 1.778, 1, 2.4][(i * 3) % 5],
    }));
    for (const width of [700, 977, 1200, 1913]) {
      const plainRows = justifiedLayout(mix, width, T, GAP);
      for (const row of plainRows.slice(0, -1)) {
        for (const { index } of row) {
          const before = (count: number) => {
            const band = justifiedLayout(
              mix.slice(0, count),
              width,
              T,
              GAP,
              index,
            );
            const tiles =
              band[band.findIndex((r) => r.some((t) => t.index === index))];
            const left = tiles.find((t) => t.index === index)!.left!;
            return {
              left,
              tiles: tiles.filter((t) => t.left! < left && t.top === 0),
            };
          };
          const full = before(mix.length);
          // From the first item that completes the band (items after it), the
          // band is as it is with every item. Before, it reaches the end of the
          // items and may still change.
          for (let count = row.at(-1)!.index + 2; count < mix.length; count++) {
            const rows = justifiedLayout(
              mix.slice(0, count),
              width,
              T,
              GAP,
              index,
            );
            if (settled(rows, index)) expect(before(count)).toEqual(full);
          }
        }
      }
    }
  });

  it("keeps a filled band where it is when items are appended", () => {
    const short = justifiedLayout(items.slice(0, 20), 1200, T, GAP, 1);
    const long = justifiedLayout(items, 1200, T, GAP, 1);
    expect(long[0]).toEqual(short[0]);
  });

  it("holds its rules for any mix of shapes and widths", () => {
    let seed = 1;
    const random = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
    let short = 0;
    let worst = 0;
    let banded = 0;
    for (let n = 0; n < 2500; n++) {
      const mix = Array.from({ length: 1 + Math.floor(random() * 30) }, () => ({
        aspect: 1 / 3 + random() * (3 - 1 / 3),
      }));
      const width = 600 + Math.floor(random() * 2000);
      const expanded = Math.floor(random() * mix.length);
      const before = justifiedLayout(mix, width, T, GAP);
      const rows = justifiedLayout(mix, width, T, GAP, expanded);
      check(rows, mix, width, expanded);
      const r = before.findIndex((row) =>
        row.some((t) => t.index === expanded),
      );
      expect(rows.slice(0, r)).toEqual(before.slice(0, r));

      // A band with rows after it is filled, unless a space ran out before the end.
      const band = bandOf(rows, expanded);
      if (r === before.length - 1 || !complete(rows, expanded)) continue;
      // With nothing before the preview in its band, nothing could fill a space
      // on its left, so it stays at the left edge.
      const tiles = rows[band];
      if (Math.min(...tiles.map((t) => t.index)) === expanded)
        expect(tiles.find((t) => t.index === expanded)!.left).toBeLessThan(
          0.01,
        );
      const longer = justifiedLayout(
        [...mix, ...many(10)],
        width,
        T,
        GAP,
        expanded,
      );
      // With two rows or more after it, loading more can't change the band. With
      // one, it may change once: a place for the preview that needs more items
      // than have loaded becomes possible (docs/asset-list.md).
      if (settled(rows, expanded))
        expect(longer.slice(0, band + 1)).toEqual(rows.slice(0, band + 1));
      // Moving, growing the preview and stretching close every space but, in
      // under 0.5 % of bands, a strip.
      const found = gaps(rows, expanded, width);
      if (found.length) short++;
      if (settled(rows, expanded)) worst = Math.max(worst, ...found, 0);
      banded++;
    }
    expect(banded).toBeGreaterThan(300);
    expect(short / banded).toBeLessThanOrEqual(0.005);
    // With two rows or more after the band, what strip is left stays under half
    // a target height. With one, the place that closes it may need the item
    // after the band, so it can stay wider until another page loads.
    expect(worst).toBeLessThan(T / 2);
  });
});

describe("justifiedLayout fills the spaces beside an expanded tile", () => {
  const shapes = [16 / 9, 9 / 16, 4 / 3, 1, 3, 16 / 9, 3 / 2, 9 / 16, 4 / 3];
  const items = Array.from({ length: 60 }, (_, i) => ({
    aspect: shapes[(i * 7) % shapes.length],
  }));

  it("shows a wide strip only until a second row follows the band", () => {
    // The place for the preview that fills the top left would take the last
    // loaded item, so the band keeps its strip until more items load.
    const list = of(
      1.5541,
      1.2004,
      1.8509,
      2.7413,
      1.2061,
      1.7834,
      1.6665,
      2.3367,
      2.3072,
      1.3559,
      1.7924,
      0.3949,
      2.8427,
      1.4166,
      1.3695,
      1.9077,
      2.2055,
      2.196,
      2.343,
      1.5432,
      1.9525,
      0.3666,
      2.8305,
      2.9665,
      0.4439,
      2.9111,
      1.4989,
      0.5414,
      1.2888,
    );
    const rows = justifiedLayout(list, 931, T, GAP, 26);
    expect(complete(rows, 26)).toBe(true);
    expect(settled(rows, 26)).toBe(false);
    expect(Math.max(...gaps(rows, 26, 931))).toBeGreaterThan(T);
    const more = [...list, ...many(10)];
    const longer = justifiedLayout(more, 931, T, GAP, 26);
    expect(settled(longer, 26)).toBe(true);
    expectFilled(longer, 26, 931);
    check(longer, more, 931, 26);
  });

  it("ends every space's tiles at its right edge while items are left", () => {
    for (const width of [2520, 1400]) {
      for (let expanded = 0; expanded < items.length; expanded++) {
        const rows = justifiedLayout(items, width, T, GAP, expanded);
        // A band that reaches the end of the items may leave a space empty.
        if (complete(rows, expanded)) expectFilled(rows, expanded, width);
        check(rows, items, width, expanded);
      }
    }
  });

  it("stretches two 16:9 tiles about 12 % to fill a 720 px space", () => {
    // The tile is 1:1 (364 px wide) at x = 0; the space after it is 720 px.
    const list = of(1, ...Array<number>(10).fill(16 / 9));
    const rows = justifiedLayout(list, 364 + GAP + 720, T, GAP, 0);
    const beside = rows[0].filter((t) => t.index !== 0 && t.top === 0);
    expect(beside).toHaveLength(2);
    for (const t of beside)
      expect(t.width / (T * (16 / 9))).toBeCloseTo(1.125, 1);
    const last = beside[1];
    expect(last.left! + last.width).toBeCloseTo(364 + GAP + 720, 0);
  });

  it("closes a top left space the preceding tiles can't fill by widening the preview", () => {
    // 4:3 is 240 px of the 332 px left of a 1:1 preview; 332 / 240 is just over
    // the limit, so the preview moves 8 px left and covers the rest.
    const list = of(4 / 3, 1, ...Array<number>(10).fill(1.5));
    const rows = justifiedLayout(list, 700, T, GAP, 1);
    check(rows, list, 700, 1);
    const band = rows[bandOf(rows, 1)];
    const first = band.find((t) => t.index === 0)!;
    const tile = band.find((t) => t.index === 1)!;
    expect(first.left).toBe(0);
    expect(first.width / 240).toBeLessThanOrEqual(1.35 + 1e-9);
    expect(first.left! + first.width + GAP).toBeCloseTo(tile.left!, 3);
  });

  it("squeezes a lone tile in a space too narrow for one within the limit", () => {
    // 175 px beside a 16:9 tile: 175 / 320 is below 0.65, over half a row.
    const list = of(16 / 9, ...Array<number>(10).fill(16 / 9));
    const width = Math.round((16 / 9) * BAND) + GAP + 175;
    const rows = justifiedLayout(list, width, T, GAP, 0);
    const beside = rows[0].filter((t) => t.index !== 0 && t.top === 0);
    expect(beside).toHaveLength(1);
    expect(beside[0].width).toBeCloseTo(175, 0);
    check(rows, list, width, 0);
  });

  it("widens the preview over a space narrower than half a row", () => {
    const list = of(1, ...Array<number>(10).fill(16 / 9));
    const rows = justifiedLayout(list, BAND + GAP + 60, T, GAP, 0);
    const tile = rows[0].find((t) => t.index === 0)!;
    expect(tile.left! + tile.width).toBeCloseTo(BAND + GAP + 60, 3);
    check(rows, list, BAND + GAP + 60, 0);
  });

  it("keeps the preview where it is as items are appended", () => {
    const shapes = [16 / 9, 9 / 16, 4 / 3, 1, 3];
    const list = Array.from({ length: 40 }, (_, i) => ({
      aspect: shapes[(i * 3) % shapes.length],
    }));
    for (const width of [2520, 977, 700])
      for (let expanded = 0; expanded < 12; expanded++) {
        const left = (n: number) =>
          justifiedLayout(list.slice(0, n), width, T, GAP, expanded)
            .flat()
            .find((t) => t.index === expanded)!.left;
        const row = justifiedLayout(list, width, T, GAP).find((r) =>
          r.some((t) => t.index === expanded),
        )!;
        // From the first item that completes the band.
        for (let n = row.at(-1)!.index + 2; n < list.length; n++) {
          const rows = justifiedLayout(
            list.slice(0, n),
            width,
            T,
            GAP,
            expanded,
          );
          if (settled(rows, expanded)) expect(left(n)).toBe(left(list.length));
        }
      }
  });

  it("neither moves nor grows a preview whose band takes the last items", () => {
    // One space is short and the others filled exactly; nothing follows the band.
    const list = of(1 / 3, 1, 9 / 16, 1, 9 / 16, 1 / 3, 4 / 3, 3, 1, 1 / 3, 3);
    const rows = justifiedLayout(list, 653, T, GAP, 8);
    expect(bandOf(rows, 8)).toBe(rows.length - 1);
    const tile = rows.flat().find((t) => t.index === 8)!;
    expect(tile.left).toBe(0);
    expect(tile.width).toBeCloseTo(BAND, 6);
  });

  it("doesn't move or grow a preview into taking the last items", () => {
    // Without the rescue a row follows the band; a moved or grown preview
    // whose band took the last item would be a moved end-of-list band.
    const list = of(
      4 / 3,
      3 / 2,
      4 / 3,
      3,
      4 / 3,
      3,
      3,
      3 / 2,
      3 / 2,
      1,
      16 / 9,
      3 / 2,
    );
    const rows = justifiedLayout(list, 873, T, GAP, 8);
    expect(bandOf(rows, 8)).toBeLessThan(rows.length - 1);
    check(rows, list, 873, 8);
  });

  it("closes a bottom left space no count fills within the limit", () => {
    const list = of(2.268, 2.316, 0.558, 0.697, 0.949, 0.439, 1.525, 1.614);
    const rows = justifiedLayout(list, 696, T, GAP, 6);
    check(rows, list, 696, 6);
    expect(unfilled(rows, 6, 696)).toBe(0);
  });

  it("fills beside a preview before a thin tile and a panorama", () => {
    const list = of(1, 1 / 3, 3, ...Array<number>(10).fill(1.5));
    const rows = justifiedLayout(list, 761.9, T, GAP, 0);
    check(rows, list, 761.9, 0);
    expect(unfilled(rows, 0, 761.9)).toBe(0);
    // The panorama takes the squeeze; the thin tile keeps its width.
    const thin = rows.flat().find((t) => t.index === 1)!;
    expect(thin.width).toBeCloseTo(T / 3, 6);
  });

  it("puts one tile in a 210 px space beside a portrait preview", () => {
    const list = of(9 / 16, ...Array<number>(10).fill(16 / 9));
    const portrait = (9 / 16) * BAND;
    const rows = justifiedLayout(list, portrait + GAP + 210, T, GAP, 0);
    const beside = rows[0].filter((t) => t.index !== 0 && t.top === 0);
    expect(beside).toHaveLength(1);
    expect(beside[0].width).toBeCloseTo(210, 0);
  });
});

describe("justifiedLayout with an anchor", () => {
  const T = 145;
  const width = 2520;
  const shapes = [16 / 9, 9 / 16, 4 / 3];
  const items = Array.from({ length: 90 }, (_, i) => ({
    aspect: shapes[(i * 7 + (i % 5)) % 3],
  }));
  const place = (rows: LayoutTile[][], index: number) => {
    const row = rows.find((r) => r.some((t) => t.index === index))!;
    let x = 0;
    for (const t of row) {
      if (t.index === index) return { x: t.left ?? x, width: t.width };
      x += t.width + GAP;
    }
    throw new Error("unreachable");
  };

  it("opens a tile over where it was after another tile's band", () => {
    for (const first of [3, 20, 41]) {
      const rows = justifiedLayout(items, width, T, GAP, first);
      const bandRow = rows.findIndex((r) => r.some((t) => t.index === first));
      let checked = 0;
      for (const t of rows.slice(bandRow + 1).flat()) {
        const was = place(rows, t.index);
        const switched = justifiedLayout(items, width, T, GAP, t.index, was.x);
        const tile = switched.flat().find((n) => n.index === t.index)!;
        const centre = was.x + was.width / 2;
        expect(tile.left!).toBeLessThanOrEqual(centre);
        expect(tile.left! + tile.width).toBeGreaterThanOrEqual(centre);
        expect(
          switched
            .flat()
            .map((n) => n.index)
            .sort((a, b) => a - b),
        ).toEqual(items.map((_, i) => i));
        checked++;
      }
      expect(checked).toBeGreaterThan(20);
    }
  });

  it("is unchanged without an anchor", () => {
    for (const i of [0, 5, 44, 89]) {
      expect(justifiedLayout(items, width, T, GAP, i, undefined)).toEqual(
        justifiedLayout(items, width, T, GAP, i),
      );
    }
  });
});

describe("squareLayout with an expanded tile", () => {
  const places = (row: LayoutTile[]) =>
    row.map((t) => [t.index, t.left, t.top, t.width]);

  it("takes 2 x 2 cells from its own column", () => {
    const rows = squareLayout(9, 308, 3, GAP, 3);
    expect(rows.map((row) => rowHeight(row))).toEqual([100, 204, 100]);
    expect(places(rows[1])).toEqual([
      [3, 0, 0, 204],
      [4, 208, 0, 100],
      [5, 208, 104, 100],
    ]);
    expect(rows.flat().map((t) => t.index)).toEqual([
      0, 1, 2, 3, 4, 5, 6, 7, 8,
    ]);
  });

  it("spans the last two columns from the last one", () => {
    const rows = squareLayout(5, 308, 3, GAP, 2);
    expect(places(rows[0])).toEqual([
      [0, 0, 0, 100],
      [1, 0, 104, 100],
      [2, 104, 0, 204],
    ]);
    expect(rows[1].map((t) => t.index)).toEqual([3, 4]);
  });

  it("places every item once with any number of columns", () => {
    for (const columns of [1, 2, 3, 4]) {
      for (let expanded = 0; expanded < 7; expanded++) {
        const rows = squareLayout(7, 400, columns, GAP, expanded);
        expect(rows.flat().map((t) => t.index)).toEqual([0, 1, 2, 3, 4, 5, 6]);
      }
    }
  });

  it("is unchanged for an index outside the list", () => {
    expect(squareLayout(7, 308, 3, GAP, 7)).toEqual(
      squareLayout(7, 308, 3, GAP),
    );
  });
});

describe("justifiedLayout anchored placement stays in the container", () => {
  it("never places the expanded tile outside it, whatever the anchor", () => {
    const items = Array.from({ length: 120 }, (_, i) => ({
      aspect: [16 / 9, 9 / 16, 4 / 3][i % 3],
    }));
    for (const width of [1200, 2560]) {
      for (const anchorX of [0, 300, 1703.5, 2400, 5000]) {
        for (const expanded of [3, 32, 70]) {
          const tile = justifiedLayout(items, width, 145, 8, expanded, anchorX)
            .flat()
            .find((t) => t.index === expanded)!;
          const left = tile.left ?? 0;
          expect(left).toBeGreaterThanOrEqual(0);
          expect(left + tile.width).toBeLessThanOrEqual(width + 0.001);
        }
      }
    }
  });
});
