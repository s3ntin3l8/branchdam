import { createContext, useContext, useEffect, useRef, type KeyboardEvent, type MouseEvent, type PointerEvent } from "react";
import type { Asset } from "../api/types";
import { hoverPreviewAllowed } from "../lib/peek";

export const HOVER_DELAY_MS = 400;

export interface PeekRequest {
  asset: Asset;
  // The element the peek is placed beside; hovering it keeps the peek open.
  anchor: HTMLElement;
  // Where the focus goes when a button or key opened peek closes.
  returnTo?: HTMLElement;
}

// The page's one peek, owned by PeekProvider.
export interface PeekController {
  // Opens a peek that closes when the pointer leaves it and its anchor.
  hover: (request: PeekRequest) => void;
  // The button and P: opens a peek that stays, or closes this asset's.
  toggle: (request: PeekRequest) => void;
  // The pointer entered or left the anchor.
  enter: (anchor: HTMLElement) => void;
  leave: (anchor: HTMLElement) => void;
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

// usePeekTrigger is what a grid tile and a table thumbnail share: the hover
// delay, the button and P. Null outside a PeekProvider.
export function usePeekTrigger(asset: Asset) {
  const peek = usePeek();
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const hovered = useRef<HTMLElement | null>(null);
  const cancel = () => clearTimeout(timer.current);

  useEffect(
    () => () => {
      clearTimeout(timer.current);
      // An anchor that leaves the page gets no pointerleave.
      if (hovered.current) peek?.leave(hovered.current);
    },
    [peek],
  );

  useEffect(() => peek?.refresh(asset), [peek, asset]);

  if (!peek) return null;
  return {
    anchorProps: {
      onPointerEnter: (e: PointerEvent<HTMLElement>) => {
        const anchor = e.currentTarget;
        hovered.current = anchor;
        peek.enter(anchor);
        cancel();
        if (e.pointerType === "touch" || !hoverPreviewAllowed()) return;
        timer.current = setTimeout(() => peek.hover({ asset, anchor }), HOVER_DELAY_MS);
      },
      onPointerLeave: (e: PointerEvent<HTMLElement>) => {
        hovered.current = null;
        cancel();
        peek.leave(e.currentTarget);
      },
      // A click to select or open the asset is not a rest on it.
      onPointerDown: cancel,
    },
    onKeyDown: (e: KeyboardEvent<HTMLElement>) => {
      if (!isPeekKey(e)) return;
      e.preventDefault();
      cancel();
      peek.toggle({ asset, anchor: e.currentTarget, returnTo: e.target as HTMLElement });
    },
    onButtonClick: (e: MouseEvent<HTMLButtonElement>, anchor: HTMLElement) => {
      cancel();
      const button = e.currentTarget;
      // In the grid the focus goes back to the cell, whose keys keep working.
      peek.toggle({ asset, anchor, returnTo: button.closest<HTMLElement>("[data-asset-id]") ?? button });
    },
  };
}
