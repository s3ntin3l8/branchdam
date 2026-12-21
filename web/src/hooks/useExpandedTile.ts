// The grid's expanded tile: which asset it is, and what happens on screen when
// it changes (docs/asset-list.md, "Expanded tile").
import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type MouseEvent,
  type RefObject,
} from "react";
import { placeInGrid, revealDelta } from "../lib/expandedTile";
import { scrollParentOf } from "../lib/scrollParent";
import { useReducedMotion } from "../lib/useReducedMotion";
import { stickyHeight } from "./useGridWindow";

// How long after opening a change of the sticky bars scrolls the tile again:
// scrolling to it can bring the filter toolbar in over it.
const SETTLE_MS = 1000;
const MOVE_MS = 200;

// Interactive controls rendered inside an expanded tile. Clicks and
// double-clicks originating inside one belong to the control, not the tile
// link or its expand/select/open handlers.
export const TILE_CONTROL_SELECTOR =
  "[data-expanded-control], button, input, select, a[href]";

// Where the tile that took over from another expanded one was on screen: its
// x in the grid and the viewport y of its top. The preview opens there.
export interface ExpandedAnchor {
  id: number;
  x: number;
  viewportTop: number;
  // The width and row height it was measured in. A resize or a change of the
  // row height lays the tiles out anew, so the anchor no longer applies.
  layoutKey: string;
}

// useExpandedId holds the expanded asset. It is not saved, and selecting
// anything closes it. Moving the expansion from one tile to another also takes
// the new tile's place on screen, before the layout changes it; that anchor
// belongs to the tile it was taken for and goes when it closes.
export function useExpandedId(
  gridRef: RefObject<HTMLDivElement | null>,
  selectedIds: Set<number>,
  selectAllMatching: boolean,
  layoutKey: string,
) {
  const [expandedId, setExpandedId] = useState<number | null>(null);
  const [anchor, setAnchor] = useState<ExpandedAnchor | null>(null);
  const [selection, setSelection] = useState({
    selectedIds,
    selectAllMatching,
  });
  if (
    selection.selectedIds !== selectedIds ||
    selection.selectAllMatching !== selectAllMatching
  ) {
    setSelection({ selectedIds, selectAllMatching });
    const added = [...selectedIds].some((id) => !selection.selectedIds.has(id));
    if (added || (selectAllMatching && !selection.selectAllMatching)) {
      setExpandedId(null);
      setAnchor(null);
    }
  }
  const expand = (id: number | null) => {
    let taken: ExpandedAnchor | null = null;
    const grid = gridRef.current;
    // Only from another open tile: from a closed grid the tile is where the
    // closed layout has it.
    if (id !== null && expandedId !== null && id !== expandedId && grid) {
      // An asset can sit at several positions: the copy being clicked has the
      // focus, else the last one, which is the one that opens.
      const focused =
        document.activeElement?.closest<HTMLElement>("[data-tile]");
      const copies = grid.querySelectorAll<HTMLElement>(`[data-tile="${id}"]`);
      const tile =
        focused?.dataset.tile === String(id)
          ? focused
          : copies[copies.length - 1];
      if (tile) {
        const place = placeInGrid(grid, tile);
        taken = {
          id,
          x: place.x,
          viewportTop: grid.getBoundingClientRect().top + place.y,
          layoutKey,
        };
      }
    }
    setAnchor(taken);
    setExpandedId(id);
  };
  return [
    expandedId,
    expand,
    anchor?.id === expandedId && anchor.layoutKey === layoutKey
      ? anchor
      : undefined,
  ] as const;
}

interface ExpandedTileOptions {
  gridRef: RefObject<HTMLDivElement | null>;
  expandedId: number | null;
  setExpandedId: (id: number | null) => void;
  // Where the expanded tile was on screen before it took over from another.
  anchor?: ExpandedAnchor;
  // What the sticky bars cover, and what else sticks below them.
  stickyTop: number;
  headerHeight?: number;
  onOpen: (id: number) => void;
}

