import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetLocationPanel from "./AssetLocationPanel";
import { api } from "../api/client";
import L from "leaflet";
import type { AssetLocation, AssetTrackGeoJSON } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn(),
    getAssetTrack: vi.fn(),
    getAssetLocation: vi.fn(),
    putAssetLocation: vi.fn(),
    deleteAssetLocation: vi.fn(),
  },
}));

vi.mock("leaflet", () => {
  const map = { fitBounds: vi.fn(), invalidateSize: vi.fn(), remove: vi.fn() };
  const layer = { addTo: vi.fn(() => layer), remove: vi.fn() };
  return {
    default: {
      map: vi.fn(() => map),
      tileLayer: vi.fn(() => layer),
      layerGroup: vi.fn(() => layer),
      polyline: vi.fn(() => layer),
      circleMarker: vi.fn(() => layer),
    },
  };
});

const flightTrack: AssetTrackGeoJSON = {
  type: "FeatureCollection",
  bbox: [12.13, 46.54, 12.14, 46.55],
  features: [{
    type: "Feature",
    geometry: {
      type: "LineString",
      coordinates: [[12.13, 46.54, 18], [12.14, 46.55, 42]],
    },
    properties: {
      nodeId: 7,
      pointCount: 2,
      distanceM: 1350,
      maxAltRel: 42,
      maxAltAbs: 69,
      points: [
        { tMs: 0, lat: 46.54, lon: 12.13, altRel: 18 },
        { tMs: 1000, lat: 46.55, lon: 12.14, altRel: 42 },
      ],
    },
  }],
};

function renderPanel(assetId = 7) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return {
    queryClient,
    ...render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <AssetLocationPanel assetId={assetId} />
        </MemoryRouter>
      </QueryClientProvider>,
    ),
  };
}

function makeLocation(overrides: Partial<AssetLocation> = {}): AssetLocation {
  return {
    lat: 46.54051,
    lon: 12.13572,
    source: "exif",
    countryCode: "IT",
    country: "Italy",
    admin1: "Veneto",
    city: "Cortina d'Ampezzo",
    updatedAt: 1000,
    places: [{ id: 1, name: "Dolomites Basecamp" }],
    ...overrides,
  };
}

