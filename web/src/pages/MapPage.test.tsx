import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import MapPage from "./MapPage";
import { ThemeProvider } from "../components/theme/ThemeProvider";

const mockMapInstance = {
  on: vi.fn(),
  off: vi.fn(),
  remove: vi.fn(),
  getBounds: vi.fn(() => ({
    getSouth: () => -10,
    getNorth: () => 50,
    getWest: () => -20,
    getEast: () => 20,
  })),
  getZoom: vi.fn(() => 4),
  setView: vi.fn(),
  fitBounds: vi.fn(),
  invalidateSize: vi.fn(),
};

const mockLayerGroup = {
  addTo: vi.fn(() => mockLayerGroup),
  clearLayers: vi.fn(),
  remove: vi.fn(),
};

const mockPolylines: Array<{
  latLngs: [number, number][];
  addTo: ReturnType<typeof vi.fn>;
}> = [];

const mockCircleMarkers: Array<{
  coords: [number, number];
  handlers: Record<string, () => void>;
  bindTooltip: ReturnType<typeof vi.fn>;
  on: ReturnType<typeof vi.fn>;
  addTo: ReturnType<typeof vi.fn>;
}> = [];

const mockTileLayer = { addTo: vi.fn() };

vi.mock("leaflet", () => ({
  default: {
    map: vi.fn(() => mockMapInstance),
    tileLayer: vi.fn(() => mockTileLayer),
    layerGroup: vi.fn(() => mockLayerGroup),
    polyline: vi.fn((latLngs: [number, number][]) => {
      const p = { latLngs, addTo: vi.fn() };
      mockPolylines.push(p);
      return p;
    }),
    circleMarker: vi.fn((coords: [number, number]) => {
      const handlers: Record<string, () => void> = {};
      const m = {
        coords,
        handlers,
        bindTooltip: vi.fn(),
        on: vi.fn((event: string, cb: () => void) => {
          handlers[event] = cb;
        }),
        addTo: vi.fn(),
      };
      mockCircleMarkers.push(m);
      return m;
    }),
  },
}));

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

