import { describe, expect, it, vi } from "vitest";
import type { Map as MapLibreMap } from "maplibre-gl";
import { signalMapDrawn } from "./mapDrawnSignal";

describe("signalMapDrawn", () => {
  it("is true only while the map is idle", () => {
    const handlers: Record<string, () => void> = {};
    const on = vi.fn((event: string, handler: () => void) => {
      handlers[event] = handler;
    });
    const container = document.createElement("div");
    signalMapDrawn({ on } as unknown as MapLibreMap, container);
    expect(container.dataset.mapDrawn).toBe("false");

    for (const busy of ["movestart", "dataloading"]) {
      handlers.idle!();
      expect(container.dataset.mapDrawn).toBe("true");
      handlers[busy]!();
      expect(container.dataset.mapDrawn).toBe("false");
    }
  });

  it("stays false from a lost WebGL context until an idle after it is restored", () => {
    const handlers: Record<string, () => void> = {};
    const on = vi.fn((event: string, handler: () => void) => {
      handlers[event] = handler;
    });
    const container = document.createElement("div");
    signalMapDrawn({ on } as unknown as MapLibreMap, container);
    handlers.idle!();
    container.dataset.track3d = "true";

    handlers.webglcontextlost!();
    expect(container.dataset.mapDrawn).toBe("false");
    expect(container.dataset.track3d).toBeUndefined();
    handlers.idle!();
    expect(container.dataset.mapDrawn).toBe("false");

    handlers.webglcontextrestored!();
    expect(container.dataset.mapDrawn).toBe("false");
    handlers.idle!();
    expect(container.dataset.mapDrawn).toBe("true");
  });
});
