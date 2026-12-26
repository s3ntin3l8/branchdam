import { useEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate } from "react-router";
import type { Asset, RetireCandidate } from "../api/types";
import { useAsset } from "../hooks/queries";
import { useAssetLink } from "../hooks/useAssetLink";
import { useGridKeyboard } from "../hooks/useGridKeyboard";
import { useGridSize } from "../hooks/useGridWindow";
import { isPeekKey, usePeek } from "../hooks/usePeek";
import { navigateGrid } from "../lib/gridNavigation";
import { thumbnailVersion } from "../lib/thumbnailVersion";
import PeekButton from "./PeekButton";
import Thumbnail from "./Thumbnail";

const GAP = 12;
const MIN_TILE_PX = 200;
// Every tile reads its own asset, so a long list is shown in steps.
const STEP = 60;

interface ReviewGridProps {
  items: RetireCandidate[];
  // Candidate ids.
  selected: Set<number>;
  onSelectedChange: (next: Set<number>) => void;
  // Why the last action failed, by candidate id.
  errors: Map<number, string>;
  deviceName: (agentId: string) => string;
}

// ReviewGrid selects like the asset grid (the same keyboard hook), with the
// candidate id in the place of the asset id.
export default function ReviewGrid({ items, selected, onSelectedChange, errors, deviceName }: ReviewGridProps) {
  const gridRef = useRef<HTMLDivElement>(null);
  const { width } = useGridSize(gridRef);
  const columns = Math.max(1, Math.floor((width + GAP) / (MIN_TILE_PX + GAP)));
  const [limit, setLimit] = useState(STEP);
  const shown = items.slice(0, limit);

  // The hook only reads an entry's id. It is the node's, as data-asset-id is what the peek returns focus to; a
  // node is listed once per reason, so it is unique within a tab.
  const entries = useMemo(
    () => new Map(items.slice(0, limit).map((c, i) => [i, { id: c.nodeId } as Asset])),
    [items, limit],
  );
  const rows: RetireCandidate[][] = [];
  for (let i = 0; i < shown.length; i += columns) rows.push(shown.slice(i, i + columns));
  // Equal cells: navigation only needs which row and column a position is in.
  const navRows = rows.map((row, r) => ({
    top: r,
    tiles: row.map((_, column) => ({ index: r * columns + column, width: 1, height: 1 })),
  }));

  const navigate = useNavigate();
  const assetLink = useAssetLink();
  const candidateOf = new Map(items.map((c) => [c.nodeId, c.id]));
  const selectedNodes = new Set(items.filter((c) => selected.has(c.id)).map((c) => c.nodeId));
  const update = (add: number[], remove: number[]) => {
    const next = new Set(selected);
    for (const nodeId of remove) next.delete(candidateOf.get(nodeId)!);
    for (const nodeId of add) next.add(candidateOf.get(nodeId)!);
    onSelectedChange(next);
  };
  const { tabStopIndex, toggle, shiftClick, gridProps } = useGridKeyboard({
    gridRef,
    assets: entries,
    getTarget: (index, key, pageHeight) => navigateGrid(navRows, 0, index, key, pageHeight / MIN_TILE_PX),
    selectedIds: selectedNodes,
    selectAllMatching: false,
    canSelect: () => true,
    onToggle: (id) => (selectedNodes.has(id) ? update([], [id]) : update([id], [])),
    onSelectRange: update,
    onClearSelection: () => onSelectedChange(new Set()),
    // Ctrl+A takes the whole tab, the tiles not shown yet included.
    onSelectAllMatching: () => onSelectedChange(new Set(items.map((c) => c.id))),
    onOpen: (id) => {
      const { to, state } = assetLink(id);
      void navigate(to, { state });
    },
    hasMore: limit < items.length,
    onLoadMore: () => setLimit((n) => n + STEP),
  });

  return (
    <>
      <div
        ref={gridRef}
        role="grid"
        aria-label="Files to review"
        aria-multiselectable="true"
        className="select-none space-y-3"
        {...gridProps}
      >
        {rows.map((row, r) => (
          <div
            key={r}
            role="row"
            className="grid gap-3"
            style={{ gridTemplateColumns: `repeat(${columns}, minmax(0, 1fr))` }}
          >
            {row.map((c, column) => (
              <ReviewTile
                key={c.id}
                candidate={c}
                position={r * columns + column}
                tabStop={r * columns + column === tabStopIndex}
                selected={selected.has(c.id)}
                selecting={selected.size > 0}
                pairSelected={c.pairedWith !== undefined && selectedNodes.has(c.pairedWith.nodeId)}
                error={errors.get(c.id)}
                deviceName={deviceName}
                onToggle={toggle}
                onShiftClick={shiftClick}
              />
            ))}
          </div>
        ))}
      </div>
      {limit < items.length && (
        <button
          type="button"
          onClick={() => setLimit((n) => n + STEP)}
          className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-xs text-neutral-300 hover:bg-neutral-700"
        >
          Show more ({items.length - limit} left)
        </button>
      )}
    </>
  );
}

