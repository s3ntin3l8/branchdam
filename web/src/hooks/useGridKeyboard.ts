import {
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type FocusEvent,
  type KeyboardEvent,
  type MouseEvent,
  type RefObject,
} from "react";
import type { Asset } from "../api/types";
import { isNavKey, type NavKey, type NavTarget } from "../lib/gridNavigation";
import { scrollParentOf } from "../lib/scrollParent";

interface GridKeyboardOptions {
  gridRef: RefObject<HTMLDivElement | null>;
  assets: ReadonlyMap<number, Asset>;
  // End may focus the last loaded tile and also request the next one.
  getTarget: (index: number, key: NavKey, pageHeight: number) => NavTarget & { loadIndex?: number };
  // The number of positions in a sectioned list, including unloaded ones.
  assetCount?: number;
  selectedIds: Set<number>;
  selectAllMatching: boolean;
  canSelect: (a: Asset) => boolean;
  onToggle: (id: number) => void;
  // Adds and removes ids at once. `truncated` updates the loaded-only note;
  // undefined keeps it unless the range shrank.
  onSelectRange: (add: number[], remove: number[], truncated?: boolean) => void;
  onClearSelection: () => void;
  // Absent where "select all matching" isn't offered.
  onSelectAllMatching?: () => void;
  onOpen: (id: number) => void;
  // Left and Right on the expanded tile expand the one they move to.
  expandedId?: number | null;
  onExpand?: (id: number) => void;
  hasMore: boolean;
  onLoadMore?: () => void;
}

