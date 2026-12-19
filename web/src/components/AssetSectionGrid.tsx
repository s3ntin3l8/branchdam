import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
} from "react";
import { useNavigate } from "react-router";
import type { Asset, AssetGroup, AssetGroupBy } from "../api/types";
import type { SectionRange } from "../hooks/queries";
import {
  anchorAt,
  anchorPosition,
  averageAspect,
  isDateGroup,
  lastAtOrBefore,
  layoutSections,
  navigateSectionRows,
  SECTION_HEADER_HEIGHT,
  sectionIdsKey,
  sectionName,
  sectionTitle,
  type GridAnchor,
  type SectionBox,
  type SectionCache,
} from "../lib/assetSections";
import { useGridKeyboard } from "../hooks/useGridKeyboard";
import { useReveal, type Reveal } from "../hooks/useReveal";
import { useExpandedId, useExpandedTile } from "../hooks/useExpandedTile";
import { rowHeight as heightOf } from "../lib/justifiedLayout";
import { scrollParentOf } from "../lib/scrollParent";
import {
  GAP,
  scrolledPast,
  SMALL_SCREEN_COLUMNS,
  stickyHeight,
  useGridSize,
  useViewRange,
} from "../hooks/useGridWindow";
import { Tile } from "./AssetGrid";
import type { StackView } from "../lib/stackTiles";
import TimelineScrubber from "./TimelineScrubber";

