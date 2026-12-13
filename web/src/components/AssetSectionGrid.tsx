import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { Asset, AssetGroup, AssetGroupBy } from "../api/types";
import type { SectionRange } from "../hooks/queries";
import {
  anchorAt,
  anchorPosition,
  averageAspect,
  isDateGroup,
  lastAtOrBefore,
  layoutSections,
  SECTION_HEADER_HEIGHT,
  sectionIdsKey,
  sectionName,
  sectionTitle,
  type GridAnchor,
  type SectionBox,
  type SectionCache,
} from "../lib/assetSections";
import { scrollParentOf } from "../lib/scrollParent";
import { GAP, scrolledPast, SMALL_SCREEN_COLUMNS, useGridSize, useViewRange } from "../hooks/useGridWindow";
import { Tile } from "./AssetGrid";
import TimelineScrubber from "./TimelineScrubber";

// Where each history entry's grid was, so browser back from an asset returns
// there. An anchor rather than pixels: estimated heights may differ.
const savedAnchors = new Map<string, GridAnchor>();

interface AssetSectionGridProps {
  groupBy: AssetGroupBy;
  groups: AssetGroup[];
  truncated: boolean;
  // The loaded assets by position in the grouped list.
  assets: ReadonlyMap<number, Asset>;
  onWant: (ranges: SectionRange[]) => void;
  loadFailed: boolean;
  onRetry: () => void;
  rowHeight: number;
  restoreKey: string;
  selectedIds: Set<number>;
  selectAllMatching: boolean;
  canSelect: (a: Asset) => boolean;
  onToggle: (id: number) => void;
  // The ids of the sections whose assets have been read for selection.
  sectionIds: ReadonlyMap<string, number[]>;
  busySection: string | null;
  onSelectSection: (group: AssetGroup, select: boolean) => void;
}

// What the sticky bars above the grid (the bulk bar) cover of its scroller.
const stickyHeight = (grid: Element) =>
  scrollParentOf(grid).querySelector<HTMLElement>("[data-sticky-top]")?.offsetHeight ?? 0;

