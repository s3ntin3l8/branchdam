// Where the asset grid's navigation keys move the focus (docs/asset-list.md,
// "Asset list views"). Indices are positions in the listed assets.

export const NAV_KEYS = ["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home", "End", "PageUp", "PageDown"] as const;
export type NavKey = (typeof NAV_KEYS)[number];

export function isNavKey(key: string): key is NavKey {
  return (NAV_KEYS as readonly string[]).includes(key);
}

export interface NavRow {
  top: number;
  // `left` and `top` are set in an expanded tile's band (LayoutTile).
  tiles: { index: number; width: number; height: number; left?: number; top?: number }[];
}

export interface NavTarget {
  index: number;
  // The key asked for something after the last loaded tile.
  pastEnd: boolean;
}

// The horizontal centre of every tile of `row`.
function centres(row: NavRow, gap: number): { index: number; centre: number }[] {
  let left = 0;
  return row.tiles.map((tile) => {
    const x = tile.left ?? left;
    left = x + tile.width + gap;
    return { index: tile.index, centre: x + tile.width / 2 };
  });
}

// The tile of `row` whose horizontal centre is nearest `centre`.
function nearest(row: NavRow, gap: number, centre: number): number {
  let best = row.tiles[0].index;
  let bestDistance = Infinity;
  for (const tile of centres(row, gap)) {
    const distance = Math.abs(tile.centre - centre);
    if (distance < bestDistance) {
      best = tile.index;
      bestDistance = distance;
    }
  }
  return best;
}

// Splits a band into its two sub-rows, the expanded tile being part of both.
function visualRows(row: NavRow): NavRow[] {
  const tops = [...new Set(row.tiles.map((tile) => tile.top ?? 0))].sort((a, b) => a - b);
  if (tops.length < 2) return [row];
  return tops.map((top) => ({
    top: row.top + top,
    tiles: row.tiles
      .filter((tile) => (tile.top ?? 0) <= top && top < (tile.top ?? 0) + tile.height)
      .sort((a, b) => (a.left ?? 0) - (b.left ?? 0)),
  }));
}

export function navigateGrid(
  layoutRows: NavRow[],
  gap: number,
  index: number,
  key: NavKey,
  // The height of one screen, for PageUp and PageDown.
  pageHeight: number,
): NavTarget {
  const rows = layoutRows.flatMap(visualRows);
  const holds = (row: NavRow) => row.tiles.some((tile) => tile.index === index);
  // The expanded tile is left upwards from its first sub-row and downwards
  // from its last.
  let r = rows.findIndex(holds);
  if (r < 0) return { index, pastEnd: false };
  if (key === "ArrowDown" || key === "PageDown") while (r + 1 < rows.length && holds(rows[r + 1])) r++;
  const lastRow = rows[rows.length - 1];
  const tiles = layoutRows[layoutRows.length - 1].tiles;
  const last = tiles[tiles.length - 1].index;

  const centre = centres(rows[r], gap).find((tile) => tile.index === index)!.centre;
  const to = (row: number) => nearest(rows[row], gap, centre);

  switch (key) {
    case "ArrowLeft":
      return { index: Math.max(0, index - 1), pastEnd: false };
    case "ArrowRight":
      return { index: Math.min(last, index + 1), pastEnd: index === last };
    case "ArrowUp":
      return { index: r === 0 ? index : to(r - 1), pastEnd: false };
    case "ArrowDown":
      return r === rows.length - 1 ? { index, pastEnd: true } : { index: to(r + 1), pastEnd: false };
    case "Home":
      return { index: 0, pastEnd: false };
    case "End":
      return { index: last, pastEnd: true };
    case "PageUp": {
      let target = r;
      while (target > 0 && rows[r].top - rows[target - 1].top <= pageHeight) target--;
      // At least one row, even where a row is taller than the screen.
      if (target === r) target = Math.max(0, r - 1);
      return { index: target === r ? index : to(target), pastEnd: false };
    }
    case "PageDown": {
      let target = r;
      while (target < rows.length - 1 && rows[target + 1].top - rows[r].top <= pageHeight) target++;
      const pastEnd = target === rows.length - 1 && lastRow.top - rows[r].top < pageHeight;
      if (target === r) target = Math.min(rows.length - 1, r + 1);
      return { index: target === r ? index : to(target), pastEnd };
    }
  }
}
