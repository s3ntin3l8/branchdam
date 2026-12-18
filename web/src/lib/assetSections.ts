// The asset grid's sections (docs/asset-list.md, "Sections").
import type { AssetGroup, AssetGroupBy } from "../api/types";
import { navigateGrid, type NavKey, type NavTarget } from "./gridNavigation";
import { clampAspect, DEFAULT_ASPECT, justifiedLayout, rowHeight as heightOf, squareLayout, type LayoutTile } from "./justifiedLayout";

export type SectionsChoice = AssetGroupBy | "none";

export const SECTION_OPTIONS: { value: SectionsChoice; label: string }[] = [
  { value: "day", label: "Day" },
  { value: "month", label: "Month" },
  { value: "year", label: "Year" },
  { value: "place", label: "Place" },
  { value: "camera", label: "Camera" },
  { value: "person", label: "Person" },
  { value: "none", label: "None" },
];

export const sectionsFrom = (value: string | null | undefined): SectionsChoice | undefined =>
  SECTION_OPTIONS.find((o) => o.value === value)?.value;

export const isDateGroup = (groupBy: AssetGroupBy) => groupBy === "day" || groupBy === "month" || groupBy === "year";

export const SECTION_HEADER_HEIGHT = 36;
export const SECTION_SPACING = 12;

const NO_VALUE: Record<AssetGroupBy, string> = {
  day: "No date",
  month: "No date",
  year: "No date",
  place: "No location",
  camera: "Unknown camera",
  person: "No named person",
};

// keyDate reads "2026-08-16" or "2026-08" as UTC midnight, to be formatted in
// UTC: the key already is the day in the browser's zone.
function keyDate(key: string): Date {
  const [year, month = 1, day = 1] = key.split("-").map(Number);
  const date = new Date(0);
  date.setUTCFullYear(year, month - 1, day);
  return date;
}

const formatKey = (key: string, options: Intl.DateTimeFormatOptions) =>
  new Intl.DateTimeFormat(undefined, { ...options, timeZone: "UTC" }).format(keyDate(key));

export function sectionName(groupBy: AssetGroupBy, group: AssetGroup): string {
  if (group.key === "none") return NO_VALUE[groupBy];
  if (groupBy === "day") return formatKey(group.key, { weekday: "short", day: "numeric", month: "short", year: "numeric" });
  if (groupBy === "month") return formatKey(group.key, { month: "long", year: "numeric" });
  return group.label;
}

export const sectionTitle = (groupBy: AssetGroupBy, group: AssetGroup) =>
  [sectionName(groupBy, group), group.place, group.count.toLocaleString()].filter(Boolean).join(" · ");

// What a section's ids read for selection are kept under. A section that has
// since grown or shrunk is not the one that was read.
export const sectionIdsKey = (group: AssetGroup) => `${group.key}:${group.count}`;

export interface SectionRow {
  // Relative to the section's first row.
  top: number;
  tiles: LayoutTile[];
}

export interface SectionBox {
  group: AssetGroup;
  top: number;
  // Header and rows.
  height: number;
  rowOffset: number;
  rows: SectionRow[];
}

export interface SectionShape {
  width: number;
  small: boolean;
  rowHeight: number;
  // The shape assumed for an asset that isn't loaded.
  aspect: number;
  gap: number;
  smallColumns: number;
}

export function averageAspect(items: Iterable<{ displayWidth?: number; displayHeight?: number }>): number {
  let sum = 0;
  let count = 0;
  for (const a of items) {
    sum += clampAspect(a.displayWidth && a.displayHeight ? a.displayWidth / a.displayHeight : undefined);
    count++;
  }
  return count ? sum / count : DEFAULT_ASPECT;
}

interface RowMetrics {
  height: number;
  rowCount: number;
}

// The placed rows of one section; height is theirs, without the header.
interface SectionLayout extends RowMetrics {
  signature: string;
  readonly rows: SectionRow[];
}

export type SectionCache = Map<string, SectionLayout>;

function stackRows(placed: LayoutTile[][], gap: number): SectionRow[] {
  let y = 0;
  return placed.map((tiles) => {
    const row = { top: y, tiles };
    y += heightOf(tiles) + gap;
    return row;
  });
}

const rowsHeight = (rows: SectionRow[]) => {
  const last = rows.at(-1);
  return last ? last.top + heightOf(last.tiles) : 0;
};

