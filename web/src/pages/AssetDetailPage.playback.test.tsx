import { act, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import L from "leaflet";
import AssetDetailPage from "./AssetDetailPage";
import { api } from "../api/client";
import type { AssetDetail, AssetTrackGeoJSON } from "../api/types";

const mapHandlers: Record<string, ((e: unknown) => void)[]> = {};

const mockMap = {
  on: vi.fn((event: string, cb: (e: unknown) => void) => {
    mapHandlers[event] ??= [];
    mapHandlers[event].push(cb);
  }),
  off: vi.fn((event: string, cb: (e: unknown) => void) => {
    mapHandlers[event] = (mapHandlers[event] ?? []).filter((h) => h !== cb);
  }),
  fitBounds: vi.fn(),
  invalidateSize: vi.fn(),
  remove: vi.fn(),
  latLngToContainerPoint: vi.fn(([lat, lon]: [number, number]) => ({
    x: lon * 1000,
    y: lat * 1000,
  })),
};

const mockLayerGroup = {
  addTo: vi.fn(() => mockLayerGroup),
  clearLayers: vi.fn(),
  remove: vi.fn(),
};

vi.mock("leaflet", () => ({
  default: {
    map: vi.fn(() => mockMap),
    tileLayer: vi.fn(() => mockLayerGroup),
    layerGroup: vi.fn(() => mockLayerGroup),
    polyline: vi.fn(() => mockLayerGroup),
    circleMarker: vi.fn(() => mockLayerGroup),
    marker: vi.fn(() => mockLayerGroup),
    divIcon: vi.fn((opts: unknown) => opts),
  },
}));

vi.mock("leaflet/dist/leaflet.css", () => ({}));

vi.mock("../api/client", () => ({
  api: {
    me: vi.fn().mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false, attributionUserId: 7 }),
    config: vi.fn().mockResolvedValue({
      version: "v1.0.0",
      map: {
        enabled: true,
        tileUrl: "https://tiles.example.com/{z}/{x}/{y}.png",
        attribution: "© Tiles",
      },
    }),
    getAsset: vi.fn(),
    getAssetLineage: vi.fn().mockResolvedValue({ nodes: [], edges: [] }),
    getAssetMetadata: vi.fn().mockResolvedValue({ metadata: [] }),
    getAssetSyncStatus: vi.fn().mockResolvedValue({ sync: [] }),
    getSimilarAssets: vi.fn().mockResolvedValue({ assets: [] }),
    getSmartSearchStatus: vi.fn(),
    listAssetTags: vi.fn().mockResolvedValue({ tags: [] }),
    listAssetAnnotations: vi.fn().mockResolvedValue({ annotations: [] }),
    getAssetFields: vi.fn().mockResolvedValue({ fields: [] }),
    getAssetPeople: vi.fn().mockResolvedValue({ people: [] }),
    getAssetEnrichment: vi.fn().mockResolvedValue({
      nodeId: 42,
      faces: { state: "notApplicable", reason: "" },
      smartSearch: { state: "notApplicable", reason: "" },
      transcript: { state: "notApplicable", reason: "" },
      ocr: { state: "notApplicable", reason: "" },
      summary: { state: "notApplicable", reason: "" },
    }),
    getAssetLocation: vi.fn().mockResolvedValue({
      location: {
        lat: 46.5,
        lon: 12.1,
        source: "dji_srt",
        countryCode: "IT",
        country: "Italy",
        admin1: "Veneto",
        city: "Cortina",
        updatedAt: 1000,
        places: [],
      },
    }),
    getAssetTrack: vi.fn(),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listCollections: vi.fn().mockResolvedValue({ collections: [] }),
    listAssetFrames: vi.fn().mockResolvedValue({ frames: [], total: 0 }),
    getAssetTranscript: vi.fn().mockResolvedValue({ state: "notApplicable", segments: [] }),
    getAssetOcr: vi.fn().mockResolvedValue({ state: "notApplicable", lines: [] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    streamUrl: vi.fn((id: number) => `/api/v1/assets/${id}/stream`),
  },
}));

const videoAsset: AssetDetail = {
  duplicateCopies: [],
  metadataConflicts: [],
  catalogEdits: [],
  id: 42,
  nodeUuid: "uuid-42",
  filePath: "/mnt/scratch/DJI_0001.mp4",
  fileName: "DJI_0001.mp4",
  fileExt: "mp4",
  sizeBytes: 123456,
  indexingStatus: "INDEXED_FULL",
  graphStatus: "UNLINKED",
  lifecycleState: "ACTIVE",
  storageLocationId: 7,
  thumbState: "READY",
  orphanedCompanion: false,
};

const track: AssetTrackGeoJSON = {
  type: "FeatureCollection",
  bbox: [12.1, 46.5, 12.2, 46.6],
  features: [
    {
      type: "Feature",
      geometry: {
        type: "LineString",
        coordinates: [
          [12.1, 46.5],
          [12.2, 46.6],
        ],
      },
      properties: {
        nodeId: 42,
        pointCount: 2,
        distanceM: 100,
        points: [
          { tMs: 0, lat: 46.5, lon: 12.1, altRel: 10 },
          { tMs: 10000, lat: 46.6, lon: 12.2, altRel: 30 },
        ],
      },
    },
  ],
};

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={["/assets/42"]}>
        <Routes>
          <Route path="/assets/:id" element={<AssetDetailPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("AssetDetailPage flight map playback sync", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    for (const key of Object.keys(mapHandlers)) {
      delete mapHandlers[key];
    }
    vi.mocked(api.getAsset).mockResolvedValue(videoAsset);
    vi.mocked(api.getAssetTrack).mockResolvedValue(track);
  });

  it("moves the position marker on video timeupdate and seeks on track click or Play from here", async () => {
    const user = userEvent.setup();
    renderPage();

    await screen.findByRole("region", { name: "Flight path map" }, { timeout: 5000 });
    const video = screen.getByTestId("asset-video-player") as HTMLVideoElement;

    // Initial position marker at 0:00 (start lat/lon).
    expect(L.circleMarker).toHaveBeenCalledWith(
      [46.5, 12.1],
      expect.objectContaining({ radius: 6, interactive: false }),
    );

    // Simulate video playback to 5s (midpoint between 0s and 10s).
    vi.mocked(L.circleMarker).mockClear();
    Object.defineProperty(video, "currentTime", { writable: true, value: 5 });
    fireEvent.timeUpdate(video);

    expect(L.circleMarker).toHaveBeenCalledWith(
      [expect.closeTo(46.55, 5), expect.closeTo(12.15, 5)],
      expect.objectContaining({ radius: 6, interactive: false }),
    );

    // Clicking the track at the end point (10000 ms) sets video.currentTime to 10.
    act(() => {
      for (const cb of mapHandlers["click"] ?? []) {
        cb({ latlng: { lat: 46.6, lng: 12.2 } });
      }
    });
    expect(video.currentTime).toBe(10);

    // Hovering the start point and clicking "Play from here" sets video.currentTime to 0.
    act(() => {
      for (const cb of mapHandlers["mousemove"] ?? []) {
        cb({ latlng: { lat: 46.5, lng: 12.1 } });
      }
    });
    await user.click(screen.getByRole("button", { name: "Play from here" }));
    expect(video.currentTime).toBe(0);
  });
});
