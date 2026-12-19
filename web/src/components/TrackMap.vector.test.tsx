import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import TrackMap from "./TrackMap";
import type { AssetTrackGeoJSON } from "../api/types";
import { createMapLibreMock, stubWebGL } from "./vectorMapTestKit";

const kit = vi.hoisted(() => ({ current: null as unknown }));
type Kit = ReturnType<typeof createMapLibreMock>;
const k = () => kit.current as Kit;

vi.mock("maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url", () => ({ default: "/assets/worker.js" }));
vi.mock("maplibre-gl/dist/maplibre-gl.css", () => ({}));
vi.mock("maplibre-gl", () => ({
  setWorkerUrl: (...a: unknown[]) => (k().module.setWorkerUrl as (...x: unknown[]) => void)(...a),
  Map: function (opts: Record<string, unknown>) {
    return (k().module.Map as (o: unknown) => unknown)(opts);
  },
}));

const leaflet = vi.hoisted(() => ({ map: vi.fn() }));
vi.mock("leaflet", () => {
  const layer = { addTo: vi.fn(() => layer), clearLayers: vi.fn(), remove: vi.fn() };
  const map = { on: vi.fn(), off: vi.fn(), remove: vi.fn(), fitBounds: vi.fn(), invalidateSize: vi.fn() };
  leaflet.map.mockImplementation(() => map);
  return {
    default: {
      map: leaflet.map,
      tileLayer: vi.fn(() => layer),
      layerGroup: vi.fn(() => layer),
      polyline: vi.fn(() => layer),
      circleMarker: vi.fn(() => layer),
      marker: vi.fn(() => layer),
      divIcon: vi.fn(),
    },
  };
});
vi.mock("leaflet/dist/leaflet.css", () => ({}));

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
        nodeId: 1,
        pointCount: 2,
        distanceM: 100,
        points: [
          { tMs: 0, lat: 46.5, lon: 12.1 },
          { tMs: 6000, lat: 46.6, lon: 12.2 },
        ],
      },
    },
  ],
};

const STYLE = "https://tiles.example/style.json";

function renderMap(props: Partial<React.ComponentProps<typeof TrackMap>> = {}) {
  return render(
    <TrackMap tileUrl="https://t/{z}/{x}/{y}.png" vectorStyleUrl={STYLE} track={track} label="Flight path map" className="h-40" {...props} />,
  );
}

describe("TrackMap with the vector renderer", () => {
  beforeEach(() => {
    kit.current = createMapLibreMock();
    leaflet.map.mockClear();
    stubWebGL(true);
  });
  afterEach(() => vi.restoreAllMocks());

  async function loaded() {
    await waitFor(() => expect(k().module.Map).toHaveBeenCalled());
    act(() => k().state.handlers.load?.());
  }

  it("draws the track on MapLibre as a line layer with its endpoints, and fits the bounds", async () => {
    renderMap();
    await loaded();
    expect(leaflet.map).not.toHaveBeenCalled();
    expect(k().module.Map).toHaveBeenCalledWith(expect.objectContaining({ style: STYLE, interactive: false }));
    expect(k().state.layers.find((l) => l.id === "bdam-track-line")).toMatchObject({ type: "line", source: "bdam-track" });
    expect(k().state.layers.some((l) => l.id === "bdam-track-ends")).toBe(true);
    const line = k().state.sources["bdam-track"]!.setData.mock.calls.at(-1)![0];
    expect(line.features[0].geometry.type).toBe("LineString");
    expect(k().state.sources["bdam-track-ends"]!.setData.mock.calls.at(-1)![0].features).toHaveLength(2);
    expect(k().map.fitBounds).toHaveBeenCalledWith(
      [
        [12.1, 46.5],
        [12.2, 46.6],
      ],
      expect.objectContaining({ padding: 32 }),
    );
  });

  it("moves the playback marker when currentTimeMs changes", async () => {
    const { rerender } = renderMap({ currentTimeMs: 0 });
    await loaded();
    const playback = () => k().state.sources["bdam-playback"]!.setData.mock.calls.at(-1)![0];
    expect(playback().features[0].geometry.coordinates).toEqual([12.1, 46.5]);
    rerender(
      <TrackMap tileUrl="https://t/{z}/{x}/{y}.png" vectorStyleUrl={STYLE} track={track} label="Flight path map" className="h-40" currentTimeMs={6000} />,
    );
    await waitFor(() => expect(playback().features[0].geometry.coordinates).toEqual([12.2, 46.6]));
  });

  it("seeks to the nearest point on click", async () => {
    const onSeek = vi.fn();
    renderMap({ onSeek, interactive: true });
    await loaded();
    act(() => k().state.handlers.click?.({ lngLat: { lat: 46.6, lng: 12.2 } }));
    expect(onSeek).toHaveBeenCalledWith(6000);
  });

  it("keeps the readout after the pointer leaves the path, and Escape hides it", async () => {
    const onSeek = vi.fn();
    const { container } = renderMap({ onSeek, interactive: true });
    await loaded();
    act(() => k().state.handlers.mousemove?.({ lngLat: { lat: 46.6, lng: 12.2 } }));
    expect(screen.getByTestId("track-point-details")).toHaveTextContent("0:06");
    // Far from the path: the readout stays with the same time.
    act(() => k().state.handlers.mousemove?.({ lngLat: { lat: 50, lng: 20 } }));
    expect(screen.getByTestId("track-point-details")).toHaveTextContent("0:06");
    act(() => screen.getByRole("button", { name: "Play from here" }).click());
    expect(onSeek).toHaveBeenCalledWith(6000);

    fireEvent.keyDown(screen.getByRole("button", { name: "Play from here" }), { key: "Escape" });
    expect(screen.queryByTestId("track-point-details")).toBeNull();

    act(() => k().state.handlers.mousemove?.({ lngLat: { lat: 46.6, lng: 12.2 } }));
    expect(screen.getByTestId("track-point-details")).toBeInTheDocument();
    fireEvent.mouseLeave(container.firstChild as Element);
    expect(screen.queryByTestId("track-point-details")).toBeNull();
  });

  it("offers the 3D toggle only when interactive", async () => {
    const { unmount } = renderMap();
    await loaded();
    expect(screen.queryByRole("button", { name: "3D" })).toBeNull();
    unmount();

    kit.current = createMapLibreMock();
    renderMap({ interactive: true });
    await loaded();
    const toggle = screen.getByRole("button", { name: "3D" });
    act(() => toggle.click());
    expect(k().map.easeTo).toHaveBeenCalledWith({ pitch: 60 });
  });

  it("falls back to Leaflet when WebGL is unsupported", async () => {
    stubWebGL(false);
    renderMap();
    await waitFor(() => expect(leaflet.map).toHaveBeenCalled());
    expect(k().module.Map).not.toHaveBeenCalled();
    expect(screen.getByRole("region", { name: "Flight path map" })).toBeInTheDocument();
  });

  it("falls back to Leaflet when the style fails to load", async () => {
    renderMap();
    await waitFor(() => expect(k().module.Map).toHaveBeenCalled());
    act(() => k().state.handlers.error?.());
    await waitFor(() => expect(leaflet.map).toHaveBeenCalled());
  });
});
