import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useLocation } from "react-router";
import { PeekContext, type PeekController, type PeekRequest } from "../hooks/usePeek";
import AssetPeek from "./AssetPeek";

// PeekProvider owns the page's one asset peek and everything that closes it.
export default function PeekProvider({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState<PeekRequest | null>(null);
  // The same, for handlers that run before the next render.
  const current = useRef<PeekRequest | null>(null);
  const dialogRef = useRef<HTMLDivElement>(null);

  const show = useCallback((next: PeekRequest | null) => {
    current.current = next;
    setOpen(next);
  }, []);

  const close = useCallback(() => {
    const peek = current.current;
    if (!peek) return;
    show(null);
    // Only where the focus would be lost: not from what was clicked instead.
    const focused = document.activeElement;
    if (focused === document.body || dialogRef.current?.contains(focused)) {
      // A refresh can move a tile to another row, which renders it anew.
      const target = peek.returnTo?.isConnected
        ? peek.returnTo
        : document.querySelector<HTMLElement>(`[data-asset-id="${peek.asset.id}"]`);
      target?.focus({ preventScroll: true });
    }
  }, [show]);

  const controller = useMemo<PeekController>(
    () => ({
      toggle: (request) => {
        const peek = current.current;
        if (peek?.asset.id !== request.asset.id) show(request);
        else close();
      },
      refresh: (asset) => {
        const peek = current.current;
        if (peek?.asset.id !== asset.id || peek.asset === asset) return;
        current.current = { ...peek, asset };
        setOpen(current.current);
      },
    }),
    [show, close],
  );

  // Another view, filter or page: the trigger may be gone.
  const { search } = useLocation();
  const [prevSearch, setPrevSearch] = useState(search);
  if (search !== prevSearch) {
    setPrevSearch(search);
    setOpen(null);
  }
  useEffect(() => {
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
          onClose={close}
        />
      )}
    </PeekContext.Provider>
  );
}
