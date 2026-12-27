import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetLocationPanel from "./AssetLocationPanel";
import { api } from "../api/client";
import L from "leaflet";
import { ThemeProvider } from "./theme/ThemeProvider";
import type { AssetLocation, AssetTrackGeoJSON, LocationSuggestion } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn(),
    getAssetTrack: vi.fn(),
    getAssetLocation: vi.fn(),
    putAssetLocation: vi.fn(),
    deleteAssetLocation: vi.fn(),
    getAssetLocationSuggestion: vi.fn(),
    confirmLocationSuggestion: vi.fn(),
    rejectLocationSuggestion: vi.fn(),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
  },
}));

vi.mock("./LocationMap", () => ({
  default: (props: {
    lat?: number | null;
    lon?: number | null;
    editable?: boolean;
    label: string;
    tileUrl?: string;
    className?: string;
    onPick?: (lat: number, lon: number) => void;
  }) => (
    <div role="region" aria-label={props.label} data-lat={props.lat ?? ""} data-lon={props.lon ?? ""} data-tile-url={props.tileUrl ?? ""} data-class={props.className ?? ""}>
      {props.editable && (
        <button type="button" onClick={() => props.onPick?.(48.8566, 2.3522)}>
          pick
        </button>
      )}
    </div>
  ),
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
        <ThemeProvider>
          <MemoryRouter>
            <AssetLocationPanel assetId={assetId} />
          </MemoryRouter>
        </ThemeProvider>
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
    estimated: false,
    places: [{ id: 1, name: "Dolomites Basecamp" }],
    ...overrides,
  };
}

describe("AssetLocationPanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.getAssetTrack).mockResolvedValue({ type: "FeatureCollection", features: [] });
    vi.mocked(api.getAssetLocationSuggestion).mockResolvedValue(null);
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
    expect(screen.getByText("GPS from EXIF")).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Flight path map" })).not.toBeInTheDocument();
    expect(screen.queryByText(/Flight distance/)).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  const mapConfig = {
    version: "v1.0.0",
    map: { enabled: true, tileUrl: "https://tiles.example.com/{z}/{x}/{y}.png", attribution: "© Tiles" },
  };

  it.each([
    ["dark", "https://tiles.example.com/dark/{z}/{x}/{y}.png"],
    ["light", "https://tiles.example.com/{z}/{x}/{y}.png"],
  ])("gives the location map the %s theme's tile URL when tileUrlDark is set", async (theme, expected) => {
    window.localStorage.setItem("branchdam.theme", JSON.stringify(theme));
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation() });
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.0.0",
      map: { ...mapConfig.map, tileUrlDark: "https://tiles.example.com/dark/{z}/{x}/{y}.png" },
    });
    renderPanel();
    const map = await screen.findByRole("region", { name: "Location map" });
    expect(map).toHaveAttribute("data-tile-url", expected);
    window.localStorage.removeItem("branchdam.theme");
  });

  it("shows the location map with the pin when there is no track", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation() });
    vi.mocked(api.config).mockResolvedValue(mapConfig);
    renderPanel();
    const map = await screen.findByRole("region", { name: "Location map" });
    expect(map).toHaveAttribute("data-lat", "46.54051");
    expect(map).toHaveAttribute("data-lon", "12.13572");
    expect(map.getAttribute("data-class")).toContain("h-48");
  });

  it("gives the location form's map the taller pick size", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation() });
    vi.mocked(api.config).mockResolvedValue(mapConfig);
    renderPanel(7);
    await screen.findByRole("region", { name: "Location map" });
    await userEvent.click(screen.getByRole("button", { name: "Set location" }));
    const pickMap = await screen.findByRole("region", { name: "Pick location map" });
    const cls = pickMap.getAttribute("data-class") ?? "";
    expect(cls).toContain("h-72");
    expect(cls).toContain("sm:h-96");
    expect(cls).toContain("max-h-[60vh]");
    expect(cls).not.toContain("h-48");
  });

  it("shows only the flight map when there is a track", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation({ source: "dji_srt" }) });
    vi.mocked(api.getAssetTrack).mockResolvedValue(flightTrack);
    vi.mocked(api.config).mockResolvedValue(mapConfig);
    renderPanel();
    await screen.findByRole("region", { name: "Flight path map" });
    expect(screen.queryByRole("region", { name: "Location map" })).not.toBeInTheDocument();
  });

  it("fills the coordinate fields from a map pick and saves them", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation() });
    vi.mocked(api.config).mockResolvedValue(mapConfig);
    vi.mocked(api.putAssetLocation).mockResolvedValue({ location: makeLocation({ source: "user" }) });
    renderPanel(7);
    await screen.findByRole("region", { name: "Location map" });

    await userEvent.click(screen.getByRole("button", { name: "Set location" }));
    const pickMap = await screen.findByRole("region", { name: "Pick location map" });
    expect(pickMap).toHaveAttribute("data-lat", "46.54051");
    await userEvent.click(screen.getByRole("button", { name: "pick" }));

    expect(screen.getByLabelText("Latitude")).toHaveValue(48.8566);
    expect(screen.getByLabelText("Longitude")).toHaveValue(2.3522);
    await userEvent.click(screen.getByRole("button", { name: "Save location" }));
    await waitFor(() => expect(api.putAssetLocation).toHaveBeenCalledWith(7, 48.8566, 2.3522));
  });

  it("discards a picked pin on Cancel", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation() });
    vi.mocked(api.config).mockResolvedValue(mapConfig);
    renderPanel(7);
    await screen.findByRole("region", { name: "Location map" });
    await userEvent.click(screen.getByRole("button", { name: "Set location" }));
    await userEvent.click(await screen.findByRole("button", { name: "pick" }));
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(api.putAssetLocation).not.toHaveBeenCalled();
    expect(await screen.findByRole("region", { name: "Location map" })).toHaveAttribute("data-lat", "46.54051");
  });

  it("offers a collapsed map for an unlocated asset that starts an edit on click", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: null });
    vi.mocked(api.config).mockResolvedValue(mapConfig);
    renderPanel(7);
    await screen.findByText("No location.");
    expect(screen.queryByRole("region", { name: "Location map" })).not.toBeInTheDocument();
    await userEvent.click(await screen.findByRole("button", { name: "Show map" }));
    expect(screen.getByText("Click the map to set a location")).toBeInTheDocument();
    const previewCls = screen.getByRole("region", { name: "Location map" }).getAttribute("data-class") ?? "";
    expect(previewCls).toContain("h-56");
    expect(previewCls).toContain("sm:h-72");
    expect(previewCls).not.toContain("h-32");
    await userEvent.click(screen.getByRole("button", { name: "pick" }));
    expect(screen.getByLabelText("Latitude")).toHaveValue(48.8566);
  });

  it("keeps the numeric form without a map when the map is disabled", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation() });
    vi.mocked(api.config).mockResolvedValue({ version: "v1.0.0", map: { enabled: false, tileUrl: "", attribution: "" } });
    const { queryClient } = renderPanel(7);
    await screen.findByText("46.5405, 12.1357");
    await waitFor(() => expect(queryClient.getQueryState(["config"])?.status).toBe("success"));
    await userEvent.click(screen.getByRole("button", { name: "Set location" }));
    expect(screen.getByLabelText("Latitude")).toBeInTheDocument();
    expect(screen.queryByRole("region")).not.toBeInTheDocument();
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

  it("shows the altitude above sea level and above take-off", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({
      location: makeLocation({ altitudeM: 2312.4, relativeAltitudeM: 85.2 }),
    });
    renderPanel();
    const line = await screen.findByTestId("asset-altitude");
    expect(line).toHaveTextContent(`Altitude ${(2312).toLocaleString()} m \u00b7 85 m above take-off`);
  });

  it("shows only the altitude when there is no take-off height", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation({ altitudeM: -12 }) });
    renderPanel();
    expect(await screen.findByTestId("asset-altitude")).toHaveTextContent("Altitude \u221212 m");
    expect(screen.queryByText(/above take-off/)).not.toBeInTheDocument();
  });

  it("shows no altitude line when none is stored", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation() });
    renderPanel();
    await screen.findByText("GPS from EXIF");
    expect(screen.queryByTestId("asset-altitude")).not.toBeInTheDocument();
    expect(screen.queryByText(/Altitude/)).not.toBeInTheDocument();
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
    await screen.findByText("GPS from DJI flight log");
    expect(screen.getAllByRole("link", { name: /hong kong/i })).toHaveLength(1);
  });

  it.each([
    { source: "exif" as const, expected: "GPS from EXIF" },
    { source: "dji_srt" as const, expected: "GPS from DJI flight log" },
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

  it("marks an estimated location and links the clips it lies between", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({
      location: makeLocation({ source: "user", estimated: true, estimatedFromNodeIds: [11, 12] }),
    });
    renderPanel();
    expect(await screen.findByText("Estimated")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "asset #11" })).toHaveAttribute("href", "/assets/11");
    expect(screen.getByRole("link", { name: "asset #12" })).toHaveAttribute("href", "/assets/12");
    expect(screen.queryByText("Set manually")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Clear estimated location" })).toBeInTheDocument();
  });

  it("names the single clip an estimate was taken from", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({
      location: makeLocation({ source: "user", estimated: true, estimatedFromNodeIds: [11] }),
    });
    renderPanel();
    expect(await screen.findByText(/Same place as/)).toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: /^asset #/ })).toHaveLength(1);
  });

  it("marks a location inherited from an estimated one", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({
      location: makeLocation({ source: "lineage", sourceNodeId: 99, estimated: true, estimatedFromNodeIds: [11] }),
    });
    renderPanel();
    expect(await screen.findByText("Estimated")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "asset #99" })).toBeInTheDocument();
  });

  it("does not call a published copy's written GPS a real position", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({
      location: makeLocation({ source: "exif", estimated: true, estimatedFromNodeIds: [11] }),
    });
    renderPanel();
    expect(await screen.findByText("Estimated")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "asset #11" })).toBeInTheDocument();
    expect(screen.queryByText("GPS from EXIF")).not.toBeInTheDocument();
  });

  it("does not mark a real position as estimated", async () => {
    vi.mocked(api.getAssetLocation).mockResolvedValue({ location: makeLocation({ source: "user" }) });
    renderPanel();
    expect(await screen.findByText("Set manually")).toBeInTheDocument();
    expect(screen.queryByText("Estimated")).not.toBeInTheDocument();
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

  describe("pending location suggestion", () => {
    const node = { id: 7, fileName: "camera.mp4", filePath: "/a/camera.mp4", thumbState: "READY" as const };
    const suggestion: LocationSuggestion = {
      id: 42,
      nodeId: 7,
      node,
      lat: 38.7223,
      lon: -9.1393,
      city: "Lisbon",
      country: "Portugal",
      countryCode: "PT",
      basisNodeId: 3,
      basisNode: { ...node, id: 3, fileName: "phone.mov", filePath: "/a/phone.mov" },
      captureDeltaSeconds: 300,
      mode: "nearest",
      state: "NEEDS_REVIEW",
      located: false,
      evidenceJson: "{}",
      createdAt: 1,
    };

    beforeEach(() => {
      vi.mocked(api.getAssetLocation).mockResolvedValue({ location: null });
      vi.mocked(api.getAssetLocationSuggestion).mockResolvedValue(suggestion);
      vi.mocked(api.confirmLocationSuggestion).mockResolvedValue({ ok: true });
      vi.mocked(api.rejectLocationSuggestion).mockResolvedValue({ ok: true });
      vi.mocked(api.config).mockResolvedValue({
        version: "v1.0.0",
        map: { enabled: true, tileUrl: "https://tiles.example.com/{z}/{x}/{y}.png", attribution: "© Custom Tiles" },
      });
    });

    it("shows the suggested pin and where it came from", async () => {
      renderPanel(7);
      const map = await screen.findByRole("region", { name: "Suggested location map" });
      expect(map).toHaveAttribute("data-lat", "38.7223");
      expect(map).toHaveAttribute("data-lon", "-9.1393");
      expect(screen.getByRole("link", { name: "phone.mov" })).toHaveAttribute("href", "/assets/3");
      expect(screen.getByText(/shot 5 min apart/)).toBeInTheDocument();
      expect(screen.queryByText("No location.")).not.toBeInTheDocument();
    });

    it("shows both clips an interpolated suggestion lies between", async () => {
      vi.mocked(api.getAssetLocationSuggestion).mockResolvedValue({
        ...suggestion,
        mode: "interpolated",
        node: { ...node, capturedAtUnix: 1000 },
        basisNode: { ...suggestion.basisNode, capturedAtUnix: 280, captureUtcOffsetMin: 480 },
        basisAfterNode: {
          ...node,
          id: 4,
          fileName: "later.mov",
          filePath: "/a/later.mov",
          capturedAtUnix: 1480,
          captureUtcOffsetMin: -210,
        },
      });
      renderPanel(7);
      expect(await screen.findByText("Estimated between")).toBeInTheDocument();
      expect(screen.getByRole("link", { name: "phone.mov" })).toHaveAttribute("href", "/assets/3");
      expect(screen.getByRole("link", { name: "later.mov" })).toHaveAttribute("href", "/assets/4");
      expect(screen.getByText(/12 min before/)).toBeInTheDocument();
      expect(screen.getByText(/8 min after/)).toBeInTheDocument();
      const before = screen.getByText(/\(UTC\+8\)/);
      const after = screen.getByText(/\(UTC-3:30\)/);
      expect(before).toHaveAttribute("title", "Local time at the place of capture");
      expect(after).toHaveAttribute("title", "Local time at the place of capture");
    });

    it("confirms with no body", async () => {
      const { queryClient } = renderPanel(7);
      const invalidate = vi.spyOn(queryClient, "invalidateQueries");
      await userEvent.click(await screen.findByRole("button", { name: "Confirm" }));
      await waitFor(() => expect(api.confirmLocationSuggestion).toHaveBeenCalledWith(42));
      await waitFor(() => {
        const keys = invalidate.mock.calls.map((c) => (c[0] as { queryKey: string[] }).queryKey[0]);
        expect(keys).toEqual(expect.arrayContaining(["asset-location", "asset-location-suggestion", "audit-queue"]));
      });
    });

    it("rejects", async () => {
      renderPanel(7);
      await userEvent.click(await screen.findByRole("button", { name: "Reject" }));
      await waitFor(() => expect(api.rejectLocationSuggestion).toHaveBeenCalledWith(42));
    });

    it("adjusts the pin and confirms the moved point", async () => {
      renderPanel(7);
      await userEvent.click(await screen.findByRole("button", { name: "Adjust" }));
      await userEvent.click(screen.getByRole("button", { name: "pick" }));
      await userEvent.click(screen.getByRole("button", { name: "Confirm here" }));
      await waitFor(() =>
        expect(api.confirmLocationSuggestion).toHaveBeenCalledWith(42, { lat: 48.8566, lon: 2.3522 }),
      );
    });

    it("cancels an adjustment", async () => {
      renderPanel(7);
      await userEvent.click(await screen.findByRole("button", { name: "Adjust" }));
      await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
      expect(screen.getByRole("button", { name: "Confirm" })).toBeInTheDocument();
      expect(api.confirmLocationSuggestion).not.toHaveBeenCalled();
    });

    it("ignores a stale suggestion for an asset that is located", async () => {
      vi.mocked(api.getAssetLocationSuggestion).mockResolvedValue({ ...suggestion, located: true });
      renderPanel(7);
      expect(await screen.findByText("No location.")).toBeInTheDocument();
      await waitFor(() => expect(api.getAssetLocationSuggestion).toHaveBeenCalled());
      expect(screen.queryByRole("button", { name: "Confirm" })).not.toBeInTheDocument();
    });
  });
});
