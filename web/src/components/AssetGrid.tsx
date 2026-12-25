import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent,
  type MouseEvent,
} from "react";
import { Link, useNavigate } from "react-router";
import type { Asset } from "../api/types";
import { useGridKeyboard } from "../hooks/useGridKeyboard";
import { useReveal, type Reveal } from "../hooks/useReveal";
import { useAssetLink } from "../hooks/useAssetLink";
import { isVideo } from "../lib/assetView";
import {
  justifiedLayout,
  rowHeight as heightOf,
  squareLayout,
  type LayoutTile,
} from "../lib/justifiedLayout";
import {
  TILE_CONTROL_SELECTOR,
  useExpandedId,
  useExpandedTile,
} from "../hooks/useExpandedTile";
import { captureTimeTitle, formatCaptureTime } from "../lib/captureTime";
import { stripDetails } from "../lib/expandedTile";
import { isPeekKey } from "../hooks/usePeek";
import { ExpandedMedia, ExpandedStrip } from "./ExpandedTile";
import { navigateGrid } from "../lib/gridNavigation";
import { lastAtOrBefore } from "../lib/assetSections";
import { scrollParentOf } from "../lib/scrollParent";
import { thumbnailVersion } from "../lib/thumbnailVersion";
import type { StackView } from "../lib/stackTiles";
import { formatMediaTime, logColorProfileLabel } from "../lib/videoMetadata";
import Thumbnail from "./Thumbnail";
import PeekButton from "./PeekButton";
import FrameSetBadge from "./FrameSetBadge";
import PublishStateBadge from "./PublishStateBadge";
import {
  GAP,
  OVERSCAN_PX,
  scrolledPast,
  SMALL_SCREEN_COLUMNS,
  stickyHeight,
  useGridSize,
  useViewRange,
} from "../hooks/useGridWindow";

// On a narrower tile the widest problem marker would reach the checkbox and
// the preview button, so the markers go below them.
const MARKERS_BESIDE_CHECKBOX_PX = 156;

// Where each history entry's grid was scrolled to, relative to the grid's
// top, so browser back from an asset returns there.
const scrollPositions = new Map<string, number>();

interface AssetGridProps {
  assets: Asset[];
  rowHeight: number;
  // The history entry (location.key) the scroll position belongs to.
  restoreKey: string;
  selectedIds: Set<number>;
  selectAllMatching: boolean;
  canSelect: (a: Asset) => boolean;
  onToggle: (id: number) => void;
  onSelectRange: (add: number[], remove: number[], truncated?: boolean) => void;
  onClearSelection: () => void;
  // Absent where "select all matching" isn't offered.
  onSelectAllMatching?: () => void;
  hasMore: boolean;
  // The next page is being fetched.
  busy: boolean;
  loadFailed: boolean;
  onLoadMore: () => void;
  // The assets of the mounted rows.
  onVisibleChange: (ids: number[]) => void;
  onScroll: () => void;
  // The asset "Back to list" came from: loaded and scrolled into view once.
  reveal?: Reveal;
  onRevealed?: () => void;
  // Version stacks; absent where the list doesn't fold.
  stacks?: StackView;
}

