import { renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { usePopoverAlign } from "./usePopoverAlign";

describe("usePopoverAlign", () => {
  const width = window.innerWidth;
  afterEach(() => {
    window.innerWidth = width;
    vi.restoreAllMocks();
  });

  it("centres the popover in a window too narrow for either alignment", () => {
    window.innerWidth = 320;
    const trigger = document.createElement("button");
    vi.spyOn(trigger, "getBoundingClientRect").mockReturnValue(new DOMRect(150, 0, 70, 30));
    // The ref stays the same object across renders, as a useRef one does.
    const triggerRef = { current: trigger };
    const { result } = renderHook(() => usePopoverAlign(true, triggerRef, 288));
    // 16px from the viewport's left edge, relative to the trigger.
    expect(result.current).toEqual({ align: "left", offset: -134 });
  });
});
