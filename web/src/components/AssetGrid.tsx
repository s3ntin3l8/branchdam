import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent } from "react";
import { Link } from "react-router";
import type { Asset } from "../api/types";
import { isVideo } from "../lib/assetView";
import { justifiedLayout, squareLayout, type LayoutTile } from "../lib/justifiedLayout";
import { scrollParentOf } from "../lib/scrollParent";
import { thumbnailVersion } from "../lib/thumbnailVersion";
import { formatMediaTime } from "../lib/videoMetadata";
import Thumbnail from "./Thumbnail";

const GAP = 4;
// Below this viewport width the grid is three columns of squares.
const SMALL_SCREEN_PX = 640;
const SMALL_SCREEN_COLUMNS = 3;
// On a narrower tile the widest problem marker would reach the checkbox, so
// the markers go below it.
const MARKERS_BESIDE_CHECKBOX_PX = 132;
// How far outside the viewport rows stay mounted, and the step the mounted
// window moves in.
const OVERSCAN_PX = 600;
const WINDOW_STEP_PX = 200;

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
  hasMore: boolean;
  // The next page is being fetched.
  busy: boolean;
  loadFailed: boolean;
  onLoadMore: () => void;
  // The assets of the mounted rows.
  onVisibleChange: (ids: number[]) => void;
  onScroll: () => void;
}

