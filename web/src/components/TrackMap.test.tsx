import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import L from "leaflet";
import TrackMap from "./TrackMap";
import type { AssetTrackGeoJSON } from "../api/types";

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

function emitMapEvent(event: string, payload: unknown) {
  act(() => {
    for (const cb of mapHandlers[event] ?? []) {
      cb(payload);
    }
  });
}

const trackWithYaw: AssetTrackGeoJSON = {
  type: "FeatureCollection",
  bbox: [12.1, 46.5, 12.2, 46.6],
  features: [
    {
      type: "Feature",
      geometry: {
        type: "LineString",
        coordinates: [
          [12.1, 46.5, 10],
          [12.15, 46.55, 20],
          [12.2, 46.6, 30],
        ],
      },
      properties: {
        nodeId: 1,
        pointCount: 3,
        distanceM: 100,
        points: [
          { tMs: 0, lat: 46.5, lon: 12.1, altRel: 10, altAbs: 110, yaw: 45, gimbalPitch: -15 },
          { tMs: 3000, lat: 46.55, lon: 12.15, altRel: 20, yaw: 90 },
          { tMs: 6000, lat: 46.6, lon: 12.2, altRel: 30, altAbs: 130, yaw: 135, gimbalPitch: -30 },
        ],
      },
    },
  ],
};

const trackWithoutYaw: AssetTrackGeoJSON = {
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
        nodeId: 2,
        pointCount: 2,
        distanceM: 100,
        points: [
          { tMs: 0, lat: 46.5, lon: 12.1, altRel: 12 },
          { tMs: 6000, lat: 46.6, lon: 12.2 },
        ],
      },
    },
  ],
};

