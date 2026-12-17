import { useCallback, useEffect, useState } from "react";

// The asset "Back to list" came from, in router state: its id, and its
// zero-based position in the whole list in the order that was shown. The id
// finds the tile; the position says what to load, and where to go when the
// asset has left the list.
export interface Reveal {
  id: number;
  pos: number;
}

export const REVEAL_STATE_KEY = "revealAsset";

// revealFrom reads the state a "Back to list" link set. Anything else (history
// state is only as trusted as what wrote it) is no reveal.
export function revealFrom(state: unknown): Reveal | undefined {
  const value = (state as Record<string, unknown> | null)?.[REVEAL_STATE_KEY] as Partial<Reveal> | undefined;
  if (!value || !Number.isSafeInteger(value.id) || !Number.isSafeInteger(value.pos) || value.pos! < 0) return undefined;
  return { id: value.id!, pos: value.pos! };
}

// useReveal says whether a reveal is still waiting, and ends it: when the grid
// has scrolled to the tile, or when the user scrolls first. It is the grid that
// ends it once, so a refresh of the list doesn't scroll again.
export function useReveal(reveal: Reveal | undefined, onRevealed?: () => void) {
  const [finished, setFinished] = useState<Reveal>();
  const pending = reveal !== undefined && finished !== reveal;
  const finish = useCallback(() => {
    setFinished(reveal);
    onRevealed?.();
  }, [reveal, onRevealed]);

  // Only the user's own input counts: the grid also moves the scroll position
  // itself as sections load.
  useEffect(() => {
    if (!pending) return;
    const events = ["wheel", "touchmove", "keydown", "pointerdown"] as const;
    for (const type of events) window.addEventListener(type, finish, { capture: true, passive: true });
    return () => {
      for (const type of events) window.removeEventListener(type, finish, { capture: true });
    };
  }, [pending, finish]);

  return { pending, finish };
}
