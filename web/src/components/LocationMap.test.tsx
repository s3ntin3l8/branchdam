import { act, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import L from "leaflet";
import LocationMap from "./LocationMap";

const handlers: Record<string, ((e: unknown) => void)[]> = {};
const mockMap = {
  on: vi.fn((event: string, cb: (e: unknown) => void) => {
    (handlers[event] ??= []).push(cb);
  }),
  off: vi.fn(),
  remove: vi.fn(),
  getBounds: vi.fn(() => ({ contains: () => true })),
  panTo: vi.fn(),
};
const markerHandlers: Record<string, () => void> = {};
const mockMarker = {
  addTo: vi.fn(() => mockMarker),
  on: vi.fn((event: string, cb: () => void) => {
    markerHandlers[event] = cb;
  }),
  setLatLng: vi.fn(),
  getLatLng: vi.fn(() => ({ lat: 10, lng: 190 })),
  remove: vi.fn(),
};
const mockLayer = { addTo: vi.fn(() => mockLayer) };

vi.mock("leaflet", () => ({
  default: {
    map: vi.fn(() => mockMap),
    tileLayer: vi.fn(() => mockLayer),
    marker: vi.fn(() => mockMarker),
    divIcon: vi.fn((opts: unknown) => opts),
  },
}));
vi.mock("leaflet/dist/leaflet.css", () => ({}));

const props = { tileUrl: "https://tiles.example.com/{z}/{x}/{y}.png", label: "Location map", className: "h-48" };

describe("LocationMap", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    for (const k of Object.keys(handlers)) delete handlers[k];
  });

  it("shows one pin centred at the pin zoom with an accessible name", () => {
    render(<LocationMap {...props} lat={46.5} lon={12.1} />);
    expect(screen.getByRole("region", { name: "Location map" })).toBeInTheDocument();
    expect(L.map).toHaveBeenCalledWith(
      expect.anything(),
      expect.objectContaining({ center: [46.5, 12.1], zoom: 13, dragging: false }),
    );
    expect(L.marker).toHaveBeenCalledWith([46.5, 12.1], expect.objectContaining({ draggable: false }));
    expect(mockMap.on).not.toHaveBeenCalledWith("click", expect.any(Function));
  });

  it("starts on a world view without a pin when there is no position", () => {
    render(<LocationMap {...props} editable />);
    expect(L.map).toHaveBeenCalledWith(expect.anything(), expect.objectContaining({ zoom: 2 }));
    expect(L.marker).not.toHaveBeenCalled();
  });

  it("reports clicks in edit mode with the longitude wrapped", () => {
    const onPick = vi.fn();
    render(<LocationMap {...props} editable onPick={onPick} />);
    act(() => handlers.click[0]({ latlng: { lat: 12.5, lng: 190 } }));
    expect(onPick).toHaveBeenCalledWith(12.5, -170);
  });

  it("reports the new position when the pin is dragged", () => {
    const onPick = vi.fn();
    render(<LocationMap {...props} lat={1} lon={2} editable onPick={onPick} />);
    expect(L.marker).toHaveBeenCalledWith([1, 2], expect.objectContaining({ draggable: true, keyboard: true }));
    act(() => markerHandlers.dragend());
    expect(onPick).toHaveBeenCalledWith(10, -170);
  });

  it("moves the pin when the position changes", () => {
    const { rerender } = render(<LocationMap {...props} lat={1} lon={2} editable />);
    rerender(<LocationMap {...props} lat={3} lon={4} editable />);
    expect(mockMarker.setLatLng).toHaveBeenCalledWith([3, 4]);
    rerender(<LocationMap {...props} lat={null} lon={null} editable />);
    expect(mockMarker.remove).toHaveBeenCalled();
  });
});
