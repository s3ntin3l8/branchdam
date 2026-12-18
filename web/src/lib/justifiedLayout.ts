// Justified rows: every row fills the container width, each row's height
// scaled so its tiles fit at their aspect ratio (docs/asset-list.md, "Asset
// list views").

export const MIN_ASPECT = 1 / 3;
export const MAX_ASPECT = 3;
// The tallest a justified row gets, as a share of the target height.
export const MAX_ROW_SCALE = 1.25;
// The shape of an asset whose size is unknown.
export const DEFAULT_ASPECT = 3 / 2;
// The most a tile beside an expanded one is stretched or squeezed to fill its
// space, as a share of its natural width.
export const MAX_FILL_CROP = 0.35;
// The narrowest a lone tile is squeezed to in a space too narrow for one within
// MAX_FILL_CROP, as a share of the row height.
export const MIN_FILL_ASPECT = 0.5;
// How far a space that no count of tiles fills within MAX_FILL_CROP may stretch
// its tiles as a last resort, as a multiple of their natural width.
export const MAX_STRETCH = 2;
// How much wider than its natural width the expanded tile may grow to close a
// strip, as a share of that width.
export const MAX_PREVIEW_GROW = 0.15;

export interface LayoutItem {
  // width / height; undefined or 0 when unknown.
  aspect?: number;
}

export interface LayoutTile {
  index: number;
  width: number;
  height: number;
  // The place within its row. Set on the tiles of an expanded tile's band;
  // without them a tile follows the ones before it, at the row's top.
  left?: number;
  top?: number;
}

// 0 for an empty row.
export const rowHeight = (tiles: LayoutTile[]) =>
  Math.max(0, ...tiles.map((t) => (t.top ?? 0) + t.height));

export function clampAspect(aspect: number | undefined): number {
  if (!aspect || !Number.isFinite(aspect) || aspect <= 0) return DEFAULT_ASPECT;
  return Math.min(MAX_ASPECT, Math.max(MIN_ASPECT, aspect));
}