// Uniform rows repeat, so height and row count can be calculated from one
// repeated row and the tail of each section, without placing all its tiles.
function uniformMetrics(aspect: number, width: number, rowHeight: number, gap: number): (count: number) => RowMetrics {
  const layout = (n: number) => justifiedLayout(Array.from({ length: n }, () => ({ aspect })), width, rowHeight, gap);
  const metrics = new Map<number, RowMetrics>();
  const metricsOf = (n: number) => {
    let result = metrics.get(n);
    if (result === undefined) {
      const rows = stackRows(layout(n), gap);
      result = { height: rowsHeight(rows), rowCount: rows.length };
      metrics.set(n, result);
    }
    return result;
  };
  // More tiles than one row takes.
  const sample = Math.ceil(width / (rowHeight * clampAspect(aspect))) + 2;
  let row: LayoutTile[] | undefined;
  return (count) => {
    if (count <= 2 * sample) return metricsOf(count);
    row ??= layout(sample)[0];
    const repeats = Math.floor((count - sample) / row.length);
    const tail = metricsOf(count - repeats * row.length);
    return { height: repeats * (row[0].height + gap) + tail.height, rowCount: repeats + tail.rowCount };
  };
}

// layoutSections places every section, justifying each on its own. An asset
// that isn't loaded takes the assumed shape, so an unloaded section's height
// is an estimate from its count. A section is laid out again only when its
// own input changes, and one with nothing loaded places its tiles only when
// its rows are read, so a resize doesn't cost the whole library. `expanded`
// names a section and a tile within it to lay out two rows tall, and `x`
// where that tile was on screen.
export function layoutSections(
  groups: AssetGroup[],
  assets: ReadonlyMap<number, { displayWidth?: number; displayHeight?: number }>,
  shape: SectionShape,
  cache: SectionCache,
  expanded?: { key: string; index: number; x?: number },
): { boxes: SectionBox[]; height: number; rowCount: number } {
  const boxes: SectionBox[] = [];
  let top = 0;
  let rowCount = 0;
  if (shape.width <= 0) return { boxes, height: 0, rowCount };
  const { width, small, rowHeight, aspect, gap, smallColumns } = shape;
  const estimate = uniformMetrics(aspect, width, rowHeight, gap);
  for (const group of groups) {
    const aspects: number[] = [];
    let loaded = "";
    if (!small) {
      for (let i = 0; i < group.count; i++) {
        const a = assets.get(group.offset + i);
        if (!a) continue;
        aspects[i] = a.displayWidth && a.displayHeight ? a.displayWidth / a.displayHeight : DEFAULT_ASPECT;
        loaded += `${i}:${aspects[i]},`;
      }
    }
    const open =
      expanded?.key === group.key && expanded.index >= 0 && expanded.index < group.count ? expanded.index : undefined;
    // Where the open tile was on screen, which lays the section out again.
    const anchorX = open === undefined || small ? undefined : expanded?.x;
    const signature = `${group.count}|${width}|${small}|${rowHeight}|${aspect}|${open}|${anchorX}|${loaded}`;
    let entry = cache.get(group.key);
    if (entry?.signature !== signature) {
      let rows: SectionRow[] | undefined;
      const place = () =>
        (rows ??= stackRows(
          small
            ? squareLayout(group.count, width, smallColumns, gap, open)
            : justifiedLayout(
                Array.from({ length: group.count }, (_, i) => ({ aspect: aspects[i] ?? aspect })),
                width,
                rowHeight,
                gap,
                open,
                anchorX,
              ),
          gap,
        ));
      let metrics: RowMetrics;
      // The estimates know nothing of an expanded tile.
      if (loaded || open !== undefined) {
        const placed = place();
        metrics = { height: rowsHeight(placed), rowCount: placed.length };
      } else if (small) {
        const size = (width - gap * (smallColumns - 1)) / smallColumns;
        const rowCount = size > 0 ? Math.ceil(group.count / smallColumns) : 0;
        metrics = { height: Math.max(0, rowCount * (size + gap) - gap), rowCount };
      } else metrics = estimate(group.count);
      entry = {
        signature,
        ...metrics,
        get rows() {
          return place();
        },
      };
      cache.set(group.key, entry);
    }
    const laid = entry;
    const height = SECTION_HEADER_HEIGHT + laid.height;
    boxes.push({
      group,
      top,
      height,
      rowOffset: rowCount,
      get rows() {
        return laid.rows;
      },
    });
    top += height + SECTION_SPACING;
    rowCount += laid.rowCount;
  }
  return { boxes, height: Math.max(0, top - SECTION_SPACING), rowCount };
}

// lastAtOrBefore is the index of the last entry starting at or before y, in
// entries sorted by start; 0 when y is before all of them.
export function lastAtOrBefore<T>(entries: T[], y: number, start: (entry: T) => number): number {
  let low = 0;
  let high = entries.length - 1;
  while (low < high) {
    const mid = Math.ceil((low + high) / 2);
    if (start(entries[mid]) <= y) low = mid;
    else high = mid - 1;
  }
  return low;
}

