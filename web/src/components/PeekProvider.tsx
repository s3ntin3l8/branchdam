import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useLocation } from "react-router";
import { PeekContext, type PeekController, type PeekRequest } from "../hooks/usePeek";
import AssetPeek from "./AssetPeek";

// How long the pointer may take to get from the anchor into the peek.
export const LEAVE_GRACE_MS = 150;

interface OpenPeek extends PeekRequest {
  // Opened by button or key: stays until dismissed.
  pinned: boolean;
}

// PeekProvider owns the page's one asset peek and everything that closes it.
export default function PeekProvider({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState<OpenPeek | null>(null);
  // The same, for handlers that run before the next render.
  const current = useRef<OpenPeek | null>(null);
  const dialogRef = useRef<HTMLDivElement>(null);
  const closing = useRef<ReturnType<typeof setTimeout>>(undefined);

  const show = useCallback((next: OpenPeek | null) => {
    clearTimeout(closing.current);
    current.current = next;
    setOpen(next);
  }, []);

  const close = useCallback(() => {
    const peek = current.current;
    if (!peek) return;
    show(null);
    // Only where the focus would be lost: not from what was clicked instead.
    const focused = document.activeElement;
    if (peek.pinned && (focused === document.body || dialogRef.current?.contains(focused))) {
      // A refresh can move a tile to another row, which renders it anew.
      const target = peek.returnTo?.isConnected
        ? peek.returnTo
        : document.querySelector<HTMLElement>(`[data-asset-id="${peek.asset.id}"]`);
      target?.focus({ preventScroll: true });
    }
  }, [show]);

  const controller = useMemo<PeekController>(
    () => ({
      hover: (request) => {
        // A pinned peek is not replaced by a pointer resting elsewhere.
        if (current.current?.pinned || !request.anchor.isConnected) return;
        show({ ...request, pinned: false });
      },
      toggle: (request) => {
        const peek = current.current;
        if (peek?.asset.id !== request.asset.id) show({ ...request, pinned: true });
        else if (peek.pinned) close();
        else show({ ...peek, returnTo: request.returnTo, pinned: true });
      },
      refresh: (asset) => {
        const peek = current.current;
        if (peek?.asset.id !== asset.id || peek.asset === asset) return;
        current.current = { ...peek, asset };
        setOpen(current.current);
      },
      enter: (anchor) => {
        if (current.current?.anchor === anchor) clearTimeout(closing.current);
      },
      leave: (anchor) => {
        const peek = current.current;
        if (!peek || peek.pinned || peek.anchor !== anchor) return;
        clearTimeout(closing.current);
        closing.current = setTimeout(close, LEAVE_GRACE_MS);
      },
    }),
    [show, close],
  );

  useEffect(() => () => clearTimeout(closing.current), []);

  // Another view, filter or page: the trigger may be gone.
  const { search } = useLocation();
  const [prevSearch, setPrevSearch] = useState(search);
  if (search !== prevSearch) {
    setPrevSearch(search);
    setOpen(null);
  }
  useEffect(() => {
    clearTimeout(closing.current);
    current.current = null;
  }, [search]);

  const isOpen = open !== null;
  useEffect(() => {
    if (!isOpen) return;
    const inPeek = (target: EventTarget | null) =>
      target instanceof Node && Boolean(dialogRef.current?.contains(target));
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      // The peek goes first; the grid's selection waits for a second Escape.
      e.preventDefault();
      e.stopPropagation();
      close();
    };
    const onClick = (e: MouseEvent) => {
      const target = e.target as Node;
      if (!inPeek(target) && !current.current?.anchor.contains(target)) close();
    };
    const onScroll = (e: Event) => {
      if (!inPeek(e.target)) close();
    };
    // Capture: ahead of the page's own handlers, and scroll doesn't bubble.
    document.addEventListener("keydown", onKeyDown, true);
    document.addEventListener("click", onClick, true);
    window.addEventListener("scroll", onScroll, true);
    return () => {
      document.removeEventListener("keydown", onKeyDown, true);
      document.removeEventListener("click", onClick, true);
      window.removeEventListener("scroll", onScroll, true);
    };
  }, [isOpen, close]);

  return (
    <PeekContext.Provider value={controller}>
      {children}
      {open && (
        <AssetPeek
          key={open.asset.id}
          ref={dialogRef}
          asset={open.asset}
          anchor={open.anchor}
          pinned={open.pinned}
          onClose={close}
          onPointerEnter={() => clearTimeout(closing.current)}
          onPointerLeave={() => controller.leave(open.anchor)}
        />
      )}
    </PeekContext.Provider>
  );
}
