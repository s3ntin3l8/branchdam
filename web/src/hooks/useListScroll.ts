import { useLayoutEffect, useRef, type RefObject } from "react";
import { useLocation, useNavigationType } from "react-router";
import { scrollParentOf } from "../lib/scrollParent";

const STORAGE_PREFIX = "assetListScroll:";

// History state for a navigation that only changes how the list is shown, so
// it keeps its place.
export const KEEP_SCROLL = { keepScroll: true };

// A tab's first history entry always has the key "default", so after a new page
// load (not a reload or Back) what is stored for it belongs to another visit.
export function forgetPreviousVisit(loadType: string | undefined) {
  if (loadType !== "navigate") return;
  try {
    for (const key of Object.keys(sessionStorage)) {
      if (key.startsWith(`${STORAGE_PREFIX}default`)) sessionStorage.removeItem(key);
    }
  } catch {
    // Nothing was stored then.
  }
}
// Once per page load, before the first restore.
forgetPreviousVisit((performance.getEntriesByType?.("navigation")[0] as PerformanceNavigationTiming | undefined)?.type);

interface ListScrollOptions {
  // The grid restores its own position; this only starts it at the top.
  grid: boolean;
  // The table's rows are rendered.
  ready: boolean;
}

// Blocked storage throws; the list then just starts at its top.
function stored(key: string): string | null {
  try {
    return sessionStorage.getItem(key);
  } catch {
    return null;
  }
}

function store(key: string, value: string) {
  try {
    sessionStorage.setItem(key, value);
  } catch {
    // Nothing to restore later.
  }
}

// useListScroll keeps the asset list's place across history entries. The app
// scrolls inside <main>, not the window, so React Router's ScrollRestoration
// can't do this. A new navigation starts at the top; Back and Forward return to
// where that entry was left.
export function useListScroll(ref: RefObject<Element | null>, { grid, ready }: ListScrollOptions) {
  const { key, search, state } = useLocation();
  const keepScroll = (state as typeof KEEP_SCROLL | null)?.keepScroll === true;
  const navigationType = useNavigationType();
  // The search is part of it: every first entry of a tab has the same key.
  const storageKey = `${STORAGE_PREFIX}${key}${search}`;

  const shownKey = useRef<string | null>(null);
  useLayoutEffect(() => {
    if (shownKey.current === storageKey) return;
    shownKey.current = storageKey;
    // Back and Forward to an entry left at the top: the grid keeps no
    // position for one that was never scrolled.
    const toTop = navigationType === "POP" ? !Number(stored(storageKey)) : !keepScroll;
    if (toTop && ref.current) scrollParentOf(ref.current).scrollTop = 0;
  }, [ref, storageKey, navigationType, keepScroll]);

  const restoredKey = useRef<string | null>(null);
  // Not before the rows are there: the empty page would clamp the position
  // and save that.
  const listening = grid || ready;
  useLayoutEffect(() => {
    if (!listening || !ref.current) return;
    const scroller = scrollParentOf(ref.current);
    if (restoredKey.current !== storageKey) {
      restoredKey.current = storageKey;
      const saved = stored(storageKey);
      if (!grid && navigationType === "POP" && saved !== null) scroller.scrollTop = Number(saved);
    }
    const save = () => store(storageKey, String(scroller.scrollTop));
    // An entry can be left without ever scrolling, after a view switch.
    save();
    // Capture: the scrolling element is <main>, and scroll doesn't bubble.
    // Other elements' scrolls (the table's sideways one, a dialog's) don't
    // move it. The document's own scroll events target the document.
    const onScroll = ({ target }: Event) => {
      if (target === scroller || (target === document && scroller === document.scrollingElement)) save();
    };
    window.addEventListener("scroll", onScroll, true);
    return () => window.removeEventListener("scroll", onScroll, true);
  }, [ref, grid, listening, storageKey, navigationType]);
}