// The film and pair-partner links stay in the tab order, unlike the tile's other controls: the grid has no key
// that opens them, so Tab is their only keyboard route.
function FilmLink({ nodeId }: { nodeId: number }) {
  const { data } = useAsset(nodeId);
  return (
    <Link to={`/assets/${nodeId}`} className="text-indigo-400 underline">
      {data?.fileName ?? `film ${nodeId}`}
    </Link>
  );
}

interface TileProps {
  candidate: RetireCandidate;
  position: number;
  tabStop: boolean;
  selected: boolean;
  selecting: boolean;
  pairSelected: boolean;
  error?: string;
  deviceName: (agentId: string) => string;
  onToggle: (id: number, position?: number) => void;
  onShiftClick: (id: number, position?: number) => void;
}

function ReviewTile({
  candidate: c,
  position,
  tabStop,
  selected,
  selecting,
  pairSelected,
  error,
  deviceName,
  onToggle,
  onShiftClick,
}: TileProps) {
  const cellRef = useRef<HTMLDivElement>(null);
  const { data: asset } = useAsset(c.nodeId);
  const peek = usePeek();
  useEffect(() => {
    if (asset) peek?.refresh(asset);
  }, [peek, asset]);
  const togglePeek = () => {
    const cell = cellRef.current;
    if (asset && cell) peek?.toggle({ asset, anchor: cell, returnTo: cell });
  };

  return (
    <div
      ref={cellRef}
      role="gridcell"
      aria-selected={selected}
      tabIndex={tabStop ? 0 : -1}
      // The keyboard hook and the peek key tiles by these.
      data-asset-id={c.nodeId}
      data-grid-pos={position}
      data-testid="review-tile"
      onKeyDown={(e) => {
        // A link or button in the tile keeps Enter and Space from the grid.
        if ((e.key === "Enter" || e.key === " ") && (e.target as Element).closest("a, button")) {
          e.stopPropagation();
          return;
        }
        if (!isPeekKey(e)) return;
        e.preventDefault();
        togglePeek();
      }}
      onClick={(e) => {
        if ((e.target as Element).closest("a, button, input")) return;
        if (e.shiftKey) onShiftClick(c.nodeId, position);
        else onToggle(c.nodeId, position);
      }}
      className={`group min-w-0 cursor-pointer rounded-lg border bg-neutral-900 p-2 focus:outline-none focus-visible:ring-2 focus-visible:ring-indigo-400 ${
        selected ? "border-indigo-500" : "border-neutral-800"
      }`}
    >
      <div className="relative aspect-video overflow-hidden rounded bg-neutral-950">
        {asset && (
          <Thumbnail
            assetId={c.nodeId}
            thumbState={asset.thumbState}
            version={thumbnailVersion(asset)}
            alt=""
            className="h-full w-full object-cover"
          />
        )}
        <input
          type="checkbox"
          tabIndex={-1}
          checked={selected}
          aria-label={`Select ${c.fileName}`}
          onChange={() => {}}
          onClick={(e) => {
            if (e.shiftKey) onShiftClick(c.nodeId, position);
            else onToggle(c.nodeId, position);
          }}
          className={`absolute left-1 top-1 h-4 w-4 ${
            selecting ? "" : "opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100"
          }`}
        />
        {asset && (
          <PeekButton
            asset={asset}
            tabIndex={-1}
            className="right-1 top-1"
            onClick={(e) => {
              e.stopPropagation();
              togglePeek();
            }}
          />
        )}
      </div>
      <div className="mt-2 space-y-1 text-xs text-neutral-400">
        <Link
          to={`/assets/${c.nodeId}`}
          tabIndex={-1}
          className="block truncate text-sm text-neutral-100 hover:underline"
          title={c.filePath}
        >
          {c.fileName}
        </Link>
        {c.usedInFinal && c.trigger !== "USED_IN_FINAL" && (
          <p className="text-amber-300">Used in a film: not moved to trash</p>
        )}
        {c.finalNodeIds.length > 0 && (
          <p>
            In{" "}
            {c.finalNodeIds.map((id, i) => (
              <span key={id}>
                {i > 0 && ", "}
                <FilmLink nodeId={id} />
              </span>
            ))}
          </p>
        )}
        {c.trigger === "DEVICE_DELETE" && c.agentIds.length > 0 && (
          <p>Deleted on {c.agentIds.map(deviceName).join(", ")}</p>
        )}
        {c.pairedWith && (
          <p>
            RAW+JPEG pair with{" "}
            <Link to={`/assets/${c.pairedWith.nodeId}`} className="text-indigo-400 underline">
              {c.pairedWith.fileName}
            </Link>
            {!pairSelected && " (not selected)"}
          </p>
        )}
        {error && <p className="text-red-400">Failed: {error}</p>}
      </div>
    </div>
  );
}