// Breaks the items from `start` up to `end` into justified rows.
function justifiedRows(
  aspects: number[],
  start: number,
  end: number,
  containerWidth: number,
  targetHeight: number,
  gap: number,
): LayoutTile[][] {
  const rows: LayoutTile[][] = [];
  // The height at which `count` tiles with these summed aspects fill the width.
  const fit = (sum: number, count: number) =>
    Math.max(1, containerWidth - gap * (count - 1)) / sum;
  // How far a height is from the target, as a ratio in either direction.
  const off = (height: number) => Math.abs(Math.log(height / targetHeight));

  const justify = (from: number, to: number, sum: number) => {
    const fitted = fit(sum, to - from);
    const height = Math.min(fitted, MAX_ROW_SCALE * targetHeight);
    const row: LayoutTile[] = [];
    let used = 0;
    for (let i = from; i < to; i++) {
      // The last tile takes the remainder, so rounding never leaves a sliver.
      const width = i === to - 1 ? containerWidth - used : aspects[i] * fitted;
      row.push({ index: i, width, height });
      used += width + gap;
    }
    rows.push(row);
  };

  let sum = 0;
  let i = start;
  while (i < end) {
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
  if (start < end) {
    const row: LayoutTile[] = [];
    for (let j = start; j < end; j++) {
      row.push({
        index: j,
        width: aspects[j] * targetHeight,
        height: targetHeight,
      });
    }
    rows.push(row);
  }
  return rows;
}

interface SpaceFit {
  widths: number[];
  // How much of the space the tiles leave empty.
  short: number;
  // Whether the items ran out before the space was full.
  exhausted: boolean;
}

// The last resort for a space no count of tiles fills within MAX_FILL_CROP: the
// count whose tiles fill it with the least change, each stretched up to
// MAX_STRETCH or squeezed, the wider ones the most, but none narrower than
// MIN_FILL_ASPECT of the row height (as a lone squeezed tile) or than its
// natural width if that is less. Undefined when no count can fill it.
function forceFill(
  naturals: number[],
  width: number,
  targetHeight: number,
  gap: number,
): number[] | undefined {
  const floor = (natural: number) =>
    Math.min(natural, MIN_FILL_ASPECT * targetHeight);
  let best: number[] | undefined;
  let bestOff = Infinity;
  for (let count = 1; count <= naturals.length; count++) {
    const chosen = naturals.slice(0, count);
    const room = width - gap * (count - 1);
    const total = chosen.reduce((sum, n) => sum + n, 0);
    const least = chosen.reduce((sum, n) => sum + floor(n), 0);
    if (room < least - 1e-9 || room > MAX_STRETCH * total + 1e-9) continue;
    const widths =
      room >= total
        ? chosen.map((n) => (n * room) / total)
        : chosen.map(
            (n) =>
              floor(n) +
              ((n - floor(n)) * (room - least)) / Math.max(1e-9, total - least),
          );
    // The last tile takes the remainder, so rounding never leaves a sliver.
    widths[count - 1] = room - widths.slice(0, -1).reduce((s, w) => s + w, 0);
    const off = Math.max(
      ...widths.map((w, i) => Math.abs(Math.log(w / chosen[i]))),
    );
    if (off < bestOff) {
      bestOff = off;
      best = widths;
    }
  }
  return best;
}

// The widths of the tiles that go into one space beside an expanded tile, taken
// from the items from `from` up to `end`, leaving the expanded one out: the
// count whose natural widths need the smallest change of scale to fill the
// space exactly, with every tile between 1 - MAX_FILL_CROP and 1 + MAX_FILL_CROP
// of its natural width. A space too narrow for one tile within that takes one
// squeezed to no less than MIN_FILL_ASPECT, and none if narrower. Where no count
// lies within the limit (a thin tile before a panorama), the tiles are scaled
// as far as the limit allows and `short` says what is left: the caller closes
// it by widening the expanded tile. With `stretch`, such a space is filled by
// forceFill instead where it can be. Once the items run out the space may stay
// partly empty.
function fitSpace(
  aspects: number[],
  from: number,
  end: number,
  expanded: number,
  width: number,
  targetHeight: number,
  gap: number,
  stretch = false,
): SpaceFit {
  const none = (exhausted: boolean): SpaceFit => ({
    widths: [],
    short: Math.max(0, width),
    exhausted,
  });
  if (width < MIN_FILL_ASPECT * targetHeight) return none(false);
  const lo = 1 - MAX_FILL_CROP;
  const hi = 1 + MAX_FILL_CROP;
  const naturals: number[] = [];
  let sum = 0;
  let best = 0;
  let bestOff = Infinity;
  // The last count that is too narrow for its space, and the first too wide.
  let under = 0;
  let over = 0;
  for (let i = from; i < end; i++) {
    if (i === expanded) continue;
    const natural = aspects[i] * targetHeight;
    naturals.push(natural);
    sum += natural;
    const room = width - gap * (naturals.length - 1);
    const ratio = room / sum;
    const off = Math.abs(Math.log(ratio));
    if (room <= 0 || ratio < lo) {
      over ||= naturals.length;
      break;
    }
    if (ratio > hi) under = naturals.length;
    if (ratio <= hi && off < bestOff) {
      bestOff = off;
      best = naturals.length;
    }
  }
  if (!best && over && !under) {
    // One tile, squeezed as far as it may go.
    return { widths: [width], short: 0, exhausted: false };
  }
  if (stretch && !best && over) {
    const forced = forceFill(naturals, width, targetHeight, gap);
    if (forced) return { widths: forced, short: 0, exhausted: false };
  }
  // Without a count in the limit the tiles take the most change allowed when
  // the next one is too wide to join, and stay natural when the items ran out.
  const fill = best;
  const count = fill || under;
  const chosen = naturals.slice(0, count);
  const room = width - gap * (count - 1);
  const total = chosen.reduce((total, natural) => total + natural, 0);
  const reach = room / total;
  const scale = fill ? reach : over ? hi : 1;
  let used = 0;
  const widths = chosen.map((natural, i) => {
    // The last tile takes the remainder, so rounding never leaves a sliver.
    const tileWidth = fill && i === count - 1 ? room - used : natural * scale;
    used += tileWidth;
    return tileWidth;
  });
  const short = Math.max(0, width - used - gap * Math.max(0, count - 1));
  // Only a space left short for want of items says the items ran out: one
  // filled exactly can't change when more load.
  return { widths, short, exhausted: !over && short > 0.01 };
}

interface Band {
  tiles: LayoutTile[];
  next: number;
  // Whether the top left space, or another one, should be full and is not.
  openLeft: boolean;
  open: boolean;
  // The width the spaces that should be full leave empty, summed.
  unfilled: number;
  // Whether a space after the first took every item left, so more items could
  // still change the band.
  ranOut: boolean;
}

// Places the expanded tile of `width` at x and pours the items from `start`
// into the four spaces beside it: top left, top right, bottom left, bottom
// right. Top left only takes items that precede the expanded one.
function pourBand(
  aspects: number[],
  start: number,
  expanded: number,
  x: number,
  width: number,
  containerWidth: number,
  targetHeight: number,
  gap: number,
  stretch = false,
): Band {
  const height = 2 * targetHeight + gap;
  const after = x + width + gap;
  const end = aspects.length;
  const spaces = [
    { left: 0, width: x - gap, top: 0, end: expanded },
    { left: after, width: containerWidth - after, top: 0, end },
    { left: 0, width: x - gap, top: targetHeight + gap, end },
    {
      left: after,
      width: containerWidth - after,
      top: targetHeight + gap,
      end,
    },
  ];
  const tiles: LayoutTile[] = [
    { index: expanded, width, height, left: x, top: 0 },
  ];
  const skip = (i: number) => (i === expanded ? i + 1 : i);
  let next = skip(start);
  let open = false;
  let openLeft = false;
  let unfilled = 0;
  let ranOut = false;
  spaces.forEach((space, s) => {
    let left = space.left;
    const fit = fitSpace(
      aspects,
      next,
      space.end,
      expanded,
      space.width,
      targetHeight,
      gap,
      stretch,
    );
    // A top left space with nothing before the tile to go in it is empty for
    // good: count it, so that the tile is moved or grown over it.
    const empty = s === 0 && start >= expanded && space.width > 0.01;
    if (!fit.exhausted || empty) unfilled += fit.short;
    if (empty) open = true;
    if (s > 0 && fit.exhausted) ranOut = true;
    // Only the end of the list excuses an empty space, and not on the top
    // left, which only takes items that are all there.
    if (fit.short > 0.01 && s === 0 && start < expanded) openLeft = true;
    else if (fit.short > 0.01 && !fit.exhausted) open = true;
    for (const tileWidth of fit.widths) {
      tiles.push({
        index: next,
        width: tileWidth,
        height: targetHeight,
        left,
        top: space.top,
      });
      left += tileWidth + gap;
      next = skip(next + 1);
    }
  });
  return {
    tiles: tiles.sort((a, b) => a.index - b.index),
    next,
    openLeft,
    open,
    unfilled,
    ranOut,
  };
}

// Places the expanded tile at x and pours the items from `start` into the four
// spaces beside it. `next` is the first item not placed. A band is complete
// when no space ran short for want of items. Appending more can still change
// it while few items follow it, as a place for the tile that needs more items
// than have loaded becomes possible. Where a space of a complete band can't be filled within
// MAX_FILL_CROP, in this order and stopping at the first that leaves no strip:
// the expanded tile moves sideways by up to a target height, then grows by up
// to MAX_PREVIEW_GROW of its natural width (it is cropped a little, as it is
// shown with object-cover), then the tiles of the space are stretched up to
// MAX_STRETCH. `over` is a stretch of the container the tile must keep covering.
// A band that reaches the end of the items never moves or widens the tile.
function fillBand(
  aspects: number[],
  start: number,
  expanded: number,
  x: number,
  containerWidth: number,
  targetHeight: number,
  gap: number,
  over?: [number, number],
): { tiles: LayoutTile[]; next: number } {
  const natural = aspects[expanded] * (2 * targetHeight + gap);
  let width = natural;
  // A space too narrow for even a squeezed tile is closed by widening the
  // expanded tile over it.
  const narrow = MIN_FILL_ASPECT * targetHeight;
  if (x > 0 && x - gap < narrow) {
    width += x;
    x = 0;
  }
  if (
    containerWidth - (x + width + gap) < narrow &&
    x + width < containerWidth
  ) {
    width = containerWidth - x;
  }
  const pour = (left: number, wide: number) =>
    pourBand(
      aspects,
      start,
      expanded,
      x - left,
      width + left + wide,
      containerWidth,
      targetHeight,
      gap,
    );
  const first = pour(0, 0);
  if (!first.open && !first.openLeft) return first;
  // The tile only grows to the left for the items before it, which are all
  // there: items appended later must not move it. Nothing precedes it at the
  // start, so no left space is opened for it.
  let left = 0;
  if (first.openLeft) {
    const maxLeft = Math.min(Math.ceil(2 * targetHeight), Math.floor(x));
    while (left < maxLeft && pour(++left, 0).openLeft);
    if (pour(left, 0).openLeft) left = 0;
  }
  let band = pour(left, 0);
  // A band that reaches the end of the items never moves or widens the tile.
  // The same when the band takes every item left: nothing follows it yet.
  const last = (c: Band) => c.ranOut || c.next >= aspects.length;
  if (!band.open || last(band)) return band;

  // A complete band closes its strips by moving, growing, then stretching.
  let at = x - left;
  let wide = width + left;
  const at0 = at;
  const place = (px: number, pw: number, stretch = false) =>
    pourBand(
      aspects,
      start,
      expanded,
      px,
      pw,
      containerWidth,
      targetHeight,
      gap,
      stretch,
    );
  // Whether a candidate leaves the items before the tile as they are, the
  // band complete, and no new column too narrow for a tile.
  const usable = (px: number, pw: number, c: Band) => {
    const right = containerWidth - (px + pw);
    return (
      !c.ranOut &&
      (!c.openLeft || band.openLeft) &&
      // Nothing before the tile could fill a space opened on its left.
      (start < expanded || px <= at0 + 0.01) &&
      (px < 0.01 || px - gap >= narrow) &&
      (right < 0.01 || right - gap >= narrow)
    );
  };
  const better = (c: Band) => c.unfilled < band.unfilled - 0.01;
  const maxX = containerWidth - wide;
  for (let shift = 1; shift <= targetHeight && band.unfilled > 0.01; shift++) {
    for (const px of [at - shift, at + shift]) {
      if (px < 0 || px > maxX) continue;
      if (over && !(px <= over[0] && px + wide >= over[1])) continue;
      const c = place(px, wide);
      if (usable(px, wide, c) && better(c)) {
        band = c;
        at = px;
      }
    }
  }
  const grow = Math.floor(MAX_PREVIEW_GROW * natural - (wide - natural));
  const baseAt = at;
  const baseWide = wide;
  for (let total = 1; total <= grow && band.unfilled > 0.01; total++) {
    for (let l = 0; l <= total; l++) {
      const px = baseAt - l;
      const pw = baseWide + total;
      if (px < 0 || px + pw > containerWidth) continue;
      const c = place(px, pw);
      if (usable(px, pw, c) && better(c)) {
        band = c;
        at = px;
        wide = pw;
      }
    }
  }
  if (band.open) {
    const stretched = place(at, wide, true);
    if (!last(stretched)) band = stretched;
  }
  return band;
}

// Where the expanded tile goes, starting from where it was. `start` is the
// first item of its old row. Only the items before it are looked at, so that
// appending more never moves it.
function placeExpanded(
  aspects: number[],
  start: number,
  expanded: number,
  was: number,
  containerWidth: number,
  targetHeight: number,
  gap: number,
  stretch?: [number, number],
): number {
  const width = aspects[expanded] * (2 * targetHeight + gap);
  const maxX = containerWidth - width;
  // A stretch that no x inside the container reaches over is dropped, and the
  // tile is placed as without one.
  const over =
    stretch && Math.max(0, stretch[1] - width) <= Math.min(maxX, stretch[0])
      ? stretch
      : undefined;
  const unusable = targetHeight / 2;
  const clamp = (x: number) => Math.min(maxX, Math.max(0, x));
  // A space too narrow to use is closed by moving the tile to that edge, the
  // nearer one (left on a tie) when both are.
  const snap = (x: number) => {
    const narrowLeft = x - gap < unusable;
    const narrowRight = maxX - x - gap < unusable;
    if (narrowLeft && narrowRight) return x <= maxX - x ? 0 : maxX;
    return narrowLeft ? 0 : narrowRight ? maxX : x;
  };
  // With a stretch to keep (the middle of the tile as it was), the tile must
  // still reach over all of it. The x that do so meet 0..maxX, as the stretch
  // lies inside the container.
  const reaches = (x: number) =>
    !over || (x <= over[0] && x + width >= over[1]);
  const keep = (x: number) =>
    over ? clamp(Math.min(over[0], Math.max(over[1] - width, x))) : x;
  const base = keep(snap(clamp(was)));
  // With nothing before it there is no reason to open a space on the left, and
  // a tile moved to an edge to close a narrow space stays there.
  if (start === expanded || base !== clamp(was)) return base;
  // A move must not leave a new, or narrower, space on the right that is less
  // than a row height wide, as hardly any tile fits one.
  const rightAtBase = maxX - base - gap;
  const allowed = (x: number) => {
    const right = maxX - x - gap;
    return (
      reaches(x) &&
      (x === maxX ||
        right >= targetHeight ||
        (rightAtBase > 0 && right >= rightAtBase))
    );
  };
  // In order: preceding tiles that don't fit on the left, the width left empty
  // there, the cropping there and the distance moved.
  const score = (x: number) => {
    const space = x - gap;
    const widths =
      space < unusable
        ? []
        : fitSpace(aspects, start, expanded, expanded, space, targetHeight, gap)
            .widths;
    const used = widths.reduce((sum, width) => sum + width + gap, -gap);
    const crop = widths.reduce(
      (sum, width, i) =>
        sum + Math.abs(width - aspects[start + i] * targetHeight),
      0,
    );
    return [
      expanded - start - widths.length,
      Math.round(Math.max(0, space - Math.max(0, used))),
      Math.round(crop),
      Math.abs(x - base),
    ];
  };
  const less = (a: number[], b: number[]) => {
    const i = a.findIndex((value, j) => value !== b[j]);
    return i >= 0 && a[i] < b[i];
  };
  let x = base;
  let best = score(base);
  for (let shift = 1; shift <= targetHeight; shift++) {
    for (const candidate of [
      snap(clamp(base - shift)),
      snap(clamp(base + shift)),
    ]) {
      if (!allowed(candidate)) continue;
      const next = score(candidate);
      if (less(next, best)) {
        x = candidate;
        best = next;
      }
    }
  }
  return x;
}

// Replaces the row holding the expanded item with its two-row band.
function expandRows(
  rows: LayoutTile[][],
  aspects: number[],
  expanded: number,
  containerWidth: number,
  targetHeight: number,
  gap: number,
  anchorX?: number,
): LayoutTile[][] {
  const r = rows.findIndex((row) =>
    row.some((tile) => tile.index === expanded),
  );
  const row = rows[r];
  const start = row[0].index;
  // Where the tile was: in the closed layout, or where the person saw it.
  const was =
    anchorX ??
    row
      .slice(0, expanded - start)
      .reduce((sum, tile) => sum + tile.width + gap, 0);
  // The middle fifth of the tile as it was (its width is only about the
  // natural one), which the expanded tile keeps over it.
  const wasWidth = aspects[expanded] * targetHeight;
  const over: [number, number] | undefined =
    anchorX === undefined
      ? undefined
      : [anchorX + 0.4 * wasWidth, anchorX + 0.6 * wasWidth];
  const justified = (from: number, to: number) =>
    justifiedRows(aspects, from, to, containerWidth, targetHeight, gap);
  const above = rows.slice(0, r);

  const aspect = aspects[expanded];
  if (aspect * (2 * targetHeight + gap) > containerWidth - targetHeight / 2) {
    // Nothing fits beside it: the items before it get rows of their own.
    const tile = {
      index: expanded,
      width: containerWidth,
      height: containerWidth / aspect,
      left: 0,
      top: 0,
    };
    return [
      ...above,
      ...justified(start, expanded),
      [tile],
      ...justified(expanded + 1, aspects.length),
    ];
  }

  // Where the spaces can't take every preceding item, the first of them stay
  // in a row above, so that reading order holds.
  for (let from = start; ; from++) {
    const x = placeExpanded(
      aspects,
      from,
      expanded,
      from < expanded || anchorX !== undefined ? was : 0,
      containerWidth,
      targetHeight,
      gap,
      over,
    );
    const band = fillBand(
      aspects,
      from,
      expanded,
      x,
      containerWidth,
      targetHeight,
      gap,
      over,
    );
    if (band.next < expanded) continue;
    return [
      ...above,
      ...justified(start, from),
      band.tiles,
      ...justified(band.next, aspects.length),
    ];
  }
}

// justifiedLayout breaks items into rows greedily, so appending a page never
// moves the rows already laid out. A row is closed where its height comes
// closest to the target, and only a last row that doesn't fill the width is
// left at the target height. A row that would still be far taller than the
// target (the next item is too wide to join it) is capped at MAX_ROW_SCALE,
// and its wider tiles are cropped. The item at `expanded` takes a band two
// target rows tall, with its neighbours beside and below it. `anchorX` is where
// that tile was on screen: the band opens there, not where the closed layout
// has the tile.
export function justifiedLayout(
  items: LayoutItem[],
  containerWidth: number,
  targetHeight: number,
  gap: number,
  expanded?: number,
  anchorX?: number,
): LayoutTile[][] {
  if (containerWidth <= 0 || targetHeight <= 0) return [];
  const aspects = items.map((item) => clampAspect(item.aspect));
  const rows = justifiedRows(
    aspects,
    0,
    aspects.length,
    containerWidth,
    targetHeight,
    gap,
  );
  if (expanded === undefined || !(expanded in aspects)) return rows;
  return expandRows(
    rows,
    aspects,
    expanded,
    containerWidth,
    targetHeight,
    gap,
    anchorX,
  );
}

// squareLayout is the small-screen grid: fixed columns of squares. The item at
// `expanded` takes 2 x 2 cells from its own column, or the last two columns.
export function squareLayout(
  count: number,
  containerWidth: number,
  columns: number,
  gap: number,
  expanded?: number,
): LayoutTile[][] {
  const rows: LayoutTile[][] = [];
  const size = (containerWidth - gap * (columns - 1)) / columns;
  if (size <= 0) return rows;
  const open =
    expanded !== undefined && expanded >= 0 && expanded < count
      ? expanded
      : undefined;
  // With two columns or fewer the band leaves no cell for an item before it, so
  // it starts at its own item and those before it end the row above.
  const openRow =
    open === undefined ? -1 : columns > 2 ? open - (open % columns) : open;
  let start = 0;
  while (start < count) {
    if (open === undefined || start !== openRow) {
      const length = Math.min(
        columns,
        (start < openRow ? openRow : count) - start,
      );
      rows.push(
        Array.from({ length }, (_, i) => ({
          index: start + i,
          width: size,
          height: size,
        })),
      );
      start += length;
      continue;
    }
    const span = Math.min(2, columns);
    const column = Math.min(open % columns, columns - span);
    const side = span * size + (span - 1) * gap;
    const band: LayoutTile[] = [
      {
        index: open,
        width: side,
        height: side,
        left: column * (size + gap),
        top: 0,
      },
    ];
    let next = start;
    for (let cell = 0; cell < span * columns; cell++) {
      const at = cell % columns;
      if (at >= column && at < column + span) continue;
      if (next === open) next++;
      if (next >= count) break;
      const top = Math.floor(cell / columns) * (size + gap);
      band.push({
        index: next++,
        width: size,
        height: size,
        left: at * (size + gap),
        top,
      });
    }
    rows.push(band.sort((a, b) => a.index - b.index));
    start = next === open ? next + 1 : next;
  }
  return rows;
}
