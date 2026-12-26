import { act, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import TrackMap from "./TrackMap";
import type { AssetTrackGeoJSON } from "../api/types";
import { createMapLibreMock, stubWebGL } from "./vectorMapTestKit";
import type { Track3DLayer } from "../lib/track3dLayer";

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
          [12.1, 46.5, 0],
          [12.15, 46.55, 80],
          [12.2, 46.6, -20],
        ],
      },
      properties: {
        nodeId: 1,
        pointCount: 3,
        distanceM: 100,
        points: [
          { tMs: 0, lat: 46.5, lon: 12.1, altRel: 0 },
          { tMs: 3000, lat: 46.55, lon: 12.15, altRel: 80 },
          { tMs: 6000, lat: 46.6, lon: 12.2, altRel: -20 },
        ],
      },
    },
  ],
};

const STYLE = "https://tiles.example/style.json";
const TERRAIN = "https://dem.example/terrarium/{z}/{x}/{y}.png";

function renderMap(props: Partial<React.ComponentProps<typeof TrackMap>> = {}) {
  return render(
    <TrackMap
      tileUrl="https://t/{z}/{x}/{y}.png"
      vectorStyleUrl={STYLE}
      vectorTerrainUrl={TERRAIN}
      track={track}
      label="Flight path map"
      className="h-40"
      {...props}
    />,
  );
}

