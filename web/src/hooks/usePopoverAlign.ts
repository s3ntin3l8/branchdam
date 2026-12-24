import { useLayoutEffect, useState, type RefObject } from "react";

type Placement = { align: "left" | "right"; offset?: number };

// usePopoverAlign keeps a popover that drops below a trigger inside the
// viewport. It stays left-aligned while it fits, flips to the trigger's right
// edge otherwise, and is centred when the window is too narrow for either. The
// popover's offset parent must share the trigger's left and right edges.
export function usePopoverAlign(
  open: boolean,
  triggerRef: RefObject<HTMLElement | null>,
  popoverWidth: number,
): Placement {
  const [placement, setPlacement] = useState<Placement>({ align: "left" });

  useLayoutEffect(() => {
    if (!open) return;
    const measure = () => {
      const rect = triggerRef.current?.getBoundingClientRect();
      if (!rect) return;
      // clientWidth leaves out a vertical scrollbar, which innerWidth includes.
      const viewport = document.documentElement.clientWidth || window.innerWidth;
      // Mirrors the popover's max-w-[calc(100vw-2rem)] cap.
      const width = Math.min(popoverWidth, window.innerWidth - 32);
      if (rect.left + width <= viewport) setPlacement({ align: "left" });
      else if (rect.right >= width) setPlacement({ align: "right" });
      else setPlacement({ align: "left", offset: (viewport - width) / 2 - rect.left });
    };
    measure();
    window.addEventListener("resize", measure);
    return () => window.removeEventListener("resize", measure);
  }, [open, triggerRef, popoverWidth]);

  return placement;
}