// AssetGrid shows the asset list as justified rows. Only the rows near the
// viewport are mounted; the container keeps the full height, so the page
// scrolls like an ordinary document.
export default function AssetGrid({
  assets,
  rowHeight,
  restoreKey,
  selectedIds,
  selectAllMatching,
  canSelect,
  onToggle,
  onSelectRange,
  onClearSelection,
  onSelectAllMatching,
  hasMore,
  busy,
  loadFailed,
  onLoadMore,
  onVisibleChange,
  onScroll: onScrolled,
  reveal,
  onRevealed,
  stacks,
}: AssetGridProps) {
  const gridRef = useRef<HTMLDivElement>(null);
  const sentinelRef = useRef<HTMLDivElement>(null);
  const size = useGridSize(gridRef);
  const [range, updateRange] = useViewRange(gridRef);
  const [stickyTop, setStickyTop] = useState(0);
  const [expandedId, setExpandedId, anchor] = useExpandedId(
    gridRef,
    selectedIds,
    selectAllMatching,
    `${size.width}|${size.small}|${rowHeight}`,
  );
  const indexById = useMemo(
    () => new Map(assets.map((a, i) => [a.id, i])),
    [assets],
  );
  const found = expandedId === null ? -1 : (indexById.get(expandedId) ?? -1);
  // Gone from the list.
  if (expandedId !== null && found < 0) setExpandedId(null);
  const expandedIndex = found < 0 ? undefined : found;

  const place = useCallback(
    (expanded: number | undefined, anchorX?: number) => {
      const rows = size.small
        ? squareLayout(
            assets.length,
            size.width,
            SMALL_SCREEN_COLUMNS,
            GAP,
            expanded,
          )
        : justifiedLayout(
            assets.map((a) => ({
              aspect:
                a.displayWidth && a.displayHeight
                  ? a.displayWidth / a.displayHeight
                  : undefined,
            })),
            size.width,
            rowHeight,
            GAP,
            expanded,
            anchorX,
          );
      const placed: { top: number; tiles: LayoutTile[] }[] = [];
      let height = 0;
      for (const tiles of rows) {
        placed.push({ top: height, tiles });
        height += heightOf(tiles) + GAP;
      }
      return { rows: placed, height: Math.max(0, height - GAP) };
    },
    [assets, size, rowHeight],
  );
  const anchorX = anchor?.x;
  const layout = useMemo(
    () => place(expandedIndex, anchorX),
    [place, expandedIndex, anchorX],
  );
  // Back shows the list with nothing expanded, so the position is saved in
  // that layout's pixels.
  const open = expandedIndex !== undefined;
  const closed = useMemo(
    () => (open ? place(undefined) : undefined),
    [place, open],
  );

  // Content above the grid can move it without a scroll, so re-check the
  // window and sticky offset after each render. Unchanged values are not state changes.
  const readView = useCallback(() => {
    updateRange();
    if (gridRef.current) setStickyTop(stickyHeight(gridRef.current));
  }, [updateRange]);
  useLayoutEffect(readView);

  // Restore once, when the layout first has a height.
  const restored = useRef(false);
  useLayoutEffect(() => {
    const grid = gridRef.current;
    if (!grid || restored.current || layout.height === 0) return;
    restored.current = true;
    const saved = scrollPositions.get(restoreKey);
    if (saved !== undefined)
      scrollParentOf(grid).scrollTop += saved - scrolledPast(grid);
    updateRange();
  }, [layout.height, restoreKey, updateRange]);

  const revealing = useReveal(reveal, onRevealed);
  // The count a page was last asked for at, so a re-render doesn't ask twice.
  const askedAt = useRef(-1);
  // After the layout effects of the commit, so the list's own start at the top
  // has already happened.
  useEffect(() => {
    const grid = gridRef.current;
    if (
      !reveal ||
      !revealing.pending ||
      !grid ||
      !restored.current ||
      layout.height === 0
    )
      return;
    let target = indexById.get(reveal.id);
    if (target === undefined) {
      // Gone from the list (or moved): go to where it was, up to the end.
      if (reveal.pos < assets.length) target = reveal.pos;
      else if (!hasMore && !loadFailed) target = assets.length - 1;
      else {
        // Pages are loaded in order until the one holding the position is there.
        if (
          hasMore &&
          !busy &&
          !loadFailed &&
          askedAt.current !== assets.length
        ) {
          askedAt.current = assets.length;
          onLoadMore();
        }
        return;
      }
    }
    const row =
      layout.rows[lastAtOrBefore(layout.rows, target, (r) => r.tiles[0].index)];
    const tile = row?.tiles.find((t) => t.index === target);
    if (!row || !tile) return;
    // Below the sticky toolbar, like a tile scrolled to by the keyboard.
    const want = row.top + (tile.top ?? 0) - stickyHeight(grid) - GAP * 2;
    scrollParentOf(grid).scrollTop += want - scrolledPast(grid);
    updateRange();
    revealing.finish();
  }, [
    reveal,
    revealing,
    layout,
    indexById,
    assets.length,
    hasMore,
    busy,
    loadFailed,
    onLoadMore,
    updateRange,
  ]);

  const savePosition = useCallback(() => {
    if (!gridRef.current || !restored.current) return;
    let past = scrolledPast(gridRef.current);
    if (closed && past > 0) {
      // The same row's first asset, where it is with the tile closed.
      const row = layout.rows[lastAtOrBefore(layout.rows, past, (r) => r.top)];
      const same =
        closed.rows[
          lastAtOrBefore(
            closed.rows,
            row.tiles[0].index,
            (r) => r.tiles[0].index,
          )
        ];
      past += same.top - row.top;
    }
    scrollPositions.set(restoreKey, past);
  }, [restoreKey, layout, closed]);

  useLayoutEffect(() => {
    const onScroll = (e: Event) => {
      savePosition();
      readView();
      // Only a scroll that can move the grid, not one in a dialog or a panel.
      if (
        e.target instanceof Node &&
        gridRef.current &&
        e.target.contains(gridRef.current)
      )
        onScrolled();
    };
    // Capture: the scrolling element is <main>, and scroll doesn't bubble.
    window.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", readView);
    return () => {
      window.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("resize", readView);
    };
  }, [savePosition, readView, onScrolled]);

  // A new observer reports at once, so a page that didn't push the end out
  // of view is followed by the next one.
  useEffect(() => {
    const sentinel = sentinelRef.current;
    if (!sentinel || !hasMore || busy || loadFailed) return;
    const scroller = scrollParentOf(sentinel);
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) onLoadMore();
      },
      {
        root: scroller === document.scrollingElement ? null : scroller,
        rootMargin: `${OVERSCAN_PX}px 0px`,
      },
    );
    observer.observe(sentinel);
    return () => observer.disconnect();
  }, [assets.length, hasMore, busy, loadFailed, onLoadMore]);

  const navigate = useNavigate();
  const assetLink = useAssetLink();
  const onOpen = useCallback(
    (id: number) => {
      savePosition();
      const { to, state } = assetLink(id);
      void navigate(to, { state });
    },
    [assetLink, navigate, savePosition],
  );
  const assetsByPosition = useMemo(() => new Map(assets.entries()), [assets]);
  const { tabStopId, tabStopIndex, focusedId, toggle, shiftClick, gridProps } =
    useGridKeyboard({
      gridRef,
      assets: assetsByPosition,
      getTarget: (index, key, pageHeight) =>
        navigateGrid(layout.rows, GAP, index, key, pageHeight),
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
      hasMore,
      onLoadMore: busy || loadFailed ? undefined : onLoadMore,
    });

  const expansion = useExpandedTile({
    gridRef,
    expandedId,
    setExpandedId,
    anchor,
    stickyTop,
    onOpen,
  });

  const someSelected = selectAllMatching || selectedIds.size > 0;
  const inWindow = (row: (typeof layout.rows)[number]) =>
    row.top + heightOf(row.tiles) >= range.top && row.top <= range.bottom;
  const holds = (row: (typeof layout.rows)[number], id: number | undefined) =>
    row.tiles.some((tile) => assets[tile.index].id === id);
  // The focused tile's row stays mounted wherever the window is.
  const mounted = layout.rows
    .map((row, rowIndex) => ({ ...row, rowIndex }))
    .filter((row) => inWindow(row) || holds(row, focusedId));
  // With the tab stop's tile not mounted, the grid takes Tab itself.
  const tabStopMounted = mounted.some((row) => holds(row, tabStopId));

  const mountedIds = mounted
    .filter(inWindow)
    .flatMap((row) => row.tiles.map((tile) => assets[tile.index].id))
    .join();
  useEffect(() => {
    onVisibleChange(mountedIds ? mountedIds.split(",").map(Number) : []);
  }, [mountedIds, onVisibleChange]);

  return (
    <div>
      <div
        ref={gridRef}
        role="grid"
        aria-label="Assets"
        aria-multiselectable="true"
        // Unknown while there is more to load.
        aria-rowcount={hasMore ? -1 : layout.rows.length}
        className="relative w-full select-none"
        style={
          {
            height: layout.height,
            "--tile-scroll-top": `${stickyTop + 8}px`,
          } as CSSProperties
        }
        tabIndex={tabStopMounted ? undefined : 0}
        {...gridProps}
        {...expansion.clickProps}
      >
        {mounted.map((row) => {
          let left = 0;
          return (
            // Keyed by row number, so a tile keeps its DOM node (and focus)
            // while rows above it leave the window.
            <div
              key={row.rowIndex}
              role="row"
              aria-rowindex={row.rowIndex + 1}
              className="absolute inset-x-0"
              style={{ top: row.top, height: heightOf(row.tiles) }}
            >
              {row.tiles.map((tile, column) => {
                const asset = assets[tile.index];
                const x = tile.left ?? left;
                left = x + tile.width + GAP;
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
                      tabStop: tile.index === tabStopIndex,
                      position: tile.index,
                    }}
                    selected={
                      selectAllMatching ? selectable : selectedIds.has(asset.id)
                    }
                    selectable={selectable}
                    locked={selectAllMatching}
                    selecting={someSelected}
                    onToggle={toggle}
                    onShiftClick={shiftClick}
                    beforeNavigate={savePosition}
                    expanded={asset.id === expandedId}
                    onExpandToggle={expansion.toggle}
                    stacks={stacks}
                  />
                );
              })}
            </div>
          );
        })}
      </div>
      <div ref={sentinelRef} aria-hidden="true" className="h-px" />
      {loadFailed ? (
        <div role="alert" className="py-3 text-center text-xs text-red-400">
          Failed to load more assets.{" "}
          <button type="button" onClick={onLoadMore} className="underline">
            Retry
          </button>
        </div>
      ) : (
        hasMore &&
        busy && (
          <p className="py-3 text-center text-xs text-neutral-400">
            Loading more…
          </p>
        )
      )}
    </div>
  );
}

