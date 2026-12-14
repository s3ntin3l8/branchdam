import { describe, expect, it } from "vitest";
import { placeInGrid, revealDelta } from "./expandedTile";

describe("revealDelta", () => {
  it.each([
    ["is in view", { top: 200, height: 300 }, 0],
    ["ends at the view's end", { top: 500, height: 300 }, 0],
    ["ends below the view", { top: 600, height: 300 }, 108],
    ["is under the sticky bars", { top: 60, height: 300 }, -40],
    ["is taller than the space below them", { top: 300, height: 900 }, 200],
    ["has no room for the margin", { top: 105, height: 698 }, 5],
  ])("where the tile %s", (_, tile, delta) => {
    expect(revealDelta(tile, 100, 800)).toBe(delta);
  });
});

describe("placeInGrid", () => {
  it("adds up the offsets of the tile, its row and its section", () => {
    const grid = document.createElement("div");
    grid.innerHTML = `<div style="top: 100px"><div style="top: 40px"><div style="left: 12px; top: 8px"></div></div></div>`;
    const tile = grid.querySelector<HTMLElement>("[style*=left]")!;
    expect(placeInGrid(grid, tile)).toEqual({ x: 12, y: 148 });
  });
});
