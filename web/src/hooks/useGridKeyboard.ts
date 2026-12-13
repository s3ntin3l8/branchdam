import {
  useLayoutEffect,
  useRef,
  useState,
  type FocusEvent,
  type KeyboardEvent,
  type MouseEvent,
  type RefObject,
} from "react";
import type { Asset } from "../api/types";
import { isNavKey, navigateGrid, type NavKey, type NavRow } from "../lib/gridNavigation";
import { scrollParentOf } from "../lib/scrollParent";

interface GridKeyboardOptions {
  gridRef: RefObject<HTMLDivElement | null>;
  assets: Asset[];
  rows: NavRow[];
  gap: number;
  selectedIds: Set<number>;
  selectAllMatching: boolean;
  canSelect: (a: Asset) => boolean;
  onToggle: (id: number) => void;
  // Adds and removes ids at once. `truncated` is true where the range was cut
  // off at the last loaded asset, false where it reaches the end of the list,
  // and undefined where it stays short of both.
  onSelectRange: (add: number[], remove: number[], truncated?: boolean) => void;
  onClearSelection: () => void;
  // Absent where "select all matching" isn't offered.
  onSelectAllMatching?: () => void;
  onOpen: (id: number) => void;
  hasMore: boolean;
  busy: boolean;
  loadFailed: boolean;
  onLoadMore: () => void;
}

