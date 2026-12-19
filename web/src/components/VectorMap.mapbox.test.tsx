import { act, render, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import VectorMap from "./VectorMap";
import { setMapboxToken } from "../lib/mapbox";
import { createMapLibreMock, stubWebGL } from "./vectorMapTestKit";

const kit = vi.hoisted(() => ({ current: null as unknown, lib: { accessToken: "" } as Record<string, unknown> }));
type Kit = ReturnType<typeof createMapLibreMock>;
const k = () => kit.current as Kit;

vi.mock("maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url", () => ({ default: "/assets/worker.js" }));
vi.mock("maplibre-gl/dist/maplibre-gl.css", () => ({}));
vi.mock("mapbox-gl/dist/mapbox-gl.css", () => ({}));
vi.mock("maplibre-gl", () => ({
  setWorkerUrl: (...a: unknown[]) => (k().module.setWorkerUrl as (...x: unknown[]) => void)(...a),
  Map: function (opts: Record<string, unknown>) {
    return (k().module.Map as (o: unknown) => unknown)(opts);
  },
}));
// Mapbox GL is a default export (its UMD build); the same fake map stands behind it.
vi.mock("mapbox-gl", () => ({
  default: kit.lib,
}));

const MAPBOX_STYLE = "mapbox://styles/mapbox/standard";

function props(over: Partial<React.ComponentProps<typeof VectorMap>> = {}): React.ComponentProps<typeof VectorMap> {
  return {
    styleUrl: MAPBOX_STYLE,
    selectedAssetId: null,
    label: "Asset locations map",
    className: "h-40",
    onViewportChange: vi.fn(),
    onSelectAsset: vi.fn(),
    onUnavailable: vi.fn(),
    ...over,
  };
}

describe("VectorMap with a Mapbox style", () => {
  beforeEach(() => {
    kit.current = createMapLibreMock();
    kit.lib.Map = function (opts: Record<string, unknown>) {
      return (k().module.Map as (o: unknown) => unknown)(opts);
    };
    kit.lib.accessToken = "";
    k().map.getBounds = vi.fn(() => ({ getSouth: () => 1, getNorth: () => 2, getWest: () => 3, getEast: () => 4 })) as never;
    (k().map as Record<string, unknown>).getZoom = vi.fn(() => 5);
    stubWebGL(true);
    setMapboxToken("pk.test");
  });
  afterEach(() => {
    vi.restoreAllMocks();
    setMapboxToken("");
  });

  it("creates its map through Mapbox GL with the token and the style", async () => {
    render(<VectorMap {...props()} />);
    await waitFor(() => expect(k().module.Map).toHaveBeenCalled());
    expect(kit.lib.accessToken).toBe("pk.test");
    expect(k().state.constructed[0]).toMatchObject({ style: MAPBOX_STYLE, accessToken: "pk.test" });
    // MapLibre's worker URL is for MapLibre only.
    expect(k().module.setWorkerUrl).not.toHaveBeenCalled();
  });

  it("labels clusters with a Mapbox font stack", async () => {
    render(<VectorMap {...props()} />);
    await waitFor(() => expect(k().module.Map).toHaveBeenCalled());
    act(() => k().state.handlers.load?.());
    const labels = k().state.layers.find((l) => l.id === "bdam-cluster-labels") as { layout: { "text-font": string[] } } | undefined;
    expect(labels?.layout["text-font"][0]).toBe("DIN Pro Medium");
  });

  it("uses MapLibre and its worker for an https style", async () => {
    render(<VectorMap {...props({ styleUrl: "https://tiles.example/style.json" })} />);
    await waitFor(() => expect(k().module.Map).toHaveBeenCalled());
    expect(k().module.setWorkerUrl).toHaveBeenCalledWith("/assets/worker.js");
    expect(k().state.constructed[0]).not.toHaveProperty("accessToken");
  });

  it("adds Mapbox's DEM, not a Terrarium tile template, for the 3D terrain", async () => {
    render(<VectorMap {...props({ terrainUrl: "mapbox://mapbox.mapbox-terrain-dem-v1" })} />);
    await waitFor(() => expect(k().module.Map).toHaveBeenCalled());
    act(() => k().state.handlers.load?.());
    const { setTerrainEnabled } = await import("../lib/vectorTerrain");
    setTerrainEnabled(k().map as never, "mapbox://mapbox.mapbox-terrain-dem-v1", true);
    expect(k().map.addSource).toHaveBeenCalledWith("bdam-terrain-dem", {
      type: "raster-dem",
      url: "mapbox://mapbox.mapbox-terrain-dem-v1",
      tileSize: 512,
      maxzoom: 14,
    });
    expect(k().map.setTerrain).toHaveBeenCalledWith({ source: "bdam-terrain-dem", exaggeration: 1 });
  });
});