describe("TrackMap 3D terrain on the vector renderer", () => {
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

  it("adds a terrarium raster-dem source and terrain when 3D is on, and no DEM source before", async () => {
    renderMap();
    await loaded();
    // 3D off: the map is flat and no DEM source exists (so no elevation tile is requested).
    expect(k().map.setTerrain).toHaveBeenLastCalledWith(null);
    expect(k().map.addSource).not.toHaveBeenCalledWith("bdam-terrain-dem", expect.anything());

    act(() => screen.getByRole("button", { name: "3D" }).click());
    expect(k().map.addSource).toHaveBeenCalledWith(
      "bdam-terrain-dem",
      expect.objectContaining({ type: "raster-dem", encoding: "terrarium", tiles: [TERRAIN] }),
    );
    expect(k().map.setTerrain).toHaveBeenLastCalledWith({ source: "bdam-terrain-dem", exaggeration: 1 });
    expect(k().state.layers.map((l) => l.id)).toContain("bdam-hillshade");

    // 3D off again: flat, and the DEM source is gone.
    act(() => screen.getByRole("button", { name: "3D" }).click());
    expect(k().map.setTerrain).toHaveBeenLastCalledWith(null);
    expect(k().map.removeSource).toHaveBeenCalledWith("bdam-terrain-dem");
    expect(k().map.removeSource).toHaveBeenCalledWith("bdam-hillshade-dem");
  });

  it("draws the track as a 3D custom layer on terrain and hides the flat line", async () => {
    renderMap();
    await loaded();
    expect(k().state.layers.map((l) => l.id)).not.toContain("bdam-track-3d");
    act(() => screen.getByRole("button", { name: "3D" }).click());
    expect(k().state.layers.map((l) => l.id)).toContain("bdam-track-3d");
    expect(k().state.layers.find((l) => l.id === "bdam-track-3d")?.type).toBe("custom");
    expect(k().map.setLayoutProperty).toHaveBeenCalledWith("bdam-track-line", "visibility", "none");

    act(() => screen.getByRole("button", { name: "3D" }).click());
    expect(k().state.layers.map((l) => l.id)).not.toContain("bdam-track-3d");
    expect(k().map.setLayoutProperty).toHaveBeenLastCalledWith("bdam-playback-position", "visibility", "visible");
  });

  it("keeps the flat track while the take-off elevation is unknown (the DEM has not loaded)", async () => {
    k().map.queryTerrainElevation.mockReturnValue(null);
    renderMap();
    await loaded();
    act(() => screen.getByRole("button", { name: "3D" }).click());
    expect(k().state.layers.map((l) => l.id)).not.toContain("bdam-track-3d");
    // The DEM arrives: the next idle draws the 3D path.
    k().map.queryTerrainElevation.mockReturnValue(1200);
    act(() => k().state.handlers.idle?.());
    expect(k().state.layers.map((l) => l.id)).toContain("bdam-track-3d");
  });

  // Runs the 3D layer the way MapLibre does, on a WebGL whose shaders compile and link, or do not.
  function paint3D(shadersWork: boolean) {
    const gl = new Proxy({} as Record<string, unknown>, {
      get: (_, name) =>
        name === "getShaderParameter" || name === "getProgramParameter" ? () => shadersWork : () => ({}),
    }) as unknown as WebGL2RenderingContext;
    const layer = k().state.layers.find((l) => l.id === "bdam-track-3d") as unknown as Track3DLayer;
    layer.onAdd!(k().map as never, gl);
    act(() => void layer.render(gl, { modelViewProjectionMatrix: new Array(16).fill(0) } as never));
  }

  it("marks the 3D path only once it is painted, and the map drawn only at the idle after that", async () => {
    renderMap();
    await loaded();
    const { container } = k().state;
    act(() => k().state.handlers.idle?.());
    expect(container.dataset.mapTrack).toBe("true");
    act(() => screen.getByRole("button", { name: "3D" }).click());
    expect(container.dataset.track3d).toBeUndefined();

    // The idle that rebuilds the path leaves the map not drawn and the new path not painted.
    paint3D(true);
    act(() => k().state.handlers.idle?.());
    expect(container.dataset.mapDrawn).toBe("false");
    expect(container.dataset.track3d).toBeUndefined();

    paint3D(true);
    expect(container.dataset.track3d).toBe("true");
    act(() => k().state.handlers.idle?.());
    expect(container.dataset.mapDrawn).toBe("true");

    act(() => screen.getByRole("button", { name: "3D" }).click());
    expect(container.dataset.track3d).toBeUndefined();
  });

  it.each(["bdam-track-line", "bdam-track-ends"])(
    "never marks the flight path when the map goes idle without %s",
    async (missing) => {
      k().map.queryRenderedFeatures.mockImplementation((o) => (o!.layers.includes(missing) ? [] : [{}]));
      renderMap();
      await loaded();
      act(() => k().state.handlers.idle?.());
      expect(k().state.container.dataset.mapDrawn).toBe("true");
      expect(k().state.container.dataset.mapTrack).toBeUndefined();
    },
  );

  it("never marks the 3D path when its shaders fail, so it is never painted", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    renderMap();
    await loaded();
    act(() => screen.getByRole("button", { name: "3D" }).click());
    paint3D(false);
    act(() => k().state.handlers.idle?.());
    paint3D(false);
    act(() => k().state.handlers.idle?.());
    expect(k().state.container.dataset.mapDrawn).toBe("true");
    expect(k().state.container.dataset.track3d).toBeUndefined();
  });

  it("waits for the map to be idle before building the 3D path while the DEM tiles load", async () => {
    renderMap();
    await loaded();
    k().map.loaded.mockReturnValue(false);
    act(() => screen.getByRole("button", { name: "3D" }).click());
    // Terrain tiles are still loading: no layer yet, and elevation is not read.
    expect(k().state.layers.map((l) => l.id)).not.toContain("bdam-track-3d");
    k().map.loaded.mockReturnValue(true);
    act(() => k().state.handlers.idle?.());
    expect(k().state.layers.map((l) => l.id)).toContain("bdam-track-3d");
    // A second idle settles the build and stops listening.
    act(() => k().state.handlers.idle?.());
    expect(k().map.off).toHaveBeenCalledWith("idle", expect.any(Function));
  });

  it("offers no 3D toggle and no terrain without a terrain URL", async () => {
    renderMap({ vectorTerrainUrl: undefined });
    await loaded();
    expect(screen.queryByRole("button", { name: "3D" })).toBeNull();
    expect(k().map.addSource).not.toHaveBeenCalledWith("bdam-terrain-dem", expect.anything());
  });

  it("offers no 3D toggle with threeD off, even when interactive and with a terrain URL", async () => {
    renderMap({ vectorThreeD: false, interactive: true });
    await loaded();
    expect(screen.queryByRole("button", { name: "3D" })).toBeNull();
    expect(k().map.addSource).not.toHaveBeenCalledWith("bdam-terrain-dem", expect.anything());
  });

  it("interactive map without a terrain URL tilts but requests no terrain", async () => {
    renderMap({ vectorTerrainUrl: undefined, interactive: true });
    await loaded();
    act(() => screen.getByRole("button", { name: "3D" }).click());
    expect(k().map.easeTo).toHaveBeenCalledWith({ pitch: 60 });
    expect(k().map.addSource).not.toHaveBeenCalledWith("bdam-terrain-dem", expect.anything());
    expect(k().state.layers.map((l) => l.id)).not.toContain("bdam-track-3d");
  });
});