describe("AssetLocationPanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.getAssetTrack).mockResolvedValue({ type: "FeatureCollection", features: [] });
  });

  it("renders a static flight path with endpoints and a summary", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation({ source: "dji_srt" }) });
    vi.mocked(api.getAssetTrack).mockResolvedValue(flightTrack);
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.0.0",
      map: {
        enabled: true,
        tileUrl: "https://tiles.example.com/{z}/{x}/{y}.png",
        attribution: "© Custom Tiles",
      },
    });

    renderPanel();

    const map = await screen.findByRole("region", { name: "Flight path map" });
    expect(L.map).toHaveBeenCalledWith(
      map,
      expect.objectContaining({ dragging: false, scrollWheelZoom: false, keyboard: false, zoomControl: false }),
    );
    expect(L.polyline).toHaveBeenCalledWith([[46.54, 12.13], [46.55, 12.14]], expect.any(Object));
    expect(L.circleMarker).toHaveBeenCalledWith([46.54, 12.13], expect.any(Object));
    expect(L.circleMarker).toHaveBeenCalledWith([46.55, 12.14], expect.any(Object));
    expect(screen.getByText("Flight distance 1350 m")).toBeInTheDocument();
    expect(screen.getByText("Max altitude 42.0 m above takeoff")).toBeInTheDocument();
  });

  it("keeps the existing panel when there is no track", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation() });

    const { queryClient } = renderPanel();

    expect(await screen.findByText("46.5405, 12.1357")).toBeInTheDocument();
    await waitFor(() => expect(queryClient.getQueryState(["asset-track", 7])?.status).toBe("success"));
    expect(screen.getByText("From EXIF")).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Flight path map" })).not.toBeInTheDocument();
    expect(screen.queryByText(/Flight distance/)).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(api.config).not.toHaveBeenCalled();
  });

  it("skips the track request when the location endpoint cannot read the asset", async () => {
    vi.mocked(api.getAssetLocation).mockRejectedValue(new Error("Asset not found"));

    renderPanel();

    expect(await screen.findByText("Failed to load location.")).toBeInTheDocument();
    expect(api.getAssetTrack).not.toHaveBeenCalled();
  });

  it("shows only the flight summary when the tile URL is missing", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation() });
    vi.mocked(api.getAssetTrack).mockResolvedValue(flightTrack);
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.0.0",
      map: { enabled: true, tileUrl: "", attribution: "" },
    });

    const { queryClient } = renderPanel();

    expect(await screen.findByText("Flight distance 1350 m")).toBeInTheDocument();
    await waitFor(() => expect(queryClient.getQueryState(["config"])?.status).toBe("success"));
    expect(screen.getByText("Max altitude 42.0 m above takeoff")).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Flight path map" })).not.toBeInTheDocument();
    expect(L.map).not.toHaveBeenCalled();
  });

  it("renders 'No location.' when location is null", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: null });
    renderPanel();
    expect(await screen.findByText("No location.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Clear manual location" })).not.toBeInTheDocument();
  });

  it("shows a city-state's name once", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({
      location: makeLocation({
        source: "dji_srt",
        city: "Hong Kong",
        country: "Hong Kong",
        admin1: "",
        places: [{ id: 2, name: "hong kong" }],
      }),
    });
    renderPanel();
    await screen.findByText("From DJI flight log");
    expect(screen.getAllByRole("link", { name: /hong kong/i })).toHaveLength(1);
  });

  it.each([
    { source: "exif" as const, expected: "From EXIF" },
    { source: "dji_srt" as const, expected: "From DJI flight log" },
    { source: "user" as const, expected: "Set manually" },
  ])("renders source label for $source", async ({ source, expected }) => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation({ source }) });
    renderPanel();
    expect(await screen.findByText(expected)).toBeInTheDocument();
    expect(screen.getByText("46.5405, 12.1357")).toBeInTheDocument();
    expect(screen.getByText("Veneto")).toBeInTheDocument();

    expect(screen.getByRole("link", { name: "Cortina d'Ampezzo" })).toHaveAttribute(
      "href",
      "/assets?location=Cortina%20d'Ampezzo",
    );
    expect(screen.getByRole("link", { name: "Italy" })).toHaveAttribute("href", "/assets?location=Italy");
    expect(screen.getByRole("link", { name: "Dolomites Basecamp" })).toHaveAttribute(
      "href",
      "/assets?location=Dolomites%20Basecamp",
    );
  });

  it("renders 'Inherited from' link when source is lineage", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({
      location: makeLocation({ source: "lineage", sourceNodeId: 99 }),
    });
    renderPanel();
    expect(await screen.findByText(/Inherited from/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "asset #99" })).toHaveAttribute("href", "/assets/99");
  });

  it("validates out-of-range coordinates and submits valid coordinates", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: null });
    vi.mocked(api.putAssetLocation).mockResolvedValue({
      location: makeLocation({ lat: 48.8566, lon: 2.3522, source: "user" }),
    });

    renderPanel(7);
    await screen.findByText("No location.");

    await userEvent.click(screen.getByRole("button", { name: "Set location" }));
    await userEvent.type(screen.getByLabelText("Latitude"), "95");
    await userEvent.type(screen.getByLabelText("Longitude"), "10");
    await userEvent.click(screen.getByRole("button", { name: "Save location" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Latitude must be between -90 and 90.");
    expect(api.putAssetLocation).not.toHaveBeenCalled();

    await userEvent.clear(screen.getByLabelText("Latitude"));
    await userEvent.type(screen.getByLabelText("Latitude"), "48.8566");
    await userEvent.clear(screen.getByLabelText("Longitude"));
    await userEvent.type(screen.getByLabelText("Longitude"), "200");
    await userEvent.click(screen.getByRole("button", { name: "Save location" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Longitude must be between -180 and 180.");
    expect(api.putAssetLocation).not.toHaveBeenCalled();

    await userEvent.clear(screen.getByLabelText("Longitude"));
    await userEvent.type(screen.getByLabelText("Longitude"), "2.3522");
    await userEvent.click(screen.getByRole("button", { name: "Save location" }));

    await waitFor(() => expect(api.putAssetLocation).toHaveBeenCalledWith(7, 48.8566, 2.3522));
  });

  it("shows Clear manual location only when source is user and calls deleteAssetLocation", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation({ source: "user" }) });
    vi.mocked(api.deleteAssetLocation).mockResolvedValue({ ok: true });

    renderPanel(7);
    const clearBtn = await screen.findByRole("button", { name: "Clear manual location" });
    await userEvent.click(clearBtn);

    await waitFor(() => expect(api.deleteAssetLocation).toHaveBeenCalledWith(7));
  });
});
