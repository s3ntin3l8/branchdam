import { useLayoutEffect, useRef, type RefObject } from "react";
import { useLocation, useNavigationType } from "react-router";
import { scrollParentOf } from "../lib/scrollParent";

const STORAGE_PREFIX = "assetListScroll:";

// History state for a navigation that only changes how the list is shown, so
// it keeps its place.
export const KEEP_SCROLL = { keepScroll: true };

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
    // For Back and Forward: an entry that was never scrolled has nothing
    // stored, as it was at the top.
    const toTop = navigationType === "POP" ? stored(storageKey) === null : !keepScroll;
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
    // Capture: the scrolling element is <main>, and scroll doesn't bubble.
    window.addEventListener("scroll", save, true);
    return () => window.removeEventListener("scroll", save, true);
  }, [ref, grid, listening, storageKey, navigationType]);
}
