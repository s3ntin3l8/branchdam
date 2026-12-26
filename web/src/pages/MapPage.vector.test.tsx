import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import MapPage from "./MapPage";

type Handler = (e?: unknown) => void;

const h = vi.hoisted(() => {
  const state = {
    handlers: {} as Record<string, Handler>,
    layers: [] as Array<{ id: string; type: string; source?: string; "source-layer"?: string }>,
    sources: {} as Record<string, { setData: ReturnType<typeof vi.fn> }>,
    styleLayers: [] as Array<Record<string, unknown>>,
    constructed: [] as unknown[],
  };
  return state;
});

const mapInstance = {
  on: vi.fn((event: string, a: string | Handler, b?: Handler) => {
    const key = typeof a === "string" ? `${event}:${a}` : event;
    const handler = (typeof a === "string" ? b : a) as Handler;
    // Every listener of an event runs, as on MapLibre.
    const previous = h.handlers[key];
    h.handlers[key] = previous
      ? (e) => {
          previous(e);
          handler(e);
        }
      : handler;
  }),
  queryRenderedFeatures: vi.fn((): unknown[] => [{}]),
  remove: vi.fn(),
  resize: vi.fn(),
  getStyle: vi.fn(() => ({ layers: h.styleLayers })),
  addSource: vi.fn((id: string) => {
    h.sources[id] = { setData: vi.fn() };
  }),
  getSource: vi.fn((id: string) => h.sources[id]),
  getLayer: vi.fn(() => undefined),
  setTerrain: vi.fn(),
  queryTerrainElevation: vi.fn(() => null),
  off: vi.fn(),
  addLayer: vi.fn((layer: { id: string; type: string; source?: string; "source-layer"?: string }) => {
    h.layers.push(layer);
  }),
  getBounds: vi.fn(() => ({ getSouth: () => -10, getNorth: () => 50, getWest: () => -20, getEast: () => 20 })),
  getZoom: vi.fn(() => 4),
  easeTo: vi.fn(),
  fitBounds: vi.fn(),
  getCanvas: vi.fn(() => ({ style: {} })),
};

vi.mock("maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url", () => ({ default: "/assets/worker.js" }));
vi.mock("maplibre-gl", () => ({
  setWorkerUrl: vi.fn(),
  Map: vi.fn(function (opts: unknown) {
    h.constructed.push(opts);
    return mapInstance;
  }),
}));
vi.mock("maplibre-gl/dist/maplibre-gl.css", () => ({}));
vi.mock("mapbox-gl/dist/mapbox-gl.css", () => ({}));
// Mapbox GL is a default export; the same fake map stands behind it.
vi.mock("mapbox-gl", () => ({
  default: {
    accessToken: "",
    Map: vi.fn(function (opts: unknown) {
      h.constructed.push(opts);
      return mapInstance;
    }),
  },
}));

vi.mock("leaflet", () => {
  const layer = { addTo: vi.fn(() => layer), clearLayers: vi.fn(), remove: vi.fn() };
  const map = {
    on: vi.fn(),
    off: vi.fn(),
    remove: vi.fn(),
    getBounds: vi.fn(() => ({ getSouth: () => 0, getNorth: () => 1, getWest: () => 0, getEast: () => 1 })),
    getZoom: vi.fn(() => 3),
    setView: vi.fn(),
    fitBounds: vi.fn(),
    invalidateSize: vi.fn(),
  };
  const marker = { bindTooltip: vi.fn(), on: vi.fn(), addTo: vi.fn() };
  return {
    default: {
      map: vi.fn(() => map),
      tileLayer: vi.fn(() => ({ addTo: vi.fn() })),
      layerGroup: vi.fn(() => layer),
      polyline: vi.fn(() => ({ addTo: vi.fn() })),
      circleMarker: vi.fn(() => marker),
    },
  };
});
vi.mock("leaflet/dist/leaflet.css", () => ({}));

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn(),
    getLocationPoints: vi.fn(),
    getAssetTrack: vi.fn(),
    listCollections: vi.fn(),
  },
}));