// scrolledPast is how many pixels of the grid are above its scroller's top.
function scrolledPast(grid: Element): number {
  const scroller = scrollParentOf(grid);
  const top = scroller === document.scrollingElement ? 0 : scroller.getBoundingClientRect().top;
  return top - grid.getBoundingClientRect().top;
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
  hasMore,
  busy,
  loadFailed,
  onLoadMore,
  onVisibleChange,
  onScroll: onScrolled,
}: AssetGridProps) {
  const gridRef = useRef<HTMLDivElement>(null);
  const sentinelRef = useRef<HTMLDivElement>(null);
  const [size, setSize] = useState({ width: 0, small: false });
  const [range, setRange] = useState({ top: -OVERSCAN_PX, bottom: window.innerHeight + OVERSCAN_PX });

  useLayoutEffect(() => {
    const grid = gridRef.current;
    if (!grid) return;
    const measure = () => {
      const width = grid.offsetWidth;
      const small = window.innerWidth < SMALL_SCREEN_PX;
      setSize((prev) => (prev.width === width && prev.small === small ? prev : { width, small }));
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(grid);
    window.addEventListener("resize", measure);
    return () => {
      observer.disconnect();
      window.removeEventListener("resize", measure);
    };
  }, []);

  const layout = useMemo(() => {
    const rows = size.small
      ? squareLayout(assets.length, size.width, SMALL_SCREEN_COLUMNS, GAP)
      : justifiedLayout(
          assets.map((a) => ({ aspect: a.displayWidth && a.displayHeight ? a.displayWidth / a.displayHeight : undefined })),
          size.width,
          rowHeight,
          GAP,
        );
    const placed: { top: number; tiles: LayoutTile[] }[] = [];
    let height = 0;
    for (const tiles of rows) {
      placed.push({ top: height, tiles });
      height += tiles[0].height + GAP;
    }
    return { rows: placed, height: Math.max(0, height - GAP) };
  }, [assets, size, rowHeight]);

  const updateRange = useCallback(() => {
    const grid = gridRef.current;
    if (!grid) return;
    const viewTop = Math.floor(-grid.getBoundingClientRect().top / WINDOW_STEP_PX) * WINDOW_STEP_PX;
    const top = viewTop - OVERSCAN_PX;
    // The first screenful stays mounted while the grid is still below the fold.
    const bottom = Math.max(viewTop, 0) + window.innerHeight + WINDOW_STEP_PX + OVERSCAN_PX;
    setRange((prev) => (prev.top === top && prev.bottom === bottom ? prev : { top, bottom }));
  }, []);

  // Content above the grid can move it without a scroll, so re-check the
  // window after each render. An unchanged window is not a state change.
  useLayoutEffect(updateRange);

  // Restore once, when the layout first has a height.
  const restored = useRef(false);
  useLayoutEffect(() => {
    const grid = gridRef.current;
    if (!grid || restored.current || layout.height === 0) return;
    restored.current = true;
    const saved = scrollPositions.get(restoreKey);
    if (saved !== undefined) scrollParentOf(grid).scrollTop += saved - scrolledPast(grid);
    updateRange();
  }, [layout.height, restoreKey, updateRange]);

  const savePosition = useCallback(() => {
    if (gridRef.current && restored.current) scrollPositions.set(restoreKey, scrolledPast(gridRef.current));
  }, [restoreKey]);

  useLayoutEffect(() => {
    const onScroll = (e: Event) => {
      savePosition();
      updateRange();
      // Only a scroll that can move the grid, not one in a dialog or a panel.
      if (e.target instanceof Node && gridRef.current && e.target.contains(gridRef.current)) onScrolled();
    };
    // Capture: the scrolling element is <main>, and scroll doesn't bubble.
    window.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", updateRange);
    return () => {
      window.removeEventListener("scroll", onScroll, true);
      window.removeEventListener("resize", updateRange);
    };
  }, [savePosition, updateRange, onScrolled]);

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
      { root: scroller === document.scrollingElement ? null : scroller, rootMargin: `${OVERSCAN_PX}px 0px` },
    );
    observer.observe(sentinel);
    return () => observer.disconnect();
  }, [assets.length, hasMore, busy, loadFailed, onLoadMore]);

  const someSelected = selectAllMatching || selectedIds.size > 0;
  const mounted = layout.rows.filter((row) => row.top + row.tiles[0].height >= range.top && row.top <= range.bottom);

  const mountedIds = mounted.flatMap((row) => row.tiles.map((tile) => assets[tile.index].id)).join();
  useEffect(() => {
    onVisibleChange(mountedIds ? mountedIds.split(",").map(Number) : []);
  }, [mountedIds, onVisibleChange]);

  return (
    <div>
      <div ref={gridRef} className="relative w-full" style={{ height: layout.height }}>
        {mounted
          // One flat list, so a tile keeps its DOM node (and focus) while rows
          // above it leave the window.
          .flatMap((row) => {
            let left = 0;
            return row.tiles.map((tile) => {
              const asset = assets[tile.index];
              const x = left;
              left += tile.width + GAP;
              const selectable = canSelect(asset);
              return (
                <Tile
                  key={asset.id}
                  asset={asset}
                  tile={tile}
                  left={x}
                  top={row.top}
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
        hasMore && busy && <p className="py-3 text-center text-xs text-neutral-400">Loading more…</p>
      )}
    </div>
  );
}

const marker = "rounded border px-1.5 py-0.5 text-[10px] font-medium";
const badge = "rounded bg-neutral-900/90 px-1.5 py-0.5 text-[11px] font-medium tabular-nums text-neutral-100";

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
  onToggle: (id: number) => void;
  onOpen: () => void;
}

function Tile({ asset: a, tile, left, top, selected, selectable, locked, selecting, onToggle, onOpen }: TileProps) {
  const infoId = `asset-tile-${a.id}-info`;
  const match =
    a.smartMatch && isVideo(a)
      ? `match at ${formatMediaTime(a.smartMatch.frameMs)}`
      : a.transcriptMatch
        ? `At ${formatMediaTime(a.transcriptMatch.startMs)} · “${a.transcriptMatch.text}”`
        : undefined;
  const companions = a.companionCount ?? 0;

  // Once something is selected, a plain click toggles the tile. Modified
  // clicks still open the asset in a new tab or window.
  const onClick = (e: MouseEvent) => {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    if (!selecting) {
      onOpen();
      return;
    }
    e.preventDefault();
    if (selectable) onToggle(a.id);
  };

  return (
    <div
      data-testid="asset-tile"
      className={`group absolute overflow-hidden rounded bg-neutral-900 has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-indigo-400 ${
        selected ? "outline-2 outline-indigo-500" : ""
      }`}
      style={{ left, top, width: tile.width, height: tile.height }}
    >
      <Thumbnail
        assetId={a.id}
        thumbState={a.thumbState}
        alt=""
        version={thumbnailVersion(a)}
        className="h-full w-full object-cover"
      />
      <Link to={`/assets/${a.id}`} aria-label={a.fileName} aria-describedby={infoId} onClick={onClick} className="absolute inset-0 focus:outline-none" />
      <input
        type="checkbox"
        aria-label={`Select ${a.fileName}`}
        checked={selected}
        disabled={!selectable || locked}
        title={locked ? "Clear 'select all matching' to deselect individual assets" : undefined}
        onChange={() => onToggle(a.id)}
        className={`absolute left-1.5 top-1.5 h-4 w-4 rounded border-neutral-700 bg-neutral-800 accent-indigo-500 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100 ${
          selecting ? "opacity-100" : "opacity-0"
        }`}
      />
      <div id={infoId} className="pointer-events-none contents">
        <div
          className={`pointer-events-none absolute right-1 flex flex-col items-end gap-1 ${
            tile.width < MARKERS_BESIDE_CHECKBOX_PX ? "top-7" : "top-1"
          }`}
        >
          {a.lifecycleState === "MISSING" && (
            <span className={`${marker} border-red-800/60 bg-red-950 text-red-300`}>MISSING</span>
          )}
          {a.graphStatus === "NEEDS_REVIEW" && (
            <span className={`${marker} border-amber-800/60 bg-amber-950 text-amber-300`}>NEEDS_REVIEW</span>
          )}
          {a.hasMetadataConflicts && (
            <span className={`${marker} border-amber-800/60 bg-amber-950 text-amber-300`}>Metadata conflict</span>
          )}
        </div>
        <div className="pointer-events-none absolute inset-x-0 bottom-0 flex flex-col">
          <div className="flex flex-col items-start gap-0.5 bg-neutral-900/90 px-1.5 py-1 text-[11px] text-neutral-100 opacity-0 group-hover:opacity-100 group-focus-within:opacity-100">
            <span className="w-full truncate font-medium">{a.fileName}</span>
            {a.capturedAtUnix !== undefined && (
              <span className="w-full truncate">{new Date(a.capturedAtUnix * 1000).toLocaleString()}</span>
            )}
            {a.qualityScore !== undefined && <span>Quality {Math.round(a.qualityScore)}/100</span>}
          </div>
          <div className="flex justify-end gap-1 p-1 empty:hidden">
            {companions > 0 && (
              <span className={badge}>
                <span aria-hidden="true">⧉ {companions}</span>
                <span className="sr-only">
                  {companions} companion{companions === 1 ? "" : "s"}
                </span>
              </span>
            )}
            {a.durationSec !== undefined && <span className={badge}>{formatMediaTime(a.durationSec * 1000)}</span>}
          </div>
          {match && <div className="truncate bg-neutral-900/90 px-1.5 py-0.5 text-[11px] text-neutral-100">{match}</div>}
        </div>
      </div>
    </div>
  );
}