// useExpandedTile opens and closes the tile, scrolls it into view, moves the
// other tiles to their new places and handles double-clicks.
export function useExpandedTile({
  gridRef,
  expandedId,
  setExpandedId,
  anchor,
  stickyTop,
  headerHeight = 0,
  onOpen,
}: ExpandedTileOptions) {
  const reducedMotion = useReducedMotion();
  // The expanded tile is the one tile marked data-expanded; an asset shown
  // at several positions has only one open.
  const cellOf = (id: number) =>
    gridRef.current?.querySelector<HTMLElement>(
      `[data-expanded] [data-asset-id="${id}"]`,
    ) ?? gridRef.current?.querySelector<HTMLElement>(`[data-asset-id="${id}"]`);

  const toggle = (id: number) => {
    // The copy being clicked keeps the focus it just took.
    const active = document.activeElement?.closest("[data-asset-id]");
    if (active?.getAttribute("data-asset-id") !== String(id))
      cellOf(id)?.focus({ preventScroll: true });
    setExpandedId(id === expandedId ? null : id);
  };

  // A row formed anew renders its tiles anew: the opened one takes the focus
  // back.
  const focused = useRef(expandedId);
  useLayoutEffect(() => {
    if (focused.current === expandedId) return;
    focused.current = expandedId;
    if (expandedId === null) return;
    const cell = cellOf(expandedId);
    if (cell && !cell.contains(document.activeElement))
      cell.focus({ preventScroll: true });
  });

  // Tiles whose place changed move there. Only for a change of the expanded
  // tile: not on a resize or while pages load.
  const places = useRef(new Map<string, { x: number; y: number }>());
  const placedFor = useRef(expandedId);
  useLayoutEffect(() => {
    const grid = gridRef.current;
    if (!grid) return;
    const moved = placedFor.current !== expandedId && !reducedMotion;
    placedFor.current = expandedId;
    const next = new Map<string, { x: number; y: number }>();
    for (const tile of grid.querySelectorAll<HTMLElement>("[data-tile]")) {
      const place = placeInGrid(grid, tile);
      const id = tile.dataset.tileKey ?? tile.dataset.tile!;
      next.set(id, place);
      const before = places.current.get(id);
      if (!moved || !before || (before.x === place.x && before.y === place.y))
        continue;
      tile.animate?.(
        [
          {
            transform: `translate(${before.x - place.x}px, ${before.y - place.y}px)`,
          },
          { transform: "none" },
        ],
        { duration: MOVE_MS, easing: "ease-out" },
      );
    }
    places.current = next;
  });

  // Scroll to the tile on opening it. Closing never scrolls.
  const revealed = useRef<{ id: number; until: number } | null>(null);
  useLayoutEffect(() => {
    const grid = gridRef.current;
    if (expandedId === null) revealed.current = null;
    if (!grid || expandedId === null) return;
    const opening = revealed.current?.id !== expandedId;
    if (opening)
      revealed.current = {
        id: expandedId,
        until: performance.now() + SETTLE_MS,
      };
    else if (performance.now() > revealed.current!.until) return;
    const tile =
      grid.querySelector<HTMLElement>("[data-tile][data-expanded]") ??
      grid.querySelector<HTMLElement>(`[data-tile="${expandedId}"]`);
    if (!tile) return;
    const scroller = scrollParentOf(grid);
    // jsdom has no scrollingElement.
    const view =
      scroller === (document.scrollingElement ?? document.documentElement)
        ? { top: 0, bottom: window.innerHeight }
        : scroller.getBoundingClientRect();
    const top = grid.getBoundingClientRect().top + placeInGrid(grid, tile).y;
    // Opening over another tile: the top goes where the clicked tile's was.
    // `top` is read after the sectioned grid has kept what is on screen where
    // it was, so a height change above is not corrected twice.
    const shift =
      opening && anchor?.id === expandedId ? top - anchor.viewportTop : 0;
    const by =
      shift +
      revealDelta(
        { top: top - shift, height: parseFloat(tile.style.height) },
        view.top + stickyHeight(grid) + headerHeight,
        view.bottom,
      );
    if (Math.abs(by) >= 1)
      scroller.scrollBy?.({
        top: by,
        behavior: reducedMotion ? "instant" : "smooth",
      });
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only on opening, and on a change of the bars
  }, [expandedId, stickyTop]);

  // Once the person scrolls or presses something, a change of the bars no
  // longer scrolls back to the tile.
  useEffect(() => {
    const stop = () => {
      if (revealed.current) revealed.current.until = 0;
    };
    const inputs = ["wheel", "touchstart", "pointerdown", "keydown"];
    for (const input of inputs) window.addEventListener(input, stop, true);
    return () => {
      for (const input of inputs) window.removeEventListener(input, stop, true);
    };
  }, []);

  // A double-click opens the asset of its first click: that click expands the
  // tile, which can put another one under the second.
  // Null where that click was on something else, such as a button that the
  // second click no longer finds.
  const clicked = useRef<number | null | undefined>(undefined);
  const linkedId = (e: MouseEvent) => {
    const target = e.target as Element;
    const link = target.closest("[data-tile-link]");
    if (!link) return null;
    const control = target.closest(TILE_CONTROL_SELECTOR);
    if (control && control !== link) return null;
    const id = link.closest<HTMLElement>("[data-tile]")?.dataset.tile;
    return id === undefined ? null : Number(id);
  };
  const clickProps = {
    onClickCapture: (e: MouseEvent) => {
      if (e.detail <= 1) clicked.current = linkedId(e);
    },
    onDoubleClick: (e: MouseEvent) => {
      if (e.button !== 0 || e.metaKey || e.ctrlKey || e.altKey || e.shiftKey)
        return;
      const id = clicked.current === undefined ? linkedId(e) : clicked.current;
      if (id !== null) onOpen(id);
    },
  };

  return { toggle, clickProps };
}
