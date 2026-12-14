import { describe, expect, it } from "vitest";
import { navigateGrid, type NavKey } from "./gridNavigation";
import { rowHeight, squareLayout } from "./justifiedLayout";

// Cells of 100 px, with item 3 expanded:
//   0 1 2
//   3 3 4
//   3 3 5
//   6 7 8
let top = 0;
const rows = squareLayout(9, 308, 3, 4, 3).map((tiles) => {
  const row = { top, tiles };
  top += rowHeight(tiles) + 4;
  return row;
});
const move = (index: number, key: NavKey, page = 100) => navigateGrid(rows, 4, index, key, page).index;

describe("navigateGrid with an expanded tile", () => {
  it("follows reading order left and right", () => {
    expect([move(2, "ArrowRight"), move(3, "ArrowRight"), move(3, "ArrowLeft"), move(6, "ArrowLeft")]).toEqual([3, 4, 2, 5]);
  });

  it("moves into the expanded tile from above and below", () => {
    expect([move(0, "ArrowDown"), move(1, "ArrowDown"), move(2, "ArrowDown")]).toEqual([3, 3, 4]);
    expect([move(6, "ArrowUp"), move(7, "ArrowUp"), move(8, "ArrowUp")]).toEqual([3, 3, 5]);
  });

  it("moves between the sub-rows beside it", () => {
    expect([move(4, "ArrowDown"), move(5, "ArrowUp")]).toEqual([5, 4]);
    expect([move(4, "ArrowUp"), move(5, "ArrowDown")]).toEqual([2, 8]);
  });

  it("leaves the expanded tile past both sub-rows", () => {
    expect(move(3, "ArrowUp")).toBe(0);
    expect(move(3, "ArrowDown")).toBe(6);
  });

  it("keeps Home, End and paging", () => {
    expect([move(3, "Home"), move(3, "End")]).toEqual([0, 8]);
    expect([move(3, "PageDown", 1000), move(3, "PageUp", 1000)]).toEqual([6, 0]);
  });
});
