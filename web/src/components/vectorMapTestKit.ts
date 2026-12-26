// Shared mock of maplibre-gl for the vector TrackMap/LocationMap tests.
import { vi } from "vitest";

type Handler = (e?: unknown) => void;

export function createMapLibreMock() {
  const state = {
    handlers: {} as Record<string, Handler>,
    container: document.createElement("div") as HTMLElement,
    sources: {} as Record<string, { setData: ReturnType<typeof vi.fn> }>,
    layers: [] as Array<{ id: string; type: string; source?: string }>,
    markers: [] as Array<{
      options: Record<string, unknown>;
      lngLat?: [number, number];
      handlers: Record<string, Handler>;
      setLngLat: ReturnType<typeof vi.fn>;
      remove: ReturnType<typeof vi.fn>;
      dragTo: (lng: number, lat: number) => void;
    }>,
    constructed: [] as Array<Record<string, unknown>>,
  };
  const listeners = new Map<string, Set<Handler>>();
  const map = {
    // `state.handlers[key]` dispatches to every listener of that key, as MapLibre does.
    on: vi.fn((event: string, a: string | Handler, b?: Handler) => {
      const key = typeof a === "string" ? `${event}:${a}` : event;
      const set = listeners.get(key) ?? new Set<Handler>();
      listeners.set(key, set.add((typeof a === "string" ? b : a) as Handler));
      state.handlers[key] = (e) => [...set].forEach((handler) => handler(e));
    }),
    remove: vi.fn(() => listeners.forEach((set) => set.clear())),
    resize: vi.fn(),
    getContainer: vi.fn(() => state.container),
    getStyle: vi.fn(() => ({ layers: [] })),
    addSource: vi.fn((id: string) => {
      state.sources[id] = { setData: vi.fn() };
    }),
    getSource: vi.fn((id: string) => state.sources[id]),
    addLayer: vi.fn((layer: { id: string; type: string; source?: string }) => {
      state.layers.push(layer);
    }),
    getLayer: vi.fn((id: string) => state.layers.find((l) => l.id === id)),
    removeLayer: vi.fn((id: string) => {
      state.layers = state.layers.filter((l) => l.id !== id);
    }),
    removeSource: vi.fn((id: string) => {
      delete state.sources[id];
    }),
    setLayoutProperty: vi.fn(),
    setTerrain: vi.fn(),
    // The ground elevation under a position (m); null while the DEM has not loaded.
    queryTerrainElevation: vi.fn((): number | null => 1000),
    loaded: vi.fn(() => true),
    off: vi.fn((event: string, handler: Handler) => {
      listeners.get(event)?.delete(handler);
    }),
    getZoom: vi.fn(() => 12),
    // What the layers show; [] stands for a source that failed to load.
    queryRenderedFeatures: vi.fn<(options?: { layers: string[] }) => unknown[]>(() => [{}]),
    triggerRepaint: vi.fn(),
    fitBounds: vi.fn(),
    easeTo: vi.fn(),
    panTo: vi.fn(),
    project: vi.fn(([lon, lat]: [number, number]) => ({ x: lon * 1000, y: lat * 1000 })),
    getBounds: vi.fn(() => ({ contains: () => true })),
    addControl: vi.fn(),
  };
  const module = {
    setWorkerUrl: vi.fn(),
    NavigationControl: vi.fn(),
    Map: vi.fn(function (opts: Record<string, unknown>) {
      state.constructed.push(opts);
      if (opts.container instanceof HTMLElement) state.container = opts.container;
      return map;
    }),
    Marker: vi.fn(function (options: Record<string, unknown>) {
      const marker = {
        options,
        lngLat: undefined as [number, number] | undefined,
        handlers: {} as Record<string, Handler>,
        setLngLat: vi.fn((ll: [number, number]) => {
          marker.lngLat = ll;
          return marker;
        }),
        addTo: vi.fn(() => marker),
        on: vi.fn((event: string, cb: Handler) => {
          marker.handlers[event] = cb;
        }),
        getLngLat: () => ({ lng: marker.lngLat![0], lat: marker.lngLat![1] }),
        remove: vi.fn(),
        dragTo: (lng: number, lat: number) => {
          marker.lngLat = [lng, lat];
          marker.handlers.dragend?.();
        },
      };
      state.markers.push(marker);
      return marker;
    }),
  };
  return { state, map, module };
}

export function stubWebGL(available: boolean) {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation((() =>
    available ? {} : null) as never);
}
