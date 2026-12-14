import { createContext, useContext, useEffect, type KeyboardEvent, type MouseEvent } from "react";
import type { Asset } from "../api/types";

export interface PeekRequest {
  asset: Asset;
  // The element the peek is placed beside.
  anchor: HTMLElement;
  // Where the focus goes when the peek closes.
  returnTo?: HTMLElement;
}

// The page's one peek, owned by PeekProvider.
export interface PeekController {
  // Opens a peek, or closes this asset's.
  toggle: (request: PeekRequest) => void;
  // The list's row for an asset changed.
  refresh: (asset: Asset) => void;
}

export const PeekContext = createContext<PeekController | null>(null);

export const usePeek = () => useContext(PeekContext);

// P without modifiers, outside text fields.
export function isPeekKey(e: KeyboardEvent): boolean {
  if (e.key.toLowerCase() !== "p" || e.ctrlKey || e.metaKey || e.altKey || e.repeat) return false;
  const target = e.target as HTMLElement;
  if (target instanceof HTMLInputElement) return target.type === "checkbox" || target.type === "radio";
  return !(target.isContentEditable || target instanceof HTMLTextAreaElement || target instanceof HTMLSelectElement);
}

// usePeekTrigger is what a grid tile and a table thumbnail share: click, the
// button and P. Null outside a PeekProvider.
export function usePeekTrigger(asset: Asset) {
  const peek = usePeek();

  useEffect(() => peek?.refresh(asset), [peek, asset]);

  if (!peek) return null;
  return {
    toggle: (anchor: HTMLElement, returnTo?: HTMLElement) => {
      peek.toggle({ asset, anchor, returnTo });
    },
    onKeyDown: (e: KeyboardEvent<HTMLElement>) => {
      if (!isPeekKey(e)) return;
      e.preventDefault();
      peek.toggle({ asset, anchor: e.currentTarget, returnTo: e.target as HTMLElement });
    },
    onButtonClick: (e: MouseEvent<HTMLButtonElement>, anchor: HTMLElement) => {
      e.stopPropagation();
      const button = e.currentTarget;
      // In the grid the focus goes back to the cell, whose keys keep working.
      peek.toggle({ asset, anchor, returnTo: button.closest<HTMLElement>("[data-asset-id]") ?? button });
    },
  };
}
