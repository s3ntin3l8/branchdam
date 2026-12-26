import { describe, expect, it, vi } from "vitest";
import type { Map as MapLibreMap } from "maplibre-gl";
import { signalMapDrawn, signalRendered } from "./mapDrawnSignal";
import { createMapLibreMock } from "../components/vectorMapTestKit";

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

describe("signalRendered", () => {
  function start() {
    const { map, state } = createMapLibreMock();
    const m = map as unknown as MapLibreMap;
    const container = document.createElement("div");
    signalMapDrawn(m, container);
    const stop = signalRendered(m, container, "mapTrack", [["bdam-track-line"]]);
    return { map, state, container, stop };
  }

  it("drops the flag with a lost WebGL context and checks the rebuilt layers again", () => {
    const { map, state, container } = start();
    state.handlers.idle!();
    expect(container.dataset.mapTrack).toBe("true");

    state.handlers.webglcontextlost!();
    expect(container.dataset.mapTrack).toBeUndefined();

    // The rebuilt source failed to load: the map goes idle with nothing rendered.
    state.handlers.webglcontextrestored!();
    map.queryRenderedFeatures.mockReturnValue([]);
    state.handlers.idle!();
    expect(container.dataset.mapDrawn).toBe("true");
    expect(container.dataset.mapTrack).toBeUndefined();

    map.queryRenderedFeatures.mockReturnValue([{}]);
    state.handlers.idle!();
    expect(container.dataset.mapTrack).toBe("true");
  });

  it("stops listening when told to", () => {
    const { state, container, stop } = start();
    stop();
    state.handlers.webglcontextrestored!();
    state.handlers.idle!();
    expect(container.dataset.mapTrack).toBeUndefined();
  });
});