// useGridKeyboard gives the grid one roving tab stop, its keys and range
// selection. Each tile is an element with data-asset-id. The focused and
// anchor tiles are held as asset ids, since a refresh shifts positions.
export function useGridKeyboard({
  gridRef,
  assets,
  getTarget,
  assetCount,
  selectedIds,
  selectAllMatching,
  canSelect,
  onToggle,
  onSelectRange,
  onClearSelection,
  onSelectAllMatching,
  onOpen,
  expandedId,
  onExpand,
  hasMore,
  onLoadMore,
}: GridKeyboardOptions) {
  // The last focused tile, and where it was in case it leaves the list.
  // `expand` leaves the scrolling to the expanded tile.
  const [focused, setFocused] = useState<{ id: number; index: number; scroll?: boolean; expand?: boolean } | null>(null);
  const [enteredGrid, setEnteredGrid] = useState(false);
  // Where ranges start, and the ids the current range added: a shorter range
  // from the same anchor takes those back.
  const anchor = useRef<{ id: number; index: number } | null>(null);
  const rangeAdded = useRef<number[]>([]);
  const rangeWasIncomplete = useRef(false);
  // A tile toggled off stays the anchor, even as the last selected one.
  const toggled = useRef(false);
  const lastScrolled = useRef<typeof focused>(null);
  const hasFocus = useRef(false);

  // A move into an unloaded chunk keeps its source focused until the target
  // is mounted. End can also request the next chunk without moving there.
  const [request, setRequest] = useState<{
    index: number;
    move?: { sourceId: number; sourceIndex: number; key: NavKey; pageHeight: number; expand: boolean };
  } | null>(null);
  const positions = useMemo(() => {
    const ordered = [...assets.keys()].sort((a, b) => a - b);
    return { ordered, byId: new Map(ordered.map((index) => [assets.get(index)!.id, index])) };
  }, [assets]);
  // An asset can sit at several positions (the person sections): the
  // focused tile keeps its own while that position still holds it.
  const tabStop =
    (focused && (assets.get(focused.index)?.id === focused.id ? focused.index : positions.byId.get(focused.id))) ??
    positions.ordered.find((index) => index >= (focused?.index ?? 0)) ??
    positions.ordered.at(-1);
  const tabStopId = tabStop === undefined ? undefined : assets.get(tabStop)?.id;

  // Where an asset is: the given position while it still holds it, else its
  // last one. One asset can sit at several positions.
  function positionOf(id: number, index: number | undefined) {
    return index !== undefined && assets.get(index)?.id === id ? index : positions.byId.get(id);
  }

  // A tile is found by its position: one asset can show at several.
  const cellOf = (index: number) => gridRef.current?.querySelector<HTMLElement>(`[data-grid-pos="${index}"]`);

  if (request?.move?.expand && request.move.sourceId !== expandedId) {
    // The tile was closed, or another one opened, while its neighbour loaded.
    setRequest({ index: request.index });
  } else if (request && assetCount !== undefined && request.index >= assetCount) {
    setRequest(null);
  } else if (request && assets.has(request.index)) {
    const source = request.move && positionOf(request.move.sourceId, request.move.sourceIndex);
    if (request.move && source !== undefined) {
      // The requested assets may reflow their rows as their dimensions
      // replace the estimates. Use the actual layout for the move.
      const { index } = getTarget(source, request.move.key, request.move.pageHeight);
      const destination = assets.get(index);
      if (destination) {
        const { expand } = request.move;
        setFocused({ id: destination.id, index, scroll: true, expand });
        if (expand) onExpand?.(destination.id);
        setRequest(null);
      } else {
        setRequest({ ...request, index });
      }
    } else {
      setRequest(null);
    }
  }

  useLayoutEffect(() => {
    if (focused?.scroll && focused !== lastScrolled.current && tabStop !== undefined) {
      const cell = cellOf(tabStop);
      if (!cell) return;
      lastScrolled.current = focused;
      cell.focus({ preventScroll: true });
      if (!focused.expand) cell.scrollIntoView?.({ block: "nearest" });
      return;
    }
    // A relayout can replace the focused cell even when its row is pinned.
    // The grid itself can also receive Tab while the first chunk is loading.
    if (
      tabStop !== undefined &&
      (document.activeElement === gridRef.current || (hasFocus.current && document.activeElement === document.body))
    ) {
      cellOf(tabStop)?.focus({ preventScroll: true });
    }
  });

  const setAnchor = (id: number | null, index?: number) => {
    anchor.current = id === null ? null : { id, index: index ?? positions.byId.get(id) ?? -1 };
    rangeAdded.current = [];
    rangeWasIncomplete.current = false;
  };

  // Emptied from outside (the bulk bar, a filter change, a finished batch):
  // a later range must not start at the old anchor.
  useLayoutEffect(() => {
    if (selectedIds.size === 0 && !selectAllMatching && !toggled.current) setAnchor(null);
    toggled.current = false;
  }, [selectedIds, selectAllMatching]);

  const toggle = (id: number, index?: number) => {
    if (selectAllMatching) return;
    setAnchor(id, index);
    toggled.current = true;
    onToggle(id);
  };

  // Selects from the anchor to the asset at `to`, in list order. `from` is
  // the anchor to use where there is none yet.
  const rangeTo = (to: number, from: number, truncated: boolean) => {
    if (selectAllMatching) return;
    let start = anchor.current === null ? undefined : positionOf(anchor.current.id, anchor.current.index);
    if (start === undefined) {
      setAnchor(assets.get(from)!.id, from);
      start = from;
    }
    const first = Math.min(start, to);
    const last = Math.max(start, to);
    const loaded = positions.ordered.filter((index) => index >= first && index <= last);
    const ids = loaded.map((index) => assets.get(index)!).filter(canSelect).map((a) => a.id);
    const incomplete = truncated || loaded.length < last - first + 1;
    const inRange = new Set(ids);
    const previous = new Set(rangeAdded.current);
    const added = ids.filter((id) => previous.has(id) || !selectedIds.has(id));
    const reachesEnd = !hasMore && last === (assetCount ?? assets.size) - 1;
    onSelectRange(
      ids,
      rangeAdded.current.filter((id) => !inRange.has(id)),
      incomplete || (reachesEnd || (assetCount !== undefined && rangeWasIncomplete.current) ? false : undefined),
    );
    rangeAdded.current = added;
    rangeWasIncomplete.current = incomplete;
  };

  const shiftClick = (id: number, index?: number) => {
    const to = positionOf(id, index);
    if (to !== undefined) rangeTo(to, to, false);
  };

  const move = (key: NavKey, index: number, extend: boolean) => {
    const grid = gridRef.current;
    if (!grid) return;
    const pageHeight = scrollParentOf(grid).clientHeight || window.innerHeight;
    const target = getTarget(index, key, pageHeight);
    const next = assets.get(target.index);
    if (extend) rangeTo(target.index, index, (target.pastEnd && hasMore) || target.loadIndex !== undefined);
    const expand =
      !extend && (key === "ArrowLeft" || key === "ArrowRight") && assets.get(index)!.id === expandedId;
    const loadIndex = next ? target.loadIndex : target.index;
    setRequest(loadIndex === undefined ? null : {
      index: loadIndex,
      move: next ? undefined : { sourceId: assets.get(index)!.id, sourceIndex: index, key, pageHeight, expand },
    });
    if (next) {
      setFocused({ id: next.id, index: target.index, scroll: true, expand });
      if (expand) onExpand?.(next.id);
    }
    if (target.pastEnd && hasMore) onLoadMore?.();
  };

  const selectAll = () => {
    // As with the mouse, not from a list with nothing to pick.
    const ids = Array.from(assets.values()).filter(canSelect).map((a) => a.id);
    if (ids.length === 0) return;
    if (onSelectAllMatching) {
      setAnchor(null);
      onSelectAllMatching();
      return;
    }
    setAnchor(null);
    onSelectRange(ids, [], hasMore || (assetCount !== undefined && assets.size < assetCount));
  };

  const assetIdAt = (target: EventTarget) => {
    const cell = (target as Element).closest("[data-asset-id]");
    return cell ? Number(cell.getAttribute("data-asset-id")) : undefined;
  };
  const indexAt = (target: EventTarget) => {
    const pos = (target as Element).closest("[data-grid-pos]")?.getAttribute("data-grid-pos");
    return pos == null ? undefined : Number(pos);
  };

  const onKeyDown = (e: KeyboardEvent) => {
    const index = indexAt(e.target);
    const asset = index === undefined ? undefined : assets.get(index);
    if (index === undefined || !asset || e.altKey) return;
    if (e.ctrlKey || e.metaKey) {
      if (!e.shiftKey && e.key.toLowerCase() === "a") {
        e.preventDefault();
        selectAll();
      }
      return;
    }
    if (isNavKey(e.key)) {
      e.preventDefault();
      move(e.key, index, e.shiftKey);
    } else if (e.key === " ") {
      e.preventDefault();
      if (canSelect(asset)) toggle(asset.id, index);
    } else if (e.key === "Enter") {
      e.preventDefault();
      if (selectAllMatching || selectedIds.size > 0) {
        if (canSelect(asset)) toggle(asset.id, index);
      } else {
        onOpen(asset.id);
      }
    } else if (e.key === "Escape" && (selectAllMatching || selectedIds.size > 0)) {
      e.preventDefault();
      cancelFocusRequest();
      onClearSelection();
    }
  };

  // A focused checkbox toggles on the key's release.
  const onKeyUp = (e: KeyboardEvent) => {
    if (e.key === " ") e.preventDefault();
  };

  // Keep the chunk wanted for Retry even when focus moves to another control.
  const cancelFocusRequest = () => {
    if (request?.move) setRequest({ index: request.index });
  };

  const onFocus = (e: FocusEvent) => {
    if (e.target === e.currentTarget) {
      if (tabStopId !== undefined && tabStop !== undefined) {
        setFocused({ id: tabStopId, index: tabStop, scroll: true });
      } else {
        setEnteredGrid(true);
      }
      return;
    }
    const id = assetIdAt(e.target);
    const index = indexAt(e.target);
    if (id === undefined || index === undefined) return;
    hasFocus.current = true;
    if (id !== focused?.id || index !== focused.index) {
      cancelFocusRequest();
      setFocused({ id, index });
    }
  };

  const onBlur = (e: FocusEvent) => {
    if (e.target.isConnected && !e.currentTarget.contains(e.relatedTarget)) {
      hasFocus.current = false;
      setEnteredGrid(false);
      cancelFocusRequest();
    }
  };

  // A press between the tiles must not focus the grid and jump to a tile.
  const onMouseDown = (e: MouseEvent) => {
    if (assetIdAt(e.target) === undefined) e.preventDefault();
  };

  return {
    tabStopId,
    tabStopIndex: tabStop,
    // The focused tile stays mounted wherever the grid is scrolled to.
    focusedId: focused || enteredGrid ? tabStopId : undefined,
    focusedIndex: focused || enteredGrid ? tabStop : undefined,
    requestedIndex: request?.index,
    toggle,
    shiftClick,
    gridProps: { onKeyDown, onKeyUp, onFocus, onBlur, onMouseDown },
  };
}
