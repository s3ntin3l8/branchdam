import { useSyncExternalStore } from "react";

// Tailwind's `md` breakpoint, from which Layout shows the sidebar for good.
export const DESKTOP_QUERY = "(min-width: 48rem)";

function subscribe(onChange: () => void) {
  const media = window.matchMedia?.(DESKTOP_QUERY);
  media?.addEventListener("change", onChange);
  return () => media?.removeEventListener("change", onChange);
}

export function useIsDesktop(): boolean {
  return useSyncExternalStore(subscribe, () => window.matchMedia?.(DESKTOP_QUERY).matches ?? false);
}
