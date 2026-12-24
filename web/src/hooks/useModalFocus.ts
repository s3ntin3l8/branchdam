import { useEffect, useRef, type RefObject } from "react";

// useModalFocus is the focus contract of a modal surface, shared by Dialog
// and the phone navigation drawer:
//
//   - focus moves into the panel when it becomes active (initialFocusRef,
//     else the first match of initialFocusSelector, else the first focusable
//     element, else the panel itself) and goes back to returnFocusRef, or to
//     whatever had it before, when it stops being active;
//   - Tab / Shift+Tab are trapped inside the panel;
//   - Escape calls onEscape.
//
// Active modals form a stack, so only the topmost reacts to Escape and Tab.

const FOCUSABLE =
  'a[href], button:not([disabled]), textarea:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), [tabindex]:not([tabindex="-1"])';

// Module-level stack of active modals, newest last.
const openModals: symbol[] = [];

function focusableIn(el: HTMLElement): HTMLElement[] {
  return Array.from(el.querySelectorAll<HTMLElement>(FOCUSABLE));
}

export interface ModalFocusOptions {
  // Default true.
  active?: boolean;
  onEscape?: () => void;
  initialFocusRef?: RefObject<HTMLElement | null>;
  initialFocusSelector?: string;
  returnFocusRef?: RefObject<HTMLElement | null>;
}

export function useModalFocus(panelRef: RefObject<HTMLElement | null>, options: ModalFocusOptions) {
  const { active = true } = options;
  // Latest options for the document listener, without re-subscribing (and so
  // without re-running the focus-on-open effect) on every render.
  const optionsRef = useRef(options);
  useEffect(() => {
    optionsRef.current = options;
  });

  useEffect(() => {
    if (!active) return;
    const token = Symbol("modal");
    openModals.push(token);
    const previouslyFocused = document.activeElement as HTMLElement | null;
    const panel = panelRef.current;
    const { initialFocusRef, initialFocusSelector, returnFocusRef } = optionsRef.current;

    if (panel) {
      const target =
        initialFocusRef?.current ??
        (initialFocusSelector ? panel.querySelector<HTMLElement>(initialFocusSelector) : null) ??
        focusableIn(panel)[0] ??
        panel;
      target.focus();
    }

    const onKeyDown = (e: KeyboardEvent) => {
      if (openModals[openModals.length - 1] !== token || !panel) return;
      if (e.key === "Escape") {
        const { onEscape } = optionsRef.current;
        if (onEscape) {
          e.preventDefault();
          onEscape();
        }
        return;
      }
      if (e.key !== "Tab") return;
      const items = focusableIn(panel);
      if (items.length === 0) {
        e.preventDefault();
        panel.focus();
        return;
      }
      const first = items[0];
      const last = items[items.length - 1];
      const focused = document.activeElement;
      if (!panel.contains(focused)) {
        e.preventDefault();
        (e.shiftKey ? last : first).focus();
      } else if (e.shiftKey && (focused === first || focused === panel)) {
        e.preventDefault();
        last.focus();
      } else if (!e.shiftKey && focused === last) {
        e.preventDefault();
        first.focus();
      }
    };
    document.addEventListener("keydown", onKeyDown);

    return () => {
      document.removeEventListener("keydown", onKeyDown);
      const i = openModals.indexOf(token);
      if (i !== -1) openModals.splice(i, 1);
      const target = returnFocusRef?.current ?? previouslyFocused;
      if (target && target.isConnected && typeof target.focus === "function") {
        target.focus();
      }
    };
  }, [active, panelRef]);
}
