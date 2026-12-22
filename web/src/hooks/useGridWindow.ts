// The windowing the asset grids share: their sizes, and which part is mounted.
import { useCallback, useLayoutEffect, useState, type RefObject } from "react";
import { SMALL_SCREEN_PX } from "../lib/breakpoints";
import { scrollParentOf } from "../lib/scrollParent";

export const GAP = 4;
// Below SMALL_SCREEN_PX the grid is three columns of squares.
export const SMALL_SCREEN_COLUMNS = 3;
// From this width on the timeline scrubber has room beside the grid.
const WIDE_SCREEN_PX = 1024;
// How far outside the viewport rows stay mounted, and the step the mounted
// window moves in.
export const OVERSCAN_PX = 600;
const WINDOW_STEP_PX = 200;

// scrolledPast is how many pixels of the grid are above its scroller's top.
export function scrolledPast(grid: Element): number {
  const scroller = scrollParentOf(grid);
  const top = scroller === document.scrollingElement ? 0 : scroller.getBoundingClientRect().top;
  return top - grid.getBoundingClientRect().top;
}

// What the sticky bars above the grid (the filter toolbar and bulk bar) cover of its scroller.
export function stickyHeight(grid: Element): number {
  return scrollParentOf(grid).querySelector<HTMLElement>("[data-sticky-top]")?.offsetHeight ?? 0;
}

// useGridSize measures the grid's width and the kind of screen it is on.
export function useGridSize(gridRef: RefObject<HTMLDivElement | null>) {
  const [size, setSize] = useState({ width: 0, small: false, wide: false });
  useLayoutEffect(() => {
    const grid = gridRef.current;
    if (!grid) return;
    const measure = () => {
      const width = grid.offsetWidth;
      const small = window.innerWidth < SMALL_SCREEN_PX;
      const wide = window.innerWidth >= WIDE_SCREEN_PX;
      setSize((prev) => (prev.width === width && prev.small === small && prev.wide === wide ? prev : { width, small, wide }));
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(grid);
    window.addEventListener("resize", measure);
    return () => {
      observer.disconnect();
      window.removeEventListener("resize", measure);
    };
  }, [gridRef]);
  return size;
}

// useViewRange is the part of the grid, in its own pixels, whose rows are
// mounted.
export function useViewRange(gridRef: RefObject<HTMLDivElement | null>) {
  const [range, setRange] = useState({ top: -OVERSCAN_PX, bottom: window.innerHeight + OVERSCAN_PX });
  const updateRange = useCallback(() => {
    const grid = gridRef.current;
    if (!grid) return;
    const viewTop = Math.floor(-grid.getBoundingClientRect().top / WINDOW_STEP_PX) * WINDOW_STEP_PX;
    const top = viewTop - OVERSCAN_PX;
    // The first screenful stays mounted while the grid is still below the fold.
    const bottom = Math.max(viewTop, 0) + window.innerHeight + WINDOW_STEP_PX + OVERSCAN_PX;
    setRange((prev) => (prev.top === top && prev.bottom === bottom ? prev : { top, bottom }));
  }, [gridRef]);
  return [range, updateRange] as const;
}
