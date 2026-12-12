// Justified rows: every row fills the container width, each row's height
// scaled so its tiles fit at their aspect ratio (docs/asset-list.md, "Asset
// list views").

export const MIN_ASPECT = 1 / 3;
export const MAX_ASPECT = 3;
// The tallest a justified row gets, as a share of the target height.
export const MAX_ROW_SCALE = 1.25;
// The shape of an asset whose size is unknown.
export const DEFAULT_ASPECT = 3 / 2;

export interface LayoutItem {
  // width / height; undefined or 0 when unknown.
  aspect?: number;
}

export interface LayoutTile {
  index: number;
  width: number;
  height: number;
}

export function clampAspect(aspect: number | undefined): number {
  if (!aspect || !Number.isFinite(aspect) || aspect <= 0) return DEFAULT_ASPECT;
  return Math.min(MAX_ASPECT, Math.max(MIN_ASPECT, aspect));
}

// justifiedLayout breaks items into rows greedily, so appending a page never
// moves the rows already laid out. A row is closed where its height comes
// closest to the target, and only a last row that doesn't fill the width is
// left at the target height. A row that would still be far taller than the
// target (the next item is too wide to join it) is capped at MAX_ROW_SCALE,
// and its wider tiles are cropped.
export function justifiedLayout(
  items: LayoutItem[],
  containerWidth: number,
  targetHeight: number,
  gap: number,
): LayoutTile[][] {
  const rows: LayoutTile[][] = [];
  if (containerWidth <= 0 || targetHeight <= 0) return rows;
  const aspects = items.map((item) => clampAspect(item.aspect));
  // The height at which `count` tiles with these summed aspects fill the width.
  const fit = (sum: number, count: number) => Math.max(1, containerWidth - gap * (count - 1)) / sum;
  // How far a height is from the target, as a ratio in either direction.
  const off = (height: number) => Math.abs(Math.log(height / targetHeight));

  const justify = (start: number, end: number, sum: number) => {
    const fitted = fit(sum, end - start);
    const height = Math.min(fitted, MAX_ROW_SCALE * targetHeight);
    const row: LayoutTile[] = [];
    let used = 0;
    for (let i = start; i < end; i++) {
      // The last tile takes the remainder, so rounding never leaves a sliver.
      const width = i === end - 1 ? containerWidth - used : aspects[i] * fitted;
      row.push({ index: i, width, height });
      used += width + gap;
    }
    rows.push(row);
  };

  let start = 0;
  let sum = 0;
  let i = 0;
  while (i < aspects.length) {
    const nextSum = sum + aspects[i];
    const height = fit(nextSum, i - start + 1);
    if (height > targetHeight) {
      sum = nextSum;
      i++;
      continue;
    }
    // Adding this item drops the row to the target or below: end the row
    // with it or before it, whichever is closer.
    if (i > start && off(fit(sum, i - start)) < off(height)) {
      justify(start, i, sum);
    } else {
      justify(start, i + 1, nextSum);
      i++;
    }
    start = i;
    sum = 0;
  }
  if (start < aspects.length) {
    const row: LayoutTile[] = [];
    for (let j = start; j < aspects.length; j++) {
      row.push({ index: j, width: aspects[j] * targetHeight, height: targetHeight });
    }
    rows.push(row);
  }
  return rows;
}

// squareLayout is the small-screen grid: fixed columns of squares.
export function squareLayout(count: number, containerWidth: number, columns: number, gap: number): LayoutTile[][] {
  const rows: LayoutTile[][] = [];
  const size = (containerWidth - gap * (columns - 1)) / columns;
  if (size <= 0) return rows;
  for (let start = 0; start < count; start += columns) {
    rows.push(
      Array.from({ length: Math.min(columns, count - start) }, (_, i) => ({ index: start + i, width: size, height: size })),
    );
  }
  return rows;
}