const marker = "rounded border px-1.5 py-0.5 text-[10px] font-medium";
const badge =
  "rounded bg-neutral-900/90 px-1.5 py-0.5 text-[11px] font-medium tabular-nums text-neutral-100";

interface TileProps {
  asset: Asset;
  tile: LayoutTile;
  left: number;
  top: number;
  selected: boolean;
  selectable: boolean;
  // "Select all matching" is on: individual tiles can't be deselected.
  locked: boolean;
  selecting: boolean;
  onToggle: (id: number, position?: number) => void;
  beforeNavigate: () => void;
  // Opens the tile, or closes it.
  expanded: boolean;
  onExpandToggle: (id: number) => void;
  // `position` is the tile's own, as one asset can show at several.
  onShiftClick?: (id: number, position?: number) => void;
  // Set where the tile is a grid cell with a roving tab stop; its link and
  // checkbox then leave the tab order.
  cell?: { column: number; tabStop: boolean; position: number };
  stacks?: StackView;
}

export function Tile({
  asset: a,
  tile,
  left,
  top,
  selected,
  selectable,
  locked,
  selecting,
  onToggle,
  beforeNavigate,
  expanded,
  onExpandToggle,
  onShiftClick,
  cell,
  stacks,
}: TileProps) {
  // One asset can show at several positions; ids stay unique.
  const infoId = cell
    ? `asset-tile-${a.id}-at-${cell.position}-info`
    : `asset-tile-${a.id}-info`;
  const stepRef = useRef<((by: 1 | -1) => void) | null>(null);
  const assetLink = useAssetLink();
  const match =
    a.smartMatch && isVideo(a)
      ? `match at ${formatMediaTime(a.smartMatch.frameMs)}`
      : a.transcriptMatch
        ? `At ${formatMediaTime(a.transcriptMatch.startMs)} · “${a.transcriptMatch.text}”`
        : undefined;
  // A set's frames are companions too; the frame set badge counts those.
  const companions = (a.companionCount ?? 0) - (a.frameSet?.foldedCount ?? 0);
  const capturedAt =
    a.capturedAtUnix === undefined
      ? undefined
      : formatCaptureTime(a.capturedAtUnix, a.captureUtcOffsetMin);
  const logLabel = logColorProfileLabel(a.colorProfile);
  // A version under an open root, or the root itself with its versions shown.
  const isVersion = stacks?.versionOf.has(a.id) ?? false;
  const versionCount = isVersion ? 0 : (a.stackCount ?? 0);
  const stackOpen = versionCount > 0 && (stacks?.open.has(a.id) ?? false);
  const grouped = isVersion || stackOpen;
  const rootName = isVersion ? stacks?.rootName?.(stacks.versionOf.get(a.id) ?? -1) : undefined;
  const versionLabel = rootName ? `version of ${rootName}` : "version";
  // Once something is selected, a plain click toggles the tile, and a
  // shift-click selects a range. When nothing is selected, a plain click
  // expands the tile, while double-click and modified clicks open the asset
  // page. The grid handles the double-click.
  const onClick = (e: MouseEvent<HTMLAnchorElement>) => {
    const control = (e.target as Element).closest(TILE_CONTROL_SELECTOR);
    if (control && control !== e.currentTarget) return;
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.altKey) return;
    if (e.shiftKey) {
      if (!onShiftClick) return;
      e.preventDefault();
      onShiftClick(a.id, cell?.position);
      return;
    }
    if (selecting) {
      e.preventDefault();
      if (selectable) onToggle(a.id, cell?.position);
      return;
    }
    if (e.detail === 0) {
      beforeNavigate();
      return;
    }
    e.preventDefault();
    // The second click of a double-click leaves the tile as the first put it.
    if (e.detail === 1) onExpandToggle(a.id);
  };

  // The grid's own keys are for the cell: a button or link of the expanded
  // tile keeps Enter and Space.
  const onControlKey = (e: KeyboardEvent) => {
    if (
      (e.key === "Enter" || e.key === " ") &&
      (e.target as Element).closest("[data-expanded-control]")
    ) {
      e.stopPropagation();
    }
  };

  const onKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    onControlKey(e);
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (isPeekKey(e)) {
      e.preventDefault();
      onExpandToggle(a.id);
    } else if (
      (e.key === "v" || e.key === "V") &&
      !e.shiftKey &&
      !e.repeat &&
      versionCount > 0 &&
      stacks &&
      e.target === e.currentTarget.querySelector("[data-asset-id]")
    ) {
      // The badge is out of the tab order, so the cell has a key for it.
      e.preventDefault();
      stacks.onToggle(a.id);
    } else if (expanded && e.key === "Escape") {
      // The tile closes first; the selection waits for a second Escape.
      e.preventDefault();
      e.stopPropagation();
      onExpandToggle(a.id);
    } else if (expanded && (e.key === "," || e.key === ".")) {
      e.preventDefault();
      stepRef.current?.(e.key === "." ? 1 : -1);
    }
  };

  const content = (
    <>
      {expanded ? (
        <ExpandedMedia asset={a} stepRef={stepRef} />
      ) : (
        <Thumbnail
          assetId={a.id}
          thumbState={a.thumbState}
          alt=""
          version={thumbnailVersion(a)}
          className="h-full w-full object-cover"
        />
      )}
      <Link
        {...assetLink(a.id)}
        tabIndex={cell && -1}
        aria-label={a.fileName}
        aria-describedby={infoId}
        onClick={onClick}
        data-tile-link
        className="absolute inset-0 focus:outline-none"
      />
      <input
        type="checkbox"
        tabIndex={cell && -1}
        aria-label={`Select ${a.fileName}`}
        checked={selected}
        disabled={!selectable || locked}
        title={
          locked
            ? "Clear 'select all matching' to deselect individual assets"
            : undefined
        }
        onChange={(e) => {
          if (onShiftClick && (e.nativeEvent as globalThis.MouseEvent).shiftKey)
            onShiftClick(a.id, cell?.position);
          else onToggle(a.id, cell?.position);
        }}
        className={`absolute left-1.5 top-1.5 h-4 w-4 rounded border-neutral-700 bg-neutral-800 accent-indigo-500 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100 ${
          selecting ? "opacity-100" : "opacity-0"
        }`}
      />
      {/* An expanded tile has its close button instead; this one's glyph would read as a word of its name. */}
      {!expanded && (
        <PeekButton
          asset={a}
          popup={false}
          tabIndex={cell && -1}
          onClick={(e) => {
            e.stopPropagation();
            onExpandToggle(a.id);
          }}
          className="left-7 top-1"
        />
      )}
      {expanded && (
        <ExpandedStrip
          asset={a}
          onClose={() => onExpandToggle(a.id)}
          beforeNavigate={beforeNavigate}
        />
      )}
    </>
  );

  return (
    <div
      data-testid="asset-tile"
      data-tile={a.id}
      data-tile-key={cell ? cell.position : a.id}
      data-expanded={expanded || undefined}
      data-stack-member={grouped ? (isVersion ? "version" : "root") : undefined}
      className={`group absolute overflow-hidden rounded has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-indigo-400 ${
        grouped ? "bg-sky-950 ring-1 ring-sky-500/60" : "bg-neutral-900"
      } ${selected ? "outline-2 outline-indigo-500" : ""}`}
      style={{ left, top, width: tile.width, height: tile.height }}
      onKeyDown={onKeyDown}
      onKeyUp={onControlKey}
    >
      {cell ? (
        // The cell holds no text of its own, so its short name doesn't
        // contradict what the tile shows; it does hold the thumbnail, whose
        // placeholder has a role a row may not own.
        <div
          role="gridcell"
          data-asset-id={a.id}
          data-grid-pos={cell.position}
          tabIndex={cell.tabStop ? 0 : -1}
          aria-colindex={cell.column}
          aria-selected={selected}
          aria-expanded={expanded || undefined}
          // An expanded tile shows its strip's text, which the name then holds.
          aria-label={[
            a.fileName,
            ...(expanded
              ? [stripDetails(a).join(" · "), "Open details"]
              : [
                  capturedAt !== undefined && captureTimeTitle(a.captureUtcOffsetMin)
                    ? `${capturedAt}, ${captureTimeTitle(a.captureUtcOffsetMin)}`
                    : capturedAt,
                ]),
            isVersion ? versionLabel : undefined,
            selected ? "selected" : "not selected",
          ]
            .filter(Boolean)
            .join(", ")}
          aria-describedby={infoId}
          className="absolute inset-0 scroll-mb-2 scroll-mt-[var(--tile-scroll-top,3.5rem)] focus:outline-none"
        >
          {content}
        </div>
      ) : (
        content
      )}
      <div id={infoId} className="pointer-events-none contents">
        <div
          className={`pointer-events-none absolute right-1 flex flex-col items-end gap-1 ${
            tile.width < MARKERS_BESIDE_CHECKBOX_PX ? "top-7" : "top-1"
          }`}
        >
          {a.lifecycleState === "MISSING" && (
            <span
              className={`${marker} border-red-800/60 bg-red-950 text-red-300`}
            >
              MISSING
            </span>
          )}
          {a.graphStatus === "NEEDS_REVIEW" && (
            <span
              className={`${marker} border-amber-800/60 bg-amber-950 text-amber-300`}
            >
              NEEDS_REVIEW
            </span>
          )}
          {a.hasMetadataConflicts && (
            <span
              className={`${marker} border-amber-800/60 bg-amber-950 text-amber-300`}
            >
              Metadata conflict
            </span>
          )}
        </div>
        <div
          className={
            expanded
              ? "sr-only"
              : "pointer-events-none absolute inset-x-0 bottom-0 flex flex-col"
          }
        >
          <div className="flex flex-col items-start gap-0.5 bg-neutral-900/90 px-1.5 py-1 text-[11px] text-neutral-100 opacity-0 group-hover:opacity-100 group-focus-within:opacity-100">
            {/* A cell's name already says these two, so its description skips them. */}
            <span
              aria-hidden={cell && true}
              className="w-full truncate font-medium"
            >
              {a.fileName}
            </span>
            {capturedAt !== undefined && (
              <span aria-hidden={cell && true} className="w-full truncate" title={captureTimeTitle(a.captureUtcOffsetMin)}>
                {capturedAt}
              </span>
            )}
            {a.qualityScore !== undefined && (
              <span>Quality {Math.round(a.qualityScore)}/100</span>
            )}
          </div>
          <div className="flex flex-wrap justify-end gap-1 p-1 empty:hidden">
            {a.frameSet && (
              <FrameSetBadge frameSet={a.frameSet} className="mr-auto" />
            )}
            {/* A gridcell of its own, so the button is reachable as a
                separate cell even though it lives in the described subtree
                (its label joins the tile's description). Its tab stop is the
                cell's V key. */}
            {!expanded && versionCount > 0 && stacks && (
              <span role={cell && "gridcell"} className="pointer-events-auto">
                <button
                  type="button"
                  tabIndex={cell && -1}
                  aria-expanded={stackOpen}
                  aria-busy={stackOpen && stacks.loading.has(a.id) ? true : undefined}
                  aria-label={`+${versionCount} version${versionCount === 1 ? "" : "s"} of ${a.fileName}${
                    stackOpen && stacks.failed.has(a.id) ? ", failed to load" : ""
                  }`}
                  onClick={(e) => {
                    e.stopPropagation();
                    stacks.onToggle(a.id);
                  }}
                  onDoubleClick={(e) => e.stopPropagation()}
                  className={`${badge} inline-flex shrink-0 items-center gap-1 border border-sky-500/60 hover:bg-sky-900`}
                >
                  <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true" className="h-3 w-3">
                    <rect x="1.75" y="5.75" width="8.5" height="8.5" rx="1" />
                    <rect x="5.75" y="1.75" width="8.5" height="8.5" rx="1" />
                  </svg>
                  +{versionCount}
                  {stackOpen && stacks.failed.has(a.id) ? " (failed)" : ""}
                </button>
              </span>
            )}
            {companions > 0 && (
              <span className={`${badge} inline-flex items-center gap-1`}>
                <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" className="h-3 w-3">
                  <path d="M13.5 7.5 8 13a3.2 3.2 0 0 1-4.5-4.5l6-6a2.1 2.1 0 0 1 3 3l-6 6a1 1 0 0 1-1.5-1.5L9 4.5" />
                </svg>
                <span aria-hidden="true">{companions}</span>
                <span className="sr-only">
                  {companions} companion{companions === 1 ? "" : "s"}
                </span>
              </span>
            )}
            <PublishStateBadge state={a.publishState} />
            {a.cameraPair && <span className={badge}>RAW+JPEG</span>}
            {logLabel && <span className={badge}>{logLabel}</span>}
            {a.durationSec !== undefined && (
              <span className={badge}>
                {formatMediaTime(a.durationSec * 1000)}
              </span>
            )}
          </div>
          {match && (
            <div className="truncate bg-neutral-900/90 px-1.5 py-0.5 text-[11px] text-neutral-100">
              {match}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