// useGridKeyboard gives the grid one roving tab stop, its keys and range
// selection. Each tile is an element with data-asset-id. The focused and
// anchor tiles are held as asset ids, since a refresh shifts positions.
export function useGridKeyboard({
  gridRef,
  assets,
  rows,
  gap,
  selectedIds,
  selectAllMatching,
  canSelect,
  onToggle,
  onSelectRange,
  onClearSelection,
  onSelectAllMatching,
  onOpen,
  hasMore,
  busy,
  loadFailed,
  onLoadMore,
}: GridKeyboardOptions) {
  // The last focused tile, and where it was in case it leaves the list.
  const [focused, setFocused] = useState<{ id: number; index: number } | null>(null);
  // Where ranges start, and the ids the current range added: a shorter range
  // from the same anchor takes those back.
  const anchor = useRef<number | null>(null);
  const rangeAdded = useRef<number[]>([]);
  // A tile toggled off stays the anchor, even as the last selected one.
  const toggled = useRef(false);
  // The tile a key moved to, focused once it is rendered.
  const pending = useRef<number | null>(null);
  const hasFocus = useRef(false);

  let tabStop = focused ? assets.findIndex((a) => a.id === focused.id) : 0;
  if (tabStop < 0) tabStop = Math.min(focused?.index ?? 0, assets.length - 1);
  const tabStopId: number | undefined = assets[tabStop]?.id;

  const cellOf = (id: number) => gridRef.current?.querySelector<HTMLElement>(`[data-asset-id="${id}"]`);

  useLayoutEffect(() => {
    if (pending.current !== null) {
      const cell = cellOf(pending.current);
      if (!cell) return;
      pending.current = null;
      cell.focus({ preventScroll: true });
      cell.scrollIntoView?.({ block: "nearest" });
      return;
    }
    // The focused tile was rendered anew (the layout moved it to another
    // row) or left the list, and took the focus with it.
    if (hasFocus.current && tabStopId !== undefined && document.activeElement === document.body) {
      cellOf(tabStopId)?.focus({ preventScroll: true });
    }
  });

  const setAnchor = (id: number | null) => {
    anchor.current = id;
    rangeAdded.current = [];
  };

  // Emptied from outside (the bulk bar, a filter change, a finished batch):
  // a later range must not start at the old anchor.
  useLayoutEffect(() => {
    if (selectedIds.size === 0 && !selectAllMatching && !toggled.current) setAnchor(null);
    toggled.current = false;
  }, [selectedIds, selectAllMatching]);

  const toggle = (id: number) => {
    if (selectAllMatching) return;
    setAnchor(id);
    toggled.current = true;
    onToggle(id);
  };

  // Selects from the anchor to the asset at `to`, in list order. `from` is
  // the anchor to use where there is none yet.
  const rangeTo = (to: number, from: number, truncated: boolean) => {
    if (selectAllMatching) return;
    let start = assets.findIndex((a) => a.id === anchor.current);
    if (start < 0) {
      setAnchor(assets[from].id);
      start = from;
    }
    const ids = assets
      .slice(Math.min(start, to), Math.max(start, to) + 1)
      .filter(canSelect)
      .map((a) => a.id);
    const inRange = new Set(ids);
    const previous = new Set(rangeAdded.current);
    const added = ids.filter((id) => previous.has(id) || !selectedIds.has(id));
    const reachesEnd = !hasMore && Math.max(start, to) === assets.length - 1;
    onSelectRange(
      ids,
      rangeAdded.current.filter((id) => !inRange.has(id)),
      truncated || (reachesEnd ? false : undefined),
    );
    rangeAdded.current = added;
  };

  const shiftClick = (id: number) => {
    const to = assets.findIndex((a) => a.id === id);
    if (to >= 0) rangeTo(to, to, false);
  };

  const move = (key: NavKey, index: number, extend: boolean) => {
    const grid = gridRef.current;
    if (!grid) return;
    const pageHeight = scrollParentOf(grid).clientHeight || window.innerHeight;
    const target = navigateGrid(rows, gap, index, key, pageHeight);
    const next = assets[target.index];
    if (!next) return;
    if (extend) rangeTo(target.index, index, target.pastEnd && hasMore);
    pending.current = next.id;
    setFocused({ id: next.id, index: target.index });
    if (target.pastEnd && hasMore && !busy && !loadFailed) onLoadMore();
  };

  const selectAll = () => {
    // As with the mouse, not from a list with nothing to pick.
    if (!assets.some(canSelect)) return;
    if (onSelectAllMatching) {
      setAnchor(null);
      onSelectAllMatching();
      return;
    }
    setAnchor(null);
    onSelectRange(
      assets.filter(canSelect).map((a) => a.id),
      [],
      hasMore,
    );
  };

  const assetIdAt = (target: EventTarget) => {
    const cell = (target as Element).closest("[data-asset-id]");
    return cell ? Number(cell.getAttribute("data-asset-id")) : undefined;
  };

  const onKeyDown = (e: KeyboardEvent) => {
    const id = assetIdAt(e.target);
    const index = assets.findIndex((a) => a.id === id);
    if (index < 0 || e.altKey) return;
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
      if (canSelect(assets[index])) toggle(assets[index].id);
    } else if (e.key === "Enter") {
      e.preventDefault();
      if (selectAllMatching || selectedIds.size > 0) {
        if (canSelect(assets[index])) toggle(assets[index].id);
      } else {
        onOpen(assets[index].id);
      }
    } else if (e.key === "Escape" && (selectAllMatching || selectedIds.size > 0)) {
      e.preventDefault();
      onClearSelection();
    }
  };

  // A focused checkbox toggles on the key's release.
  const onKeyUp = (e: KeyboardEvent) => {
    if (e.key === " ") e.preventDefault();
  };

  const onFocus = (e: FocusEvent) => {
    // The grid itself took the focus: Tab, with the first tile's row not
    // mounted. Pass it on.
    if (e.target === e.currentTarget && tabStopId !== undefined) {
      pending.current = tabStopId;
      setFocused({ id: tabStopId, index: tabStop });
      return;
    }
    const id = assetIdAt(e.target);
    if (id === undefined) return;
    hasFocus.current = true;
    if (id !== focused?.id) setFocused({ id, index: assets.findIndex((a) => a.id === id) });
  };

  const onBlur = (e: FocusEvent) => {
    if (e.target.isConnected && !e.currentTarget.contains(e.relatedTarget)) hasFocus.current = false;
  };

  // A press between the tiles must not focus the grid and jump to a tile.
  const onMouseDown = (e: MouseEvent) => {
    if (assetIdAt(e.target) === undefined) e.preventDefault();
  };

  return {
    tabStopId,
    // The focused tile stays mounted wherever the grid is scrolled to.
    focusedId: focused ? tabStopId : undefined,
    toggle,
    shiftClick,
    gridProps: { onKeyDown, onKeyUp, onFocus, onBlur, onMouseDown },
  };
}