function renderMapPage(initialEntry = "/map", { themed = false }: { themed?: boolean } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const page = (
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <Routes>
          <Route path="/map" element={<MapPage />} />
          <Route path="/assets/:id" element={<div>Asset Detail Page</div>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>
  );
  const result = render(themed ? <ThemeProvider>{page}</ThemeProvider> : page);
  return { ...result, qc };
}

describe("MapPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockCircleMarkers.length = 0;
    mockPolylines.length = 0;
  });

  it("renders disabled message when map.enabled is false", async () => {
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.0.0",
      map: {
        enabled: false,
        tileUrl: "https://tile.openstreetmap.org/{z}/{x}/{y}.png",
        attribution: "© OpenStreetMap contributors",
      },
    });

    renderMapPage();

    expect(await screen.findByText(/map view is disabled/i)).toBeInTheDocument();
    expect(L.map).not.toHaveBeenCalled();
  });

  it("initializes map with configured tileUrl/attribution and handles single + cluster clicks", async () => {
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.0.0",
      map: {
        enabled: true,
        tileUrl: "https://tiles.example.com/{z}/{x}/{y}.png",
        attribution: "© Custom Tiles",
      },
    });
    vi.mocked(api.getLocationPoints).mockResolvedValue([
      { lat: 38.72, lon: -9.14, count: 1, assetId: 42, hasTrack: true },
      { lat: 48.85, lon: 2.35, count: 5, hasTrack: false },
    ]);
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
          properties: {
            nodeId: 42,
            pointCount: 2,
            maxAltRel: 45.2,
            distanceM: 1410,
            points: [
              { tMs: 0, lat: 38.72, lon: -9.14, altRel: 10 },
              { tMs: 1000, lat: 38.73, lon: -9.13, altRel: 45.2 },
            ],
          },
        },
      ],
    });

    renderMapPage();

    await waitFor(() => {
      expect(L.tileLayer).toHaveBeenCalledWith("https://tiles.example.com/{z}/{x}/{y}.png", {
        attribution: "© Custom Tiles",
        maxZoom: 19,
        referrerPolicy: "origin",
      });
    });

    await waitFor(() => {
      expect(mockCircleMarkers).toHaveLength(2);
    });
    expect(screen.getByText("6 located assets in view")).toBeInTheDocument();
    expect(L.circleMarker).toHaveBeenCalledWith(
      [38.72, -9.14],
      expect.objectContaining({ dashArray: "6 4", lineCap: "butt" }),
    );
    expect(mockCircleMarkers[0].bindTooltip).toHaveBeenCalledWith(
      "Select asset · Flight path",
      { direction: "top" },
    );
    expect(api.getAssetTrack).not.toHaveBeenCalled();

    // Clicking cluster zooms in.
    mockCircleMarkers[1].handlers.click();
    expect(mockMapInstance.setView).toHaveBeenCalledWith([48.85, 2.35], 6);

    // Clicking single asset selects it and draws its flight track.
    mockCircleMarkers[0].handlers.click();
    await waitFor(() => {
      expect(api.getAssetTrack).toHaveBeenCalledWith(42);
    });
    await waitFor(() => {
      expect(mockPolylines).toHaveLength(1);
    });
    expect(mockPolylines[0].latLngs).toEqual([
      [38.72, -9.14],
      [38.73, -9.13],
    ]);
    expect(mockMapInstance.fitBounds).toHaveBeenCalledWith(
      [[38.72, -9.14], [38.73, -9.13]],
      { padding: [32, 32], maxZoom: 17 },
    );
    expect(screen.getByText(/45\.2 m/)).toBeInTheDocument();

    // Clicking "View asset" navigates to /assets/42.
    fireEvent.click(screen.getByRole("link", { name: "View asset" }));
    expect(await screen.findByText("Asset Detail Page")).toBeInTheDocument();
  });

  it("renders error alert instead of disabled message when config fails to load", async () => {
    vi.mocked(api.config).mockRejectedValue(new Error("Internal Server Error"));

    renderMapPage();

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/failed to load map configuration/i);
    expect(screen.queryByText(/map view is disabled/i)).not.toBeInTheDocument();
    expect(L.map).not.toHaveBeenCalled();
  });

  it.each([
    ["dark", "https://tiles.example.com/dark/{z}/{x}/{y}.png"],
    ["light", "https://tiles.example.com/{z}/{x}/{y}.png"],
  ])("uses the %s theme's tile URL when tileUrlDark is set", async (theme, expected) => {
    window.localStorage.setItem("branchdam.theme", JSON.stringify(theme));
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.0.0",
      map: {
        enabled: true,
        tileUrl: "https://tiles.example.com/{z}/{x}/{y}.png",
        tileUrlDark: "https://tiles.example.com/dark/{z}/{x}/{y}.png",
        attribution: "© Custom Tiles",
      },
    });
    vi.mocked(api.getLocationPoints).mockResolvedValue([]);

    renderMapPage("/map", { themed: true });

    await waitFor(() => {
      expect(L.tileLayer).toHaveBeenCalledWith(expected, expect.objectContaining({ attribution: "© Custom Tiles" }));
    });
    window.localStorage.removeItem("branchdam.theme");
  });

  it("clears loading indicator when points query fails", async () => {
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.0.0",
      map: {
        enabled: true,
        tileUrl: "https://tile.openstreetmap.org/{z}/{x}/{y}.png",
        attribution: "© OpenStreetMap contributors",
      },
    });
    vi.mocked(api.getLocationPoints).mockRejectedValue(new Error("Network error"));

    renderMapPage();

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/failed to load map points/i);
    expect(screen.queryByText(/loading points/i)).not.toBeInTheDocument();
  });

  it("keeps the live map mounted across a transient background config refetch error", async () => {
    const validConfig = {
      version: "v1.0.0",
      map: {
        enabled: true,
        tileUrl: "https://tile.openstreetmap.org/{z}/{x}/{y}.png",
        attribution: "© OpenStreetMap contributors",
      },
    };
    vi.mocked(api.config).mockResolvedValue(validConfig);
    vi.mocked(api.getLocationPoints).mockResolvedValue([]);

    const { qc } = renderMapPage();

    await waitFor(() => {
      expect(L.map).toHaveBeenCalledTimes(1);
    });
    const initialContainer = vi.mocked(L.map).mock.calls[0][0] as HTMLElement;
    expect(initialContainer.isConnected).toBe(true);

    vi.mocked(api.config).mockRejectedValueOnce(new Error("Temporary 503"));
    mockMapInstance.invalidateSize.mockClear();
    await qc.invalidateQueries({ queryKey: ["config"] });

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(/failed to refresh map configuration/i);
    expect(initialContainer.isConnected).toBe(true);
    expect(mockMapInstance.remove).not.toHaveBeenCalled();
    expect(mockMapInstance.invalidateSize).toHaveBeenCalledTimes(1);

    vi.mocked(api.config).mockResolvedValueOnce(validConfig);
    mockMapInstance.invalidateSize.mockClear();
    await qc.invalidateQueries({ queryKey: ["config"] });

    await waitFor(() => {
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });
    expect(L.map).toHaveBeenCalledTimes(1);
    expect(initialContainer.isConnected).toBe(true);
    expect(screen.getByRole("region", { name: "Asset locations map" })).toBe(initialContainer);
    expect(mockMapInstance.invalidateSize).toHaveBeenCalledTimes(1);
  });

  it("sends URL filters with getLocationPoints and clears them via the chip", async () => {
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.0.0",
      map: {
        enabled: true,
        tileUrl: "https://tile.openstreetmap.org/{z}/{x}/{y}.png",
        attribution: "© OpenStreetMap contributors",
      },
    });
    vi.mocked(api.getLocationPoints).mockResolvedValue([
      { lat: 46.54, lon: 12.13, count: 1, assetId: 10, hasTrack: false },
    ]);

    renderMapPage("/map?capturedFrom=2026-09-01T00:00:00Z&capturedTo=2026-10-01T00:00:00Z&person=Anna");

    await waitFor(() => {
      expect(api.getLocationPoints).toHaveBeenCalledWith(
        "-20.00000,-10.00000,20.00000,50.00000",
        4,
        {
          capturedFrom: "2026-09-01T00:00:00Z",
          capturedTo: "2026-10-01T00:00:00Z",
          person: "Anna",
        },
      );
    });
    expect(screen.getByText("Filtered: 2 filters")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Clear map filters" }));

    await waitFor(() => {
      expect(screen.queryByText(/Filtered:/)).not.toBeInTheDocument();
      expect(api.getLocationPoints).toHaveBeenLastCalledWith(
        "-20.00000,-10.00000,20.00000,50.00000",
        4,
        undefined,
      );
    });
  });

  it("shows collection name in the filter chip and preserves filters when selecting an asset", async () => {
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.0.0",
      map: {
        enabled: true,
        tileUrl: "https://tile.openstreetmap.org/{z}/{x}/{y}.png",
        attribution: "© OpenStreetMap contributors",
      },
    });
    vi.mocked(api.listCollections).mockResolvedValue({
      collections: [
        { id: 7, name: "Dolomites trip", query: {}, queryValid: true, shared: false, publishEnabled: false, ownerUserId: 1, ownerName: "admin", includedCount: 3, excludedCount: 0, createdAt: 0, updatedAt: 0 },
      ],
    });
    vi.mocked(api.getLocationPoints).mockResolvedValue([
      { lat: 46.54, lon: 12.13, count: 1, assetId: 42, hasTrack: false },
    ]);
    vi.mocked(api.getAssetTrack).mockResolvedValue({ type: "FeatureCollection", features: [] });

    renderMapPage("/map?collection=7");

    await waitFor(() => {
      expect(api.getLocationPoints).toHaveBeenCalledWith(
        "-20.00000,-10.00000,20.00000,50.00000",
        4,
        { collection: 7 },
      );
    });
    expect(await screen.findByText("Filtered: Dolomites trip")).toBeInTheDocument();

    await waitFor(() => expect(mockCircleMarkers).toHaveLength(1));
    mockCircleMarkers[0].handlers.click();

    expect(await screen.findByText("Asset #42")).toBeInTheDocument();
    expect(screen.getByText("Filtered: Dolomites trip")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Clear" }));
    await waitFor(() => expect(screen.queryByText("Asset #42")).not.toBeInTheDocument());
    expect(screen.getByText("Filtered: Dolomites trip")).toBeInTheDocument();
  });

  describe("collection picker", () => {
    const col = (id: number, name: string, over: Record<string, unknown> = {}) => ({
      id,
      name,
      query: {},
      queryValid: true,
      shared: false,
      publishEnabled: false,
      ownerUserId: 1,
      ownerName: "admin",
      includedCount: 0,
      excludedCount: 0,
      createdAt: 0,
      updatedAt: 0,
      ...over,
    });
    const enableMap = () =>
      vi.mocked(api.config).mockResolvedValue({
        version: "v1.0.0",
        map: { enabled: true, tileUrl: "https://tile.openstreetmap.org/{z}/{x}/{y}.png", attribution: "x" },
      });
    const BBOX = "-20.00000,-10.00000,20.00000,50.00000";

    beforeEach(() => {
      enableMap();
      vi.mocked(api.getLocationPoints).mockResolvedValue([{ lat: 1, lon: 2, count: 1, assetId: 42, hasTrack: false }]);
      vi.mocked(api.getAssetTrack).mockResolvedValue({ type: "FeatureCollection", features: [] });
      vi.mocked(api.listCollections).mockResolvedValue({
        collections: [
          col(7, "Videos", { query: { mediaType: "video" } }),
          col(8, "Broken", { queryValid: false }),
        ],
      });
    });

    it("sends a picked collection's filters, names it in the chip, and 'All assets' clears them", async () => {
      renderMapPage();
      const select = await screen.findByRole("combobox", { name: "Collection" });
      await waitFor(() => expect(select).toBeEnabled());
      await waitFor(() => expect(api.getLocationPoints).toHaveBeenCalledWith(BBOX, 4, undefined));

      fireEvent.change(select, { target: { value: "7" } });
      await waitFor(() =>
        expect(api.getLocationPoints).toHaveBeenCalledWith(BBOX, 4, { collection: 7, mediaType: "video" }),
      );
      expect(await screen.findByText("Filtered: Videos + 1 filter")).toBeInTheDocument();
      expect(select).toHaveValue("7");

      vi.mocked(api.getLocationPoints).mockClear();
      fireEvent.change(select, { target: { value: "" } });
      await waitFor(() => expect(api.getLocationPoints).toHaveBeenCalledWith(BBOX, 4, undefined));
      expect(screen.queryByText(/^Filtered:/)).not.toBeInTheDocument();
    });

    it("keeps assetId across both choices", async () => {
      renderMapPage("/map?assetId=42");
      const select = await screen.findByRole("combobox", { name: "Collection" });
      await waitFor(() => expect(select).toBeEnabled());
      fireEvent.change(select, { target: { value: "7" } });
      await waitFor(() => expect(api.getLocationPoints).toHaveBeenCalledWith(BBOX, 4, expect.objectContaining({ collection: 7 })));
      expect(screen.getByText("Asset #42")).toBeInTheDocument();
      fireEvent.change(select, { target: { value: "" } });
      await waitFor(() => expect(screen.queryByText(/^Filtered:/)).not.toBeInTheDocument());
      expect(screen.getByText("Asset #42")).toBeInTheDocument();
    });

    it("shows All assets for an unknown collection but keeps its filters", async () => {
      renderMapPage("/map?collection=99&mediaType=video");
      const select = await screen.findByRole("combobox", { name: "Collection" });
      await waitFor(() => expect(select).toBeEnabled());
      expect(select).toHaveValue("");
      await waitFor(() =>
        expect(api.getLocationPoints).toHaveBeenCalledWith(BBOX, 4, { collection: 99, mediaType: "video" }),
      );
    });

    it("disables the select while collections load", async () => {
      vi.mocked(api.listCollections).mockReturnValue(new Promise(() => {}));
      renderMapPage();
      const select = await screen.findByRole("combobox", { name: "Collection" });
      expect(select).toBeDisabled();
    });

    it("lists a collection with invalid filters as disabled", async () => {
      renderMapPage();
      const option = await screen.findByRole("option", { name: "Broken (filters no longer valid)" });
      expect(option).toBeDisabled();
      expect(screen.getByRole("option", { name: "Videos" })).toBeEnabled();
    });

    it("hides the select when collections fail to load, and the map still works", async () => {
      vi.mocked(api.listCollections).mockRejectedValue(new Error("boom"));
      renderMapPage();
      await waitFor(() => expect(mockCircleMarkers).toHaveLength(1));
      expect(screen.queryByRole("combobox", { name: "Collection" })).not.toBeInTheDocument();
      expect(screen.getByText("1 located asset in view")).toBeInTheDocument();
    });
  });
});