// Where each history entry's grid was, so browser back from an asset returns
// there. An anchor rather than pixels: estimated heights may differ.
// The aspect estimate is kept with it: sections not loaded yet are laid out
// from it, so coming back with another estimate would move every section.
const savedAnchors = new Map<string, { anchor: GridAnchor; aspect?: number }>();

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
  onSelectRange: (add: number[], remove: number[], truncated?: boolean) => void;
  onClearSelection: () => void;
  onSelectAllMatching?: () => void;
  // The ids of the sections whose assets have been read for selection.
  sectionIds: ReadonlyMap<string, number[]>;
  busySection: string | null;
  onSelectSection: (group: AssetGroup, select: boolean) => void;
  // The asset "Back to list" came from: its chunk is loaded and it is scrolled into view once.
  reveal?: Reveal;
  onRevealed?: () => void;
  // Version stacks; absent where the list doesn't fold.
  stacks?: StackView;
}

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
  onSelectRange,
  onClearSelection,
  onSelectAllMatching,
  sectionIds,
  busySection,
  onSelectSection,
  reveal,
  onRevealed,
  stacks,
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
  // On coming back, the one the saved position was recorded in.
  const [aspect, setAspect] = useState<number | undefined>(
    () => savedAnchors.get(restoreKey)?.aspect,
  );
  if (aspect === undefined && assets.size > 0)
    setAspect(averageAspect(assets.values()));

  const [expandedId, setExpandedId, anchor] = useExpandedId(
    gridRef,
    selectedIds,
    selectAllMatching,
    `${size.width}|${size.small}|${rowHeight}`,
  );
  const positionById = useMemo(
    () => new Map(Array.from(assets, ([at, a]) => [a.id, at])),
    [assets],
  );
  // Where the expanded asset is: its section and place in it.
  let openKey: string | undefined;
  let openIndex = 0;
  if (expandedId !== null) {
    const position = positionById.get(expandedId);
    const group =
      position === undefined
        ? undefined
        : groups.find(
            (g) => position >= g.offset && position < g.offset + g.count,
          );
    // Gone from the list.
    if (!group) setExpandedId(null);
    else {
      openKey = group.key;
      openIndex = position! - group.offset;
    }
  }

  const { boxes, height, rowCount } = useMemo(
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
        openKey === undefined
          ? undefined
          : { key: openKey, index: openIndex, x: anchor?.x },
      ),
    [
      groups,
      assets,
      size.width,
      size.small,
      rowHeight,
      aspect,
      cache,
      openKey,
      openIndex,
      anchor?.x,
    ],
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
    const railTop = Math.max(
      grid.getBoundingClientRect().top,
      view.top + sticky,
    );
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
  const justRestored = useRef<{ sticky: number; scrolledPast: number } | null>(
    null,
  );
  // How far into the grid the view was when last read.
  const lastPast = useRef(0);
  // The saved anchor stays the one to restore to while the layout settles
  // (chunks and measured aspects change row heights after the first layout),
  // until the user scrolls or jumps: re-deriving it from the interim position
  // would keep whichever row happened to be there in the short layout.
  const pending = useRef<{ anchor: GridAnchor; scrollTop: number } | null>(
    null,
  );
  const clearPending = useCallback(() => {
    pending.current = null;
  }, []);
  useLayoutEffect(() => {
    const grid = gridRef.current;
    if (!grid || height === 0) return;
    const previous = shownBoxes.current;
    shownBoxes.current = boxes;
    const sticky = stickyHeight(grid);
    let anchor: GridAnchor | undefined;
    let restoring = false;
    if (!restored.current) {
      restored.current = true;
      restoring = true;
      anchor = savedAnchors.get(restoreKey)?.anchor;
      if (anchor)
        pending.current = {
          anchor: { ...anchor },
          scrollTop: scrollParentOf(grid).scrollTop,
        };
    } else if (previous !== boxes && pending.current) {
      const scroller = scrollParentOf(grid);
      if (scroller.scrollTop === pending.current.scrollTop)
        anchor = pending.current.anchor;
      else clearPending();
    }
    if (!anchor && !restoring && previous !== boxes) {
      // A grid that got shorter below the view's end has already had its
      // scroll position clamped by the browser: use the one from before.
      const scroller = scrollParentOf(grid);
      const atEnd =
        scroller.scrollHeight - scroller.clientHeight - scroller.scrollTop < 1;
      const past = atEnd
        ? Math.max(scrolledPast(grid), lastPast.current)
        : scrolledPast(grid);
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
      if (pending.current) {
        pending.current.scrollTop = scrollParentOf(grid).scrollTop;
      }
      if (restoring) {
        justRestored.current = { sticky, scrolledPast: scrolledPast(grid) };
        requestAnimationFrame(() => {
          justRestored.current = null;
        });
      }
    }
  }, [boxes, height, restoreKey, clearPending]);

  // Content above the grid can move it without a scroll, so re-read the view
  // after each render. Unchanged values are not state changes.
  useLayoutEffect(() => {
    const grid = gridRef.current;
    if (grid && justRestored.current) {
      const sticky = stickyHeight(grid);
      if (
        sticky !== justRestored.current.sticky &&
        Math.abs(scrolledPast(grid) - justRestored.current.scrolledPast) < 2
      ) {
        // Deliberately cancels AssetListPage's toolbarVisible-flip compensation:
        // the page keeps the viewport still, whereas anchor restore wants the
        // restored anchor back at sticky + delta (not hidden under the bar).
        // Depends on AssetListPage's layout effect running after this one and
        // readView()'s setStickyTop flushing a commit before the rAF clears
        // justRestored; reordering those effects or dropping either half breaks
        // Back-to-a-scrolled-list or double-compensates.
        scrollParentOf(grid).scrollTop -= sticky - justRestored.current.sticky;
        justRestored.current = null;
      }
    }
    readView();
  });

  const savePosition = useCallback(() => {
    const grid = gridRef.current;
    if (!grid || !restored.current) return;
    // A restore still settling: what is saved is the position it is heading to.
    if (
      pending.current &&
      scrollParentOf(grid).scrollTop === pending.current.scrollTop
    )
      return;
    clearPending();
    const anchor = anchorAt(
      shownBoxes.current,
      scrolledPast(grid) + stickyHeight(grid),
    );
    if (anchor) savedAnchors.set(restoreKey, { anchor, aspect });
    else savedAnchors.delete(restoreKey);
  }, [restoreKey, clearPending, aspect]);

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
      clearPending();
      const scroller = scrollParentOf(grid);
      scroller.scrollTop += box.top - stickyHeight(grid) - scrolledPast(grid);
      jumped.current = { index, scrollTop: scroller.scrollTop };
      savePosition();
      readView();
    },
    [savePosition, readView, clearPending],
  );

  const lastGroup = groups.at(-1);
  const assetCount = lastGroup ? lastGroup.offset + lastGroup.count : 0;
  const { listedAssets, firstLoaded, lastLoaded } = useMemo(() => {
    const listedAssets = new Map<number, Asset>();
    let firstLoaded = assetCount;
    let lastLoaded = -1;
    for (const [index, asset] of assets) {
      // A chunk can include assets past the last group the server returned.
      if (index >= assetCount) continue;
      listedAssets.set(index, asset);
      firstLoaded = Math.min(firstLoaded, index);
      lastLoaded = Math.max(lastLoaded, index);
    }
    return { listedAssets, firstLoaded, lastLoaded };
  }, [assets, assetCount]);

  const navigate = useNavigate();
  const onOpen = useCallback(
    (id: number) => {
      savePosition();
      void navigate(`/assets/${id}`);
    },
    [navigate, savePosition],
  );
  const {
    tabStopIndex,
    focusedIndex,
    requestedIndex,
    toggle,
    shiftClick,
    gridProps,
  } = useGridKeyboard({
    gridRef,
    assets: listedAssets,
    assetCount,
    getTarget: (index, key, pageHeight) => {
      switch (key) {
        case "ArrowLeft":
          return { index: Math.max(0, index - 1), pastEnd: false };
        case "ArrowRight":
          return { index: Math.min(assetCount - 1, index + 1), pastEnd: false };
        case "Home":
          return { index: firstLoaded, pastEnd: false };
        case "End":
          return {
            index: lastLoaded,
            pastEnd: true,
            loadIndex: lastLoaded + 1 < assetCount ? lastLoaded + 1 : undefined,
          };
        default:
          return navigateSectionRows(boxes, GAP, index, key, pageHeight);
      }
    },
    selectedIds,
    selectAllMatching,
    canSelect,
    onToggle,
    onSelectRange,
    onClearSelection,
    onSelectAllMatching,
    onOpen,
    expandedId,
    onExpand: setExpandedId,
    // hasMore describes the server's section limit for selection notes.
    // Keyboard paging within the listed sections uses requestedIndex.
    hasMore: truncated,
  });

  // After the anchoring above, which a change of the boxes can scroll.
  const expansion = useExpandedTile({
    gridRef,
    expandedId,
    setExpandedId,
    anchor,
    stickyTop,
    headerHeight: SECTION_HEADER_HEIGHT,
    onOpen,
  });

  const mounted = boxes.filter(
    (b) => b.top + b.height >= range.top && b.top <= range.bottom,
  );
  const inWindow = (box: SectionBox, top: number, height: number) => {
    const y = box.top + SECTION_HEADER_HEIGHT + top;
    return y + height >= range.top && y <= range.bottom;
  };
  const mountedRows = mounted.map((box) => ({
    box,
    rows: box.rows.filter((row) => inWindow(box, row.top, heightOf(row.tiles))),
  }));

  const boxAt = (position: number) => {
    const box = boxes[lastAtOrBefore(boxes, position, (b) => b.group.offset)];
    return box &&
      position >= box.group.offset &&
      position < box.group.offset + box.group.count
      ? box
      : undefined;
  };
  const requestBox =
    requestedIndex === undefined ? undefined : boxAt(requestedIndex);
  const wanted = mountedRows
    .filter(({ rows }) => rows.length > 0)
    .map(({ box, rows }) => {
      const tiles = rows.at(-1)!.tiles;
      const { offset, count } = box.group;
      return `${offset}:${offset + count}:${offset + rows[0].tiles[0].index}:${offset + tiles[tiles.length - 1].index}`;
    });
  // Where the reveal goes: the asset if it is loaded, else its old position,
  // limited to the end of the list.
  const revealing = useReveal(reveal, onRevealed);
  let revealAt: number | undefined;
  if (reveal && revealing.pending && assetCount > 0) {
    revealAt =
      positionById.get(reveal.id) ?? Math.min(reveal.pos, assetCount - 1);
    if (!listedAssets.has(revealAt)) {
      // Its chunk isn't loaded: ask for it.
      const box = boxAt(revealAt);
      if (box)
        wanted.push(
          `${box.group.offset}:${box.group.offset + box.group.count}:${revealAt}:${revealAt}`,
        );
    }
  }
  if (requestBox && requestedIndex !== undefined) {
    const { offset, count } = requestBox.group;
    wanted.push(
      `${offset}:${offset + count}:${requestedIndex}:${requestedIndex}`,
    );
  }
  const wantKey = wanted.join();
  // After the layout effects of the commit, so the list's own start at the top
  // has already happened.
  useEffect(() => {
    const grid = gridRef.current;
    if (
      revealAt === undefined ||
      !grid ||
      !restored.current ||
      height === 0 ||
      !listedAssets.has(revealAt)
    )
      return;
    const box = boxAt(revealAt);
    if (!box) return;
    const index = revealAt - box.group.offset;
    const row =
      box.rows[lastAtOrBefore(box.rows, index, (r) => r.tiles[0].index)];
    const tile = row?.tiles.find((t) => t.index === index);
    if (!row || !tile) return;
    // Below the sticky toolbar and the section's sticky header.
    const tileTop = box.top + SECTION_HEADER_HEIGHT + row.top + (tile.top ?? 0);
    const want =
      tileTop - (stickyHeight(grid) + SECTION_HEADER_HEIGHT + GAP * 2);
    clearPending();
    scrollParentOf(grid).scrollTop += want - scrolledPast(grid);
    savePosition();
    readView();
    revealing.finish();
  });
  useEffect(() => {
    if (!wantKey) return;
    onWant(
      wantKey.split(",").map((part) => {
        const [start, end, first, last] = part.split(":").map(Number);
        return { start, end, first, last };
      }),
    );
  }, [wantKey, onWant]);

  const rendered = new Map(
    mountedRows.map(({ box, rows }) => [box, new Set(rows)]),
  );
  const pin = (position: number) => {
    const box = boxAt(position);
    if (!box?.rows.length) return;
    const row =
      box.rows[
        lastAtOrBefore(
          box.rows,
          position - box.group.offset,
          (r) => r.tiles[0].index,
        )
      ];
    if (!rendered.has(box)) rendered.set(box, new Set());
    rendered.get(box)!.add(row);
  };
  // Keep the focused row through scrolling and mount a requested destination
  // as soon as its chunk arrives, even outside the viewport.
  if (focusedIndex !== undefined) pin(focusedIndex);

  const renderedSections = [...rendered]
    .sort(([a], [b]) => a.top - b.top)
    .map(([box, rows]) => ({
      box,
      rows: [...rows]
        .sort((a, b) => a.top - b.top)
        .map((row) => ({
          row,
          rowIndex:
            box.rowOffset + lastAtOrBefore(box.rows, row.top, (r) => r.top) + 1,
          loaded: row.tiles.some((tile) =>
            assets.has(box.group.offset + tile.index),
          ),
        })),
    }));
  const hasRows = renderedSections.some(({ rows }) =>
    rows.some(({ loaded }) => loaded),
  );
  const tabStopMounted =
    tabStopIndex !== undefined &&
    renderedSections.some(({ box, rows }) =>
      rows.some(({ row }) =>
        row.tiles.some(
          (tile) => box.group.offset + tile.index === tabStopIndex,
        ),
      ),
    );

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
    <div>
      <div className="flex items-start gap-2">
        {/* The browser's scroll anchoring would correct the same shift twice. */}
        <div className="relative min-w-0 flex-1 [overflow-anchor:none]">
          {/* Section buttons have their own tab stops outside the tile grid. */}
          <div className="pointer-events-none absolute inset-0">
            {mounted.map((box) => {
              const { group } = box;
              const selected = isSelected(box);
              const name = sectionName(groupBy, group);
              const action = selected ? "Deselect" : "Select";
              return (
                <div
                  key={group.key}
                  className="absolute inset-x-0"
                  style={{ top: box.top, height: box.height }}
                >
                  <div
                    className="pointer-events-auto sticky z-[5] flex items-center justify-between gap-3 bg-neutral-950 text-sm"
                    style={{ top: stickyTop, height: SECTION_HEADER_HEIGHT }}
                  >
                    <h2 className="truncate font-medium text-neutral-200">
                      {sectionTitle(groupBy, group)}
                    </h2>
                    <button
                      type="button"
                      aria-label={`${action} ${name}`}
                      onClick={() => onSelectSection(group, !selected)}
                      disabled={selectAllMatching || busySection !== null}
                      title={
                        selectAllMatching
                          ? "Clear 'select all matching' to deselect individual assets"
                          : undefined
                      }
                      className="shrink-0 rounded px-2 py-1 text-xs text-indigo-400 hover:underline disabled:opacity-50"
                    >
                      {busySection === group.key ? "Selecting…" : action}
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
          <div
            ref={gridRef}
            role={hasRows ? "grid" : "group"}
            aria-label="Assets"
            aria-multiselectable={hasRows ? true : undefined}
            aria-rowcount={
              hasRows
                ? truncated || listedAssets.size < assetCount
                  ? -1
                  : rowCount
                : undefined
            }
            tabIndex={tabStopMounted ? undefined : 0}
            className="relative"
            style={
              {
                height,
                "--tile-scroll-top": `${stickyTop + SECTION_HEADER_HEIGHT + 8}px`,
              } as CSSProperties
            }
            {...gridProps}
            {...expansion.clickProps}
          >
            {renderedSections.map(({ box, rows }) => {
              const { group } = box;
              const loaded = rows.some(({ loaded }) => loaded);
              return (
                <div
                  key={group.key}
                  role={loaded ? "rowgroup" : undefined}
                  aria-hidden={loaded ? undefined : true}
                  aria-label={sectionName(groupBy, group)}
                  className="absolute inset-x-0"
                  style={{ top: box.top, height: box.height }}
                >
                  {rows.map(({ row, rowIndex, loaded }) => {
                    let left = 0;
                    return (
                      <div
                        key={row.tiles[0].index}
                        role={loaded ? "row" : undefined}
                        aria-rowindex={loaded ? rowIndex : undefined}
                        aria-hidden={loaded ? undefined : true}
                        className="absolute inset-x-0"
                        style={{
                          top: SECTION_HEADER_HEIGHT + row.top,
                          height: heightOf(row.tiles),
                          scrollMarginTop: SECTION_HEADER_HEIGHT,
                        }}
                      >
                        {row.tiles.map((tile, column) => {
                          const position = group.offset + tile.index;
                          const asset = assets.get(position);
                          const x = tile.left ?? left;
                          left = x + tile.width + GAP;
                          if (!asset) {
                            return (
                              <div
                                key={`position-${position}`}
                                data-testid="asset-placeholder"
                                aria-hidden="true"
                                className="absolute rounded bg-neutral-900"
                                style={{
                                  left: x,
                                  top: tile.top ?? 0,
                                  width: tile.width,
                                  height: tile.height,
                                }}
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
                              top={tile.top ?? 0}
                              cell={{
                                column: column + 1,
                                tabStop: position === tabStopIndex,
                                position,
                              }}
                              selected={
                                selectAllMatching
                                  ? selectable
                                  : selectedIds.has(asset.id)
                              }
                              selectable={selectable}
                              locked={selectAllMatching}
                              selecting={someSelected}
                              onToggle={toggle}
                              onShiftClick={shiftClick}
                              beforeNavigate={savePosition}
                              // An asset in several person sections opens in one of them.
                              expanded={
                                asset.id === expandedId &&
                                group.key === openKey &&
                                tile.index === openIndex
                              }
                              onExpandToggle={expansion.toggle}
                              stacks={stacks}
                            />
                          );
                        })}
                      </div>
                    );
                  })}
                </div>
              );
            })}
          </div>
        </div>
        {scrubber && (
          <div
            className="sticky w-14 shrink-0 self-start"
            style={{ top: stickyTop }}
          >
            {railHeight > 0 && (
              <TimelineScrubber
                groupBy={groupBy}
                groups={groups}
                current={current}
                height={railHeight}
                onJump={jump}
              />
            )}
          </div>
        )}
      </div>
      {loadFailed && (
        // Sticky: the end of a long list is far below the failed section.
        <div
          role="alert"
          className="sticky bottom-0 z-[5] bg-neutral-950 py-3 text-center text-xs text-red-400"
        >
          Failed to load some assets.{" "}
          <button type="button" onClick={onRetry} className="underline">
            Retry
          </button>
        </div>
      )}
      {truncated && (
        <p className="py-3 text-center text-xs text-neutral-400">
          Showing the first {groups.length.toLocaleString()} sections. Narrow
          the filters to see the rest.
        </p>
      )}
    </div>
  );
}