describe("TrackMap", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    for (const key of Object.keys(mapHandlers)) {
      delete mapHandlers[key];
    }
  });

  it("draws heading arrows only when yaw is present, with decorative attributes", () => {
    const { rerender } = render(
      <TrackMap
        tileUrl="https://tiles.example.com/{z}/{x}/{y}.png"
        track={trackWithoutYaw}
        label="Flight path map"
        className="h-48"
      />,
    );

    expect(L.marker).not.toHaveBeenCalled();

    rerender(
      <TrackMap
        tileUrl="https://tiles.example.com/{z}/{x}/{y}.png"
        track={trackWithYaw}
        label="Flight path map"
        className="h-48"
      />,
    );

    // 0ms and 6000ms are >= 5s apart and >= 24px apart; 3000ms is skipped.
    expect(L.marker).toHaveBeenCalledTimes(2);
    expect(L.marker).toHaveBeenCalledWith(
      [46.5, 12.1],
      expect.objectContaining({ interactive: false, keyboard: false, alt: "" }),
    );
    expect(L.marker).toHaveBeenCalledWith(
      [46.6, 12.2],
      expect.objectContaining({ interactive: false, keyboard: false, alt: "" }),
    );
    expect(L.divIcon).toHaveBeenCalledWith(
      expect.objectContaining({
        html: expect.stringContaining('aria-hidden="true"'),
      }),
    );
  });

  it("shows only present fields in hover details and omits missing ones", () => {
    render(
      <TrackMap
        tileUrl="https://tiles.example.com/{z}/{x}/{y}.png"
        track={trackWithYaw}
        label="Flight path map"
        className="h-48"
      />,
    );

    // Hover near the second point (which has altRel and yaw, but no altAbs or gimbalPitch).
    emitMapEvent("mousemove", { latlng: { lat: 46.55, lng: 12.15 } });

    const details = screen.getByTestId("track-point-details");
    expect(details).toHaveTextContent("0:03");
    expect(details).toHaveTextContent("Above takeoff");
    expect(details).toHaveTextContent("20.0 m");
    expect(details).toHaveTextContent("Heading");
    expect(details).toHaveTextContent("90°");
    expect(details).not.toHaveTextContent("Altitude");
    expect(details).not.toHaveTextContent("Gimbal pitch");
    expect(details).not.toHaveTextContent("—");

    // Hover near the first point (which has all fields).
    emitMapEvent("mousemove", { latlng: { lat: 46.5, lng: 12.1 } });
    expect(details).toHaveTextContent("0:00");
    expect(details).toHaveTextContent("110.0 m");
    expect(details).toHaveTextContent("-15.0°");
  });

  it("calls onSeek when clicking the track or clicking Play from here", async () => {
    const user = userEvent.setup();
    const onSeek = vi.fn();

    render(
      <TrackMap
        tileUrl="https://tiles.example.com/{z}/{x}/{y}.png"
        track={trackWithYaw}
        label="Flight path map"
        className="h-48"
        onSeek={onSeek}
      />,
    );

    // Click near the third point (6000 ms).
    emitMapEvent("click", { latlng: { lat: 46.6, lng: 12.2 } });
    expect(onSeek).toHaveBeenCalledWith(6000);

    // Focus the track group via keyboard, step to the second point, and click "Play from here".
    const trackGroup = screen.getByRole("group", { name: "Flight track points" });
    expect(trackGroup).not.toHaveAttribute("aria-describedby");
    act(() => {
      trackGroup.focus();
    });
    const details = screen.getByTestId("track-point-details");
    expect(details).toHaveAttribute("aria-live", "polite");
    expect(trackGroup).toHaveAttribute("aria-describedby", details.id);
    await user.keyboard("{ArrowRight}");
    expect(details).toHaveTextContent("0:03");
    const playBtn = screen.getByRole("button", { name: "Play from here" });
    await user.click(playBtn);
    expect(onSeek).toHaveBeenCalledWith(3000);
  });

  it("keeps the readout open when the pointer leaves the path, so Play from here can be clicked", async () => {
    const user = userEvent.setup();
    const onSeek = vi.fn();
    render(
      <TrackMap
        tileUrl="https://tiles.example.com/{z}/{x}/{y}.png"
        track={trackWithYaw}
        label="Flight path map"
        className="h-48"
        onSeek={onSeek}
      />,
    );

    emitMapEvent("mousemove", { latlng: { lat: 46.55, lng: 12.15 } });
    const details = screen.getByTestId("track-point-details");
    expect(details).toHaveTextContent("0:03");
    expect(details).toHaveTextContent("Click the path to play from any point");

    // Far beyond HOVER_MAX_PX from every point.
    emitMapEvent("mousemove", { latlng: { lat: 47.5, lng: 13.5 } });
    expect(screen.getByTestId("track-point-details")).toHaveTextContent("0:03");

    await user.click(screen.getByRole("button", { name: "Play from here" }));
    expect(onSeek).toHaveBeenCalledWith(3000);
  });

  it("omits the hint without onSeek, and hides the readout on mouseleave and Escape", async () => {
    const user = userEvent.setup();
    const { container, rerender } = render(
      <TrackMap
        tileUrl="https://tiles.example.com/{z}/{x}/{y}.png"
        track={trackWithYaw}
        label="Flight path map"
        className="h-48"
      />,
    );
    emitMapEvent("mousemove", { latlng: { lat: 46.55, lng: 12.15 } });
    expect(screen.getByTestId("track-point-details")).not.toHaveTextContent("Click the path");

    fireEvent.mouseLeave(container.firstChild as Element);
    expect(screen.queryByTestId("track-point-details")).toBeNull();

    rerender(
      <TrackMap
        tileUrl="https://tiles.example.com/{z}/{x}/{y}.png"
        track={trackWithYaw}
        label="Flight path map"
        className="h-48"
        onSeek={vi.fn()}
      />,
    );
    emitMapEvent("mousemove", { latlng: { lat: 46.55, lng: 12.15 } });
    expect(screen.getByTestId("track-point-details")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Play from here" }));
    await user.keyboard("{Escape}");
    expect(screen.queryByTestId("track-point-details")).toBeNull();
  });

  it("hides the readout on Escape while the pointer only hovers the path (focus on body)", () => {
    render(
      <TrackMap
        tileUrl="https://tiles.example.com/{z}/{x}/{y}.png"
        track={trackWithYaw}
        label="Flight path map"
        className="h-48"
        onSeek={vi.fn()}
      />,
    );
    emitMapEvent("mousemove", { latlng: { lat: 46.55, lng: 12.15 } });
    expect(screen.getByTestId("track-point-details")).toBeInTheDocument();
    fireEvent.keyDown(document.body, { key: "Escape" });
    expect(screen.queryByTestId("track-point-details")).toBeNull();
  });

  it("renders no position marker when currentTimeMs is omitted", () => {
    render(
      <TrackMap
        tileUrl="https://tiles.example.com/{z}/{x}/{y}.png"
        track={trackWithoutYaw}
        label="Map"
        className="h-48"
      />,
    );

    // Only start and end endpoints (2 circleMarkers), no playback dot.
    expect(L.circleMarker).toHaveBeenCalledTimes(2);
    expect(L.marker).not.toHaveBeenCalled();
  });
});
