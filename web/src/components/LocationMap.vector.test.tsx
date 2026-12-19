import { act, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import LocationMap from "./LocationMap";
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
  NavigationControl: function (opts: Record<string, unknown>) {
    return (k().module.NavigationControl as (o: unknown) => unknown)(opts);
  },
  Marker: function (opts: Record<string, unknown>) {
    return (k().module.Marker as (o: unknown) => unknown)(opts);
  },
}));

const leaflet = vi.hoisted(() => ({ map: vi.fn() }));
vi.mock("leaflet", () => {
  const map = { on: vi.fn(), off: vi.fn(), remove: vi.fn(), getBounds: vi.fn(() => ({ contains: () => true })), panTo: vi.fn() };
  const marker = { addTo: vi.fn(() => marker), on: vi.fn(), setLatLng: vi.fn(), remove: vi.fn() };
  leaflet.map.mockImplementation(() => map);
  return {
    default: {
      map: leaflet.map,
      tileLayer: vi.fn(() => ({ addTo: vi.fn() })),
      marker: vi.fn(() => marker),
      divIcon: vi.fn(),
    },
  };
});
vi.mock("leaflet/dist/leaflet.css", () => ({}));

const STYLE = "https://tiles.example/style.json";

function renderMap(props: Partial<React.ComponentProps<typeof LocationMap>> = {}) {
  return render(
    <LocationMap tileUrl="https://t/{z}/{x}/{y}.png" vectorStyleUrl={STYLE} label="Location map" className="h-40" {...props} />,
  );
}

describe("LocationMap with the vector renderer", () => {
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

  it("shows the pin on MapLibre, centred on it", async () => {
    renderMap({ lat: 46.5, lon: 12.1 });
    await loaded();
    expect(leaflet.map).not.toHaveBeenCalled();
    expect(k().module.Map).toHaveBeenCalledWith(expect.objectContaining({ center: [12.1, 46.5], interactive: false, scrollZoom: false }));
    await waitFor(() => expect(k().state.markers).toHaveLength(1));
    expect(k().state.markers[0]!.lngLat).toEqual([12.1, 46.5]);
    expect(k().state.markers[0]!.options.draggable).toBe(false);
    expect(screen.queryByRole("button", { name: "3D" })).toBeNull();
    expect(k().map.addControl).not.toHaveBeenCalled();
  });

  it("places the pin on click through onPick, normalising the longitude", async () => {
    const onPick = vi.fn();
    renderMap({ editable: true, onPick });
    await loaded();
    act(() => k().state.handlers.click?.({ lngLat: { lat: 10, lng: 190 } }));
    expect(onPick).toHaveBeenCalledWith(10, -170);
    expect(k().module.NavigationControl).toHaveBeenCalled();
    expect(k().map.addControl).toHaveBeenCalledTimes(1);
  });

  it("saves a dragged pin through onPick", async () => {
    const onPick = vi.fn();
    renderMap({ lat: 46.5, lon: 12.1, editable: true, onPick });
    await loaded();
    await waitFor(() => expect(k().state.markers).toHaveLength(1));
    expect(k().state.markers[0]!.options.draggable).toBe(true);
    act(() => k().state.markers[0]!.dragTo(13, 47));
    expect(onPick).toHaveBeenCalledWith(47, 13);
  });

  it("moves the pin when the position changes and has a 3D toggle when editable", async () => {
    const { rerender } = renderMap({ lat: 46.5, lon: 12.1, editable: true });
    await loaded();
    await waitFor(() => expect(k().state.markers).toHaveLength(1));
    rerender(
      <LocationMap tileUrl="https://t/{z}/{x}/{y}.png" vectorStyleUrl={STYLE} label="Location map" className="h-40" lat={47} lon={13} editable />,
    );
    await waitFor(() => expect(k().state.markers[0]!.setLngLat).toHaveBeenLastCalledWith([13, 47]));
    act(() => screen.getByRole("button", { name: "3D" }).click());
    expect(k().map.easeTo).toHaveBeenCalledWith({ pitch: 60 });
  });

  it("shows the 3D button on a read-only map with showTilt, unless threeD is off", async () => {
    const { unmount } = renderMap({ lat: 46.5, lon: 12.1, showTilt: true });
    await loaded();
    await waitFor(() => expect(screen.getByRole("button", { name: "3D" })).toBeTruthy());
    unmount();
    kit.current = createMapLibreMock();
    renderMap({ lat: 46.5, lon: 12.1, showTilt: true, vectorThreeD: false });
    await loaded();
    await waitFor(() => expect(k().state.markers).toHaveLength(1));
    expect(screen.queryByRole("button", { name: "3D" })).toBeNull();
  });

  it("falls back to Leaflet when WebGL is unsupported", async () => {
    stubWebGL(false);
    renderMap({ lat: 46.5, lon: 12.1 });
    await waitFor(() => expect(leaflet.map).toHaveBeenCalled());
    expect(k().module.Map).not.toHaveBeenCalled();
  });
});