import L from "leaflet";
import { api } from "../api/client";

const STYLE = "https://tiles.openfreemap.org/styles/liberty";

function LocationProbe() {
  const loc = useLocation();
  return <div data-testid="search">{loc.search}</div>;
}

function renderMapPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={["/map"]}>
        <LocationProbe />
        <Routes>
          <Route path="/map" element={<MapPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function stubWebGL(available: boolean) {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation((() =>
    available ? {} : null) as unknown as HTMLCanvasElement["getContext"]);
}

function configure(renderer: "raster" | "vector" | "mapbox", terrainUrl?: string, threeD?: boolean, mapboxToken?: string) {
  vi.mocked(api.config).mockResolvedValue({
    version: "v1",
    map: {
      enabled: true,
      tileUrl: "https://tiles.example.com/{z}/{x}/{y}.png",
      renderer,
      styleUrl: STYLE,
      terrainUrl,
      threeD,
      mapboxToken,
      mapboxStyleUrl: "mapbox://styles/mapbox/light-v11",
      attribution: "© Test",
    },
  });
}

describe("MapPage vector renderer", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    h.handlers = {};
    h.layers = [];
    h.sources = {};
    h.constructed = [];
    h.styleLayers = [
      { id: "background", type: "background" },
      { id: "building", type: "fill", source: "openmaptiles", "source-layer": "building" },
      { id: "label", type: "symbol", source: "openmaptiles", "source-layer": "place" },
    ];
    vi.mocked(api.listCollections).mockResolvedValue({ collections: [] } as never);
    vi.mocked(api.getLocationPoints).mockResolvedValue([
      { lat: 38.72, lon: -9.14, count: 1, assetId: 42, hasTrack: true },
      { lat: 48.85, lon: 2.35, count: 5, hasTrack: false },
    ]);
    vi.mocked(api.getAssetTrack).mockResolvedValue({ type: "FeatureCollection", features: [] });
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  async function loadVectorMap(terrainUrl?: string, threeD?: boolean) {
    stubWebGL(true);
    configure("vector", terrainUrl, threeD);
    renderMapPage();
    await waitFor(() => expect(h.handlers.load).toBeDefined());
    act(() => h.handlers.load!());
  }

  it("marks the container drawn and holding points only once both are true (visual capture)", async () => {
    stubWebGL(true);
    configure("vector");
    renderMapPage();
    await waitFor(() => expect(h.constructed).toHaveLength(1));
    const { container } = h.constructed[0] as { container: HTMLElement };
    expect(container.dataset.mapDrawn).toBe("false");
    expect(container.dataset.mapPoints).toBeUndefined();

    // Submitted but not rendered, as after a source that failed to load.
    mapInstance.queryRenderedFeatures.mockReturnValue([]);
    act(() => h.handlers.load?.());
    await waitFor(() => expect(h.sources["bdam-points"]!.setData.mock.lastCall![0].features).toHaveLength(2));
    act(() => h.handlers.idle?.());
    expect(container.dataset.mapDrawn).toBe("true");
    expect(container.dataset.mapPoints).toBeUndefined();

    mapInstance.queryRenderedFeatures.mockReturnValue([{}]);
    act(() => h.handlers.idle?.());
    expect(container.dataset.mapPoints).toBe("true");
  });

  it("keeps Leaflet with the raster renderer", async () => {
    stubWebGL(true);
    configure("raster");
    renderMapPage();
    await waitFor(() => expect(L.map).toHaveBeenCalled());
    expect(h.constructed).toHaveLength(0);
    expect(screen.queryByRole("button", { name: "3D" })).not.toBeInTheDocument();
  });

  it("renders VectorMap with Mapbox GL, the token and the Mapbox style", async () => {
    stubWebGL(true);
    configure("mapbox", undefined, undefined, "pk.abc");
    renderMapPage();
    await waitFor(() => expect(h.handlers.load).toBeDefined());
    expect(h.constructed).toEqual([expect.objectContaining({ style: "mapbox://styles/mapbox/light-v11", accessToken: "pk.abc" })]);
    expect(L.map).not.toHaveBeenCalled();
  });

  it("renders the raster map for the mapbox renderer without a token", async () => {
    stubWebGL(true);
    configure("mapbox", undefined, undefined, "");
    renderMapPage();
    await waitFor(() => expect(L.map).toHaveBeenCalled());
    expect(h.constructed).toHaveLength(0);
  });

  it("renders VectorMap with the vector renderer and the configured style", async () => {
    await loadVectorMap();
    expect(h.constructed).toEqual([expect.objectContaining({ style: STYLE })]);
    expect(L.map).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "3D" })).toBeInTheDocument();
    await waitFor(() => expect(h.sources["bdam-points"]!.setData).toHaveBeenCalled());
    const data = h.sources["bdam-points"]!.setData.mock.calls.at(-1)![0] as GeoJSON.FeatureCollection;
    expect(data.features.map((f) => f.properties)).toEqual([
      expect.objectContaining({ cluster: false, assetId: 42, hasTrack: true }),
      expect.objectContaining({ cluster: true, count: 5 }),
    ]);
  });

  it("extrudes buildings only when the style has none, and toggles pitch", async () => {
    await loadVectorMap();
    const b = h.layers.find((l) => l.id === "bdam-buildings-3d");
    expect(b).toMatchObject({ type: "fill-extrusion", source: "openmaptiles", "source-layer": "building" });
    expect(mapInstance.addLayer).toHaveBeenCalledWith(expect.objectContaining({ id: "bdam-buildings-3d" }), "label");

    fireEvent.click(screen.getByRole("button", { name: "3D" }));
    expect(mapInstance.easeTo).toHaveBeenLastCalledWith({ pitch: 60 });
    fireEvent.click(screen.getByRole("button", { name: "3D" }));
    expect(mapInstance.easeTo).toHaveBeenLastCalledWith({ pitch: 0 });
  });

  it("draws terrain only while 3D is on and a terrain URL is set", async () => {
    const dem = "https://dem.example.com/terrarium/{z}/{x}/{y}.png";
    await loadVectorMap(dem);
    expect(mapInstance.setTerrain).toHaveBeenLastCalledWith(null);
    expect(mapInstance.addSource).not.toHaveBeenCalledWith("bdam-terrain-dem", expect.anything());

    fireEvent.click(screen.getByRole("button", { name: "3D" }));
    expect(mapInstance.addSource).toHaveBeenCalledWith(
      "bdam-terrain-dem",
      expect.objectContaining({ type: "raster-dem", encoding: "terrarium", tiles: [dem] }),
    );
    expect(mapInstance.setTerrain).toHaveBeenLastCalledWith({ source: "bdam-terrain-dem", exaggeration: 1 });
  });

  it("has no 3D button and never enables terrain or tilt with threeD off", async () => {
    await loadVectorMap("https://dem.example.com/terrarium/{z}/{x}/{y}.png", false);
    expect(screen.queryByRole("button", { name: "3D" })).not.toBeInTheDocument();
    expect(mapInstance.addSource).not.toHaveBeenCalledWith("bdam-terrain-dem", expect.anything());
    expect(mapInstance.setTerrain).not.toHaveBeenCalledWith(expect.objectContaining({ source: "bdam-terrain-dem" }));
    expect(mapInstance.easeTo).not.toHaveBeenCalledWith({ pitch: 60 });
  });

  it("stays flat with 3D on when no terrain URL is set", async () => {
    await loadVectorMap();
    fireEvent.click(screen.getByRole("button", { name: "3D" }));
    expect(mapInstance.easeTo).toHaveBeenLastCalledWith({ pitch: 60 });
    expect(mapInstance.addSource).not.toHaveBeenCalledWith("bdam-terrain-dem", expect.anything());
    expect(mapInstance.setTerrain).not.toHaveBeenCalledWith(expect.objectContaining({ source: "bdam-terrain-dem" }));
  });

  it("does not add buildings when the style already extrudes them", async () => {
    h.styleLayers.push({ id: "b3d", type: "fill-extrusion", source: "openmaptiles", "source-layer": "building" });
    await loadVectorMap();
    expect(h.layers.some((l) => l.id === "bdam-buildings-3d")).toBe(false);
  });

  it("asks for points by the Leaflet-style zoom of the viewport after moveend", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      await loadVectorMap();
      act(() => h.handlers.moveend!());
      await act(async () => {
        await vi.advanceTimersByTimeAsync(250);
      });
      await waitFor(() =>
        expect(api.getLocationPoints).toHaveBeenCalledWith("-20.00000,-10.00000,20.00000,50.00000", 5, undefined),
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it("selects an asset on click and zooms in by 2 on a cluster click", async () => {
    await loadVectorMap();
    act(() => h.handlers["click:bdam-assets"]!({ features: [{ properties: { assetId: 42 } }] }));
    await waitFor(() => expect(screen.getByTestId("search")).toHaveTextContent("assetId=42"));

    act(() =>
      h.handlers["click:bdam-clusters"]!({
        features: [{ geometry: { type: "Point", coordinates: [2.35, 48.85] }, properties: { count: 5 } }],
      }),
    );
    expect(mapInstance.easeTo).toHaveBeenCalledWith({ center: [2.35, 48.85], zoom: 6 });
  });

  it("draws the selected asset's track as a line", async () => {
    vi.mocked(api.getAssetTrack).mockResolvedValue({
      type: "FeatureCollection",
      bbox: [-9.14, 38.72, -9.13, 38.73],
      features: [
        {
          type: "Feature",
          geometry: {
            type: "LineString",
            coordinates: [
              [-9.14, 38.72, 10],
              [-9.13, 38.73, 45.2],
            ],
          },
          properties: { nodeId: 42, pointCount: 2, maxAltRel: 45.2, distanceM: 1410, points: [] },
        },
      ],
    } as never);
    await loadVectorMap();
    act(() => h.handlers["click:bdam-assets"]!({ features: [{ properties: { assetId: 42 } }] }));
    await waitFor(() => expect(api.getAssetTrack).toHaveBeenCalledWith(42));
    await waitFor(() => {
      const line = h.sources["bdam-track"]!.setData.mock.calls.at(-1)![0] as GeoJSON.FeatureCollection;
      expect(line.features).toHaveLength(1);
    });
    expect(mapInstance.fitBounds).toHaveBeenCalled();
    expect(await screen.findByText(/2 track pts/)).toBeInTheDocument();
  });

  it("falls back to Leaflet with a dismissible notice when WebGL is unsupported", async () => {
    stubWebGL(false);
    configure("vector");
    renderMapPage();
    expect(await screen.findByText("Vector map unavailable — showing the standard map.")).toBeInTheDocument();
    await waitFor(() => expect(L.map).toHaveBeenCalled());
    expect(h.constructed).toHaveLength(0);

    fireEvent.click(screen.getByRole("button", { name: "Dismiss notice" }));
    expect(screen.queryByText(/Vector map unavailable/)).not.toBeInTheDocument();
    expect(L.map).toHaveBeenCalled();
  });

  it("falls back to Leaflet when the style fails to load", async () => {
    stubWebGL(true);
    configure("vector");
    renderMapPage();
    await waitFor(() => expect(h.handlers.error).toBeDefined());
    act(() => h.handlers.error!({ error: new Error("404") }));
    expect(await screen.findByText(/Vector map unavailable/)).toBeInTheDocument();
    await waitFor(() => expect(L.map).toHaveBeenCalled());
  });

  it("ignores map errors after the style has loaded", async () => {
    await loadVectorMap();
    act(() => h.handlers.error!({ error: new Error("tile 404") }));
    expect(screen.queryByText(/Vector map unavailable/)).not.toBeInTheDocument();
  });
});
