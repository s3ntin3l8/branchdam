// Where the asset grid's navigation keys move the focus (docs/asset-list.md,
// "Asset list views"). Indices are positions in the listed assets.

export const NAV_KEYS = ["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home", "End", "PageUp", "PageDown"] as const;
export type NavKey = (typeof NAV_KEYS)[number];

export function isNavKey(key: string): key is NavKey {
  return (NAV_KEYS as readonly string[]).includes(key);
}

export interface NavRow {
  top: number;
  tiles: { index: number; width: number; height: number }[];
}

export interface NavTarget {
  index: number;
  // The key asked for something after the last loaded tile.
  pastEnd: boolean;
}

// The tile of `row` whose horizontal centre is nearest `centre`.
function nearest(row: NavRow, gap: number, centre: number): number {
  let left = 0;
  let best = row.tiles[0].index;
  let bestDistance = Infinity;
  for (const tile of row.tiles) {
    const distance = Math.abs(left + tile.width / 2 - centre);
    if (distance < bestDistance) {
      best = tile.index;
      bestDistance = distance;
    }
    left += tile.width + gap;
  }
  return best;
}

export function navigateGrid(
  rows: NavRow[],
  gap: number,
  index: number,
  key: NavKey,
  // The height of one screen, for PageUp and PageDown.
  pageHeight: number,
): NavTarget {
  const r = rows.findIndex((row) => row.tiles.some((tile) => tile.index === index));
  if (r < 0) return { index, pastEnd: false };
  const lastRow = rows[rows.length - 1];
  const last = lastRow.tiles[lastRow.tiles.length - 1].index;

  let centre = 0;
  for (const tile of rows[r].tiles) {
    if (tile.index === index) {
      centre += tile.width / 2;
      break;
    }
    centre += tile.width + gap;
  }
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
