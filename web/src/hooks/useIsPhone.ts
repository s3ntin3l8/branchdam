import { useSyncExternalStore } from "react";
import { SMALL_SCREEN_PX } from "../lib/breakpoints";

function subscribe(onChange: () => void) {
  window.addEventListener("resize", onChange);
  return () => window.removeEventListener("resize", onChange);
}

function getSnapshot(): boolean {
  return typeof window !== "undefined" && window.innerWidth < SMALL_SCREEN_PX;
}

// useIsPhone is true below the sm breakpoint, matching the asset grid's own
// narrow-screen check (useGridSize), and follows resize events.
export function useIsPhone(): boolean {
  return useSyncExternalStore(subscribe, getSnapshot, () => false);
}
