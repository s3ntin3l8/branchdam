import type { ReactNode } from "react";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useMapRenderer } from "./useMapRenderer";
import { getMapboxToken } from "../lib/mapbox";

vi.mock("../api/client", () => ({ api: { config: vi.fn() } }));
import { api } from "../api/client";

function wrapper({ children }: { children: ReactNode }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
}

function setup(map: Record<string, unknown>, webgl: boolean) {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation((() => (webgl ? {} : null)) as never);
  vi.mocked(api.config).mockResolvedValue({ map } as never);
  return renderHook(() => useMapRenderer(), { wrapper });
}

describe("useMapRenderer", () => {
  afterEach(() => vi.restoreAllMocks());

  it("returns the style when the renderer is vector and WebGL works", async () => {
    const { result } = setup({ enabled: true, renderer: "vector", styleUrl: "https://s/style.json" }, true);
    await waitFor(() => expect(result.current.vectorStyleUrl).toBe("https://s/style.json"));
  });

  it("reports vectorThreeD: false only when map.threeD is false", async () => {
    const off = setup({ enabled: true, renderer: "vector", styleUrl: "https://s/s.json", threeD: false }, true);
    await waitFor(() => expect(off.result.current.vectorStyleUrl).toBe("https://s/s.json"));
    expect(off.result.current.vectorThreeD).toBe(false);
    const on = setup({ enabled: true, renderer: "vector", styleUrl: "https://s/s.json", threeD: true }, true);
    await waitFor(() => expect(on.result.current.vectorStyleUrl).toBe("https://s/s.json"));
    expect(on.result.current.vectorThreeD).toBe(true);
    // An older server sends no threeD: on, as before.
    const absent = setup({ enabled: true, renderer: "vector", styleUrl: "https://s/s.json" }, true);
    await waitFor(() => expect(absent.result.current.vectorStyleUrl).toBe("https://s/s.json"));
    expect(absent.result.current.vectorThreeD).toBe(true);
  });

  it("returns the Mapbox style and its DEM for the mapbox renderer with a token", async () => {
    const { result } = setup(
      { enabled: true, renderer: "mapbox", mapboxToken: "pk.abc", mapboxStyleUrl: "mapbox://styles/mapbox/outdoors-v12", terrainUrl: "https://dem/{z}/{x}/{y}.png" },
      true,
    );
    await waitFor(() => expect(result.current.vectorStyleUrl).toBe("mapbox://styles/mapbox/outdoors-v12"));
    expect(result.current.vectorTerrainUrl).toBe("mapbox://mapbox.mapbox-terrain-dem-v1");
    expect(getMapboxToken()).toBe("pk.abc");
  });

  it("falls back to Leaflet for the mapbox renderer without a token", async () => {
    const { result } = setup({ enabled: true, renderer: "mapbox", mapboxToken: "", mapboxStyleUrl: "mapbox://styles/mapbox/standard" }, true);
    await waitFor(() => expect(api.config).toHaveBeenCalled());
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(result.current.vectorStyleUrl).toBeUndefined();
  });

  it("returns nothing for the raster renderer", async () => {
    const { result } = setup({ enabled: true, renderer: "raster", styleUrl: "https://s/style.json" }, true);
    await waitFor(() => expect(api.config).toHaveBeenCalled());
    // Let the mocked config resolve and render before asserting the absence.
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(result.current.vectorStyleUrl).toBeUndefined();
  });

  it("returns nothing without WebGL", async () => {
    const { result } = setup({ enabled: true, renderer: "vector", styleUrl: "https://s/style.json" }, false);
    await waitFor(() => expect(api.config).toHaveBeenCalled());
    // Let the mocked config resolve and render before asserting the absence.
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(result.current.vectorStyleUrl).toBeUndefined();
  });
});