// AssetSectionGrid is the grid split into sections, each justified on its own
// under a sticky header. Every section is placed from the start, unloaded ones
// at an estimated height; what is on screen stays put as they load.
export default function AssetSectionGrid({
  groupBy,
  groups,
  truncated,
  assets,
  onWant,
  loadFailed,
  onRetry,
  rowHeight,
  restoreKey,
  selectedIds,
  selectAllMatching,
  canSelect,
  onToggle,
  sectionIds,
  busySection,
  onSelectSection,
}: AssetSectionGridProps) {
  const gridRef = useRef<HTMLDivElement>(null);
  const size = useGridSize(gridRef);
  const [range, updateRange] = useViewRange(gridRef);
  const [stickyTop, setStickyTop] = useState(0);
  const [railHeight, setRailHeight] = useState(0);
  const [current, setCurrent] = useState(0);
  const [cache] = useState<SectionCache>(() => new Map());

  // The shape assumed for unloaded assets, taken once from the first loaded
  // ones so that the estimates don't shift with every page.
  const [aspect, setAspect] = useState<number>();
  if (aspect === undefined && assets.size > 0) setAspect(averageAspect(assets.values()));

  const { boxes, height } = useMemo(
    () =>
      layoutSections(
        groups,
        assets,
        {
          width: size.width,
          small: size.small,
          rowHeight,
          aspect: aspect ?? averageAspect([]),
          gap: GAP,
          smallColumns: SMALL_SCREEN_COLUMNS,
        },
        cache,
      ),
    [groups, assets, size.width, size.small, rowHeight, aspect, cache],
  );

  const shownBoxes = useRef<SectionBox[]>([]);
  // The section a jump went to, while the view stays where the jump left it:
  // the end of the list can't scroll its last sections to the top.
  const jumped = useRef<{ index: number; scrollTop: number } | null>(null);

  // Reads the view: which rows to mount, the section at its top, and the
  // room for the rail.
  const readView = useCallback(() => {
    const grid = gridRef.current;
    if (!grid) return;
    updateRange();
    lastPast.current = scrolledPast(grid);
    const sticky = stickyHeight(grid);
    setStickyTop(sticky);
    const scroller = scrollParentOf(grid);
    const view =
      scroller === document.scrollingElement
        ? { top: 0, bottom: window.innerHeight }
        : scroller.getBoundingClientRect();
    const railTop = Math.max(grid.getBoundingClientRect().top, view.top + sticky);
    setRailHeight(Math.max(120, Math.round(view.bottom - railTop - 8) || 0));
    const all = shownBoxes.current;
    if (all.length === 0) return;
    setCurrent(
      jumped.current?.scrollTop === scroller.scrollTop
        ? jumped.current.index
        : lastAtOrBefore(all, scrolledPast(grid) + sticky + 1, (b) => b.top),
    );
  }, [updateRange]);

  // Keeps what is on screen where it is when heights above it change, and
  // restores the position once on coming back.
  const restored = useRef(false);
  // How far into the grid the view was when last read.
  const lastPast = useRef(0);
  useLayoutEffect(() => {
    const grid = gridRef.current;
    if (!grid || height === 0) return;
    const previous = shownBoxes.current;
    shownBoxes.current = boxes;
    const sticky = stickyHeight(grid);
    let anchor: GridAnchor | undefined;
    if (!restored.current) {
      restored.current = true;
      anchor = savedAnchors.get(restoreKey);
    } else if (previous !== boxes) {
      // A grid that got shorter below the view's end has already had its
      // scroll position clamped by the browser: use the one from before.
      const scroller = scrollParentOf(grid);
      const atEnd = scroller.scrollHeight - scroller.clientHeight - scroller.scrollTop < 1;
      const past = atEnd ? Math.max(scrolledPast(grid), lastPast.current) : scrolledPast(grid);
      // One pixel more, as a scroll position is rounded.
      anchor = anchorAt(previous, past + sticky + 1);
      if (anchor) anchor.delta -= 1;
    }
    const position = anchor && anchorPosition(boxes, anchor);
    if (position !== undefined) {
      const scroller = scrollParentOf(grid);
      const by = position - sticky - scrolledPast(grid);
      if (Math.abs(by) >= 1) {
        // A jump stays current only if the view is still where it left it.
        const atJump = jumped.current?.scrollTop === scroller.scrollTop;
        scroller.scrollTop += by;
        if (atJump) jumped.current!.scrollTop = scroller.scrollTop;
      }
    }
  }, [boxes, height, restoreKey]);

  // Content above the grid can move it without a scroll, so re-read the view
  // after each render. Unchanged values are not state changes.
  useLayoutEffect(readView);

  const savePosition = useCallback(() => {
    const grid = gridRef.current;
    if (!grid || !restored.current) return;
    const anchor = anchorAt(shownBoxes.current, scrolledPast(grid) + stickyHeight(grid));
    if (anchor) savedAnchors.set(restoreKey, anchor);
    else savedAnchors.delete(restoreKey);
  }, [restoreKey]);

  useLayoutEffect(() => {
    const onScroll = () => {
      savePosition();
      readView();
    };
    // Capture: the scrolling element is <main>, and scroll doesn't bubble.
    window.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", readView);
    return () => {
      window.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("resize", readView);
    };
  }, [savePosition, readView]);

  const jump = useCallback(
    (index: number) => {
      const grid = gridRef.current;
      const box = shownBoxes.current[index];
      if (!grid || !box) return;
      const scroller = scrollParentOf(grid);
      scroller.scrollTop += box.top - stickyHeight(grid) - scrolledPast(grid);
      jumped.current = { index, scrollTop: scroller.scrollTop };
      savePosition();
      readView();
    },
    [savePosition, readView],
  );

  const mounted = boxes.filter((b) => b.top + b.height >= range.top && b.top <= range.bottom);
  const mountedRows = mounted.map((box) => ({
    box,
    rows: box.rows.filter((row) => {
      const top = box.top + SECTION_HEADER_HEIGHT + row.top;
      return top + row.tiles[0].height >= range.top && top <= range.bottom;
    }),
  }));

  const wantKey = mountedRows
    .filter(({ rows }) => rows.length > 0)
    .map(({ box, rows }) => {
      const tiles = rows.at(-1)!.tiles;
      const { offset, count } = box.group;
      return `${offset}:${offset + count}:${offset + rows[0].tiles[0].index}:${offset + tiles[tiles.length - 1].index}`;
    })
    .join();
  useEffect(() => {
    if (!wantKey) return;
    onWant(
      wantKey.split(",").map((part) => {
        const [start, end, first, last] = part.split(":").map(Number);
        return { start, end, first, last };
      }),
    );
  }, [wantKey, onWant]);

  const someSelected = selectAllMatching || selectedIds.size > 0;

  // A section reads as selected when every asset it can select is: known for
  // one whose assets were read for selection, or are all loaded.
  const isSelected = ({ group }: SectionBox) => {
    if (selectAllMatching) return true;
    let ids = sectionIds.get(sectionIdsKey(group));
    if (!ids) {
      ids = [];
      for (let i = 0; i < group.count; i++) {
        const a = assets.get(group.offset + i);
        if (!a) return false;
        if (canSelect(a)) ids.push(a.id);
      }
    }
    return ids.length > 0 && ids.every((id) => selectedIds.has(id));
  };

  const scrubber = size.wide && isDateGroup(groupBy) && groups.length > 1;

  return (
    <div data-peek-list>
      <div className="flex items-start gap-2">
        {/* The browser's own scroll anchoring would correct the same shift twice. */}
        <div ref={gridRef} className="relative min-w-0 flex-1 [overflow-anchor:none]" style={{ height }}>
          {mountedRows.map(({ box, rows }) => {
            const { group } = box;
            const selected = isSelected(box);
            const name = sectionName(groupBy, group);
            const action = selected ? "Deselect" : "Select";
            return (
              <section
                key={group.key}
                aria-label={name}
                className="absolute inset-x-0"
                style={{ top: box.top, height: box.height }}
              >
                <div
                  className="sticky z-[5] flex items-center justify-between gap-3 bg-neutral-950 text-sm"
                  style={{ top: stickyTop, height: SECTION_HEADER_HEIGHT }}
                >
                  <h2 className="truncate font-medium text-neutral-200">{sectionTitle(groupBy, group)}</h2>
                  <button
                    type="button"
                    aria-label={`${action} ${name}`}
                    onClick={() => onSelectSection(group, !selected)}
                    disabled={selectAllMatching || busySection !== null}
                    title={selectAllMatching ? "Clear 'select all matching' to deselect individual assets" : undefined}
                    className="shrink-0 rounded px-2 py-1 text-xs text-indigo-400 hover:underline disabled:opacity-50"
                  >
                    {busySection === group.key ? "Selecting…" : action}
                  </button>
                </div>
                {rows.flatMap((row) => {
                  let left = 0;
                  const top = SECTION_HEADER_HEIGHT + row.top;
                  return row.tiles.map((tile) => {
                    const position = group.offset + tile.index;
                    const asset = assets.get(position);
                    const x = left;
                    left += tile.width + GAP;
                    if (!asset) {
                      return (
                        <div
                          key={`position-${position}`}
                          data-testid="asset-placeholder"
                          aria-hidden="true"
                          className="absolute rounded bg-neutral-900"
                          style={{ left: x, top, width: tile.width, height: tile.height }}
                        />
                      );
                    }
                    const selectable = canSelect(asset);
                    return (
                      <Tile
                        key={asset.id}
                        asset={asset}
                        tile={tile}
                        left={x}
                        top={top}
                        selected={selectAllMatching ? selectable : selectedIds.has(asset.id)}
                        selectable={selectable}
                        locked={selectAllMatching}
                        selecting={someSelected}
                        onToggle={onToggle}
                        onOpen={savePosition}
                      />
                    );
                  });
                })}
              </section>
            );
          })}
        </div>
        {scrubber && (
          <div className="sticky w-14 shrink-0 self-start" style={{ top: stickyTop }}>
            {railHeight > 0 && (
              <TimelineScrubber groupBy={groupBy} groups={groups} current={current} height={railHeight} onJump={jump} />
            )}
          </div>
        )}
      </div>
      {loadFailed && (
        // Sticky: the end of a long list is far below the failed section.
        <div role="alert" className="sticky bottom-0 z-[5] bg-neutral-950 py-3 text-center text-xs text-red-400">
          Failed to load some assets.{" "}
          <button type="button" onClick={onRetry} className="underline">
            Retry
          </button>
        </div>
      )}
      {truncated && (
        <p className="py-3 text-center text-xs text-neutral-400">
          Showing the first {groups.length.toLocaleString()} sections. Narrow the filters to see the rest.
        </p>
      )}
    </div>
  );
}