// Navigation only needs rows around the current tile. Reading every box's
// rows would materialize the estimated layouts of all unloaded sections.
export function navigateSectionRows(
  boxes: SectionBox[],
  gap: number,
  index: number,
  key: Extract<NavKey, "ArrowUp" | "ArrowDown" | "PageUp" | "PageDown">,
  pageHeight: number,
): NavTarget {
  const section = lastAtOrBefore(boxes, index, (box) => box.group.offset);
  const box = boxes[section];
  if (!box?.rows.length) return { index, pastEnd: false };

  const up = key === "ArrowUp" || key === "PageUp";
  const page = key === "PageUp" || key === "PageDown";
  const row = box.rows[lastAtOrBefore(box.rows, index - box.group.offset, (row) => row.tiles[0].index)];
  const top = box.top + SECTION_HEADER_HEIGHT + row.top;
  const from = top - (up && page ? pageHeight : 0);
  const to = top + (!up && page ? pageHeight : 0);
  // One neighboring section and row on either side allow a move of at
  // least one row, even across a header or when a row is taller than a page.
  const first = Math.max(0, lastAtOrBefore(boxes, from, (box) => box.top) - 1);
  const last = Math.min(boxes.length - 1, lastAtOrBefore(boxes, to, (box) => box.top) + 1);
  const rows = boxes.slice(first, last + 1).flatMap((box) => {
    const rowStart = box.top + SECTION_HEADER_HEIGHT;
    const start = Math.max(0, lastAtOrBefore(box.rows, from, (row) => rowStart + row.top) - 1);
    const end = lastAtOrBefore(box.rows, to, (row) => rowStart + row.top) + 1;
    return box.rows.slice(start, end + 1).map((row) => ({
      top: rowStart + row.top,
      tiles: row.tiles.map((tile) => ({ ...tile, index: box.group.offset + tile.index })),
    }));
  });
  return { index: navigateGrid(rows, gap, index, key, pageHeight).index, pastEnd: false };
}

// A place in the sectioned grid that survives a relayout: a section, the
// first asset of a row in it (-1 for the header), and the pixels past that.
export interface GridAnchor {
  key: string;
  index: number;
  delta: number;
}

export function anchorAt(boxes: SectionBox[], y: number): GridAnchor | undefined {
  if (y < 0 || boxes.length === 0) return undefined;
  const box = boxes[lastAtOrBefore(boxes, y, (b) => b.top)];
  const inRows = y - box.top - SECTION_HEADER_HEIGHT;
  if (inRows < 0 || box.rows.length === 0) return { key: box.group.key, index: -1, delta: y - box.top };
  const row = box.rows[lastAtOrBefore(box.rows, inRows, (r) => r.top)];
  return { key: box.group.key, index: row.tiles[0].index, delta: inRows - row.top };
}

export function anchorPosition(boxes: SectionBox[], anchor: GridAnchor): number | undefined {
  const box = boxes.find((b) => b.group.key === anchor.key);
  if (!box) return undefined;
  if (anchor.index < 0 || box.rows.length === 0) return box.top + anchor.delta;
  const row = box.rows[lastAtOrBefore(box.rows, anchor.index, (r) => r.tiles[0].index)];
  return box.top + SECTION_HEADER_HEIGHT + row.top + anchor.delta;
}

export interface ScrubberMark {
  label: string;
  // The section the mark stands for.
  index: number;
  // 0 to 1, by the count of assets before the section.
  position: number;
  year: boolean;
}

// scrubberMarks lists the years of the date sections, and the months with the
// most assets where the rail has room, none closer than minGap (a share of
// the rail).
export function scrubberMarks(groups: AssetGroup[], total: number, minGap: number): ScrubberMark[] {
  const years: ScrubberMark[] = [];
  const months: (ScrubberMark & { count: number })[] = [];
  for (const [index, g] of groups.entries()) {
    if (g.key === "none" || total <= 0) continue;
    const year = g.key.slice(0, 4);
    const position = g.offset / total;
    if (years.at(-1)?.label !== year) years.push({ label: year, index, position, year: true });
    if (g.key.length < 7) continue;
    const key = g.key.slice(0, 7);
    const last = months.at(-1);
    if (last && groups[last.index].key.startsWith(key)) last.count += g.count;
    else months.push({ label: formatKey(key, { month: "short" }), index, position, year: false, count: g.count });
  }
  const marks: ScrubberMark[] = [];
  for (const mark of [...years, ...months.sort((a, b) => b.count - a.count)]) {
    if (marks.every((m) => Math.abs(m.position - mark.position) >= minGap)) marks.push(mark);
  }
  return marks.sort((a, b) => a.position - b.position);
}
