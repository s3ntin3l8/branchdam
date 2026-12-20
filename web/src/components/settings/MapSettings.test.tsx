import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { SettingsField } from "../../api/types";
import { MapSettings } from "./MapSettings";

// The preview map is a separate component with its own tests.
vi.mock("../LocationMap", () => ({
  default: (props: { label: string; showTilt?: boolean }) => <div data-testid="map-preview">{props.label}</div>,
}));
vi.mock("../../hooks/queries", () => ({
  useConfig: () => ({ data: { version: "v1", map: { enabled: true, tileUrl: "https://t/{z}/{x}/{y}.png", attribution: "" } } }),
}));
vi.mock("../../hooks/useEffectiveTheme", () => ({ useEffectiveTheme: () => "light" }));
vi.mock("../../hooks/useMapRenderer", () => ({
  useMapRenderer: () => ({ vectorStyleUrl: undefined, vectorTerrainUrl: undefined, vectorThreeD: true }),
}));

const OSM = "https://tile.openstreetmap.org/{z}/{x}/{y}.png";
const LIBERTY = "https://tiles.openfreemap.org/styles/liberty";

function field(key: string, label: string, value: unknown, type = "string"): SettingsField {
  return {
    key,
    type: type as SettingsField["type"],
    label,
    group: "Map",
    value,
    source: "config",
    applyMode: "live",
    secret: false,
    editable: true,
  };
}

function fields(over: Record<string, unknown> = {}): SettingsField[] {
  const v = {
    "map.enabled": true,
    "map.tileUrl": OSM,
    "map.tileUrlDark": "",
    "map.renderer": "raster",
    "map.styleUrl": LIBERTY,
    "map.terrainUrl": "https://dem.example/{z}/{x}/{y}.png",
    "map.threeD": true,
    "map.mapboxToken": "",
    "map.mapboxStyleUrl": "mapbox://styles/mapbox/standard",
    "map.attribution": "© OpenStreetMap contributors",
    ...over,
  };
  return [
    field("map.enabled", "Enable Map View", v["map.enabled"], "bool"),
    field("map.tileUrl", "Tile URL", v["map.tileUrl"]),
    field("map.tileUrlDark", "Dark theme tile URL", v["map.tileUrlDark"]),
    field("map.renderer", "Map renderer", v["map.renderer"]),
    field("map.styleUrl", "Vector style URL", v["map.styleUrl"]),
    field("map.terrainUrl", "Terrain tile URL", v["map.terrainUrl"]),
    field("map.threeD", "3D buildings & terrain", v["map.threeD"], "bool"),
    field("map.mapboxToken", "Mapbox access token", v["map.mapboxToken"]),
    field("map.mapboxStyleUrl", "Mapbox style URL", v["map.mapboxStyleUrl"]),
    field("map.attribution", "Attribution", v["map.attribution"]),
  ];
}

function renderSettings(over: Record<string, unknown> = {}, onSave = vi.fn()) {
  const qc = new QueryClient();
  render(
    <QueryClientProvider client={qc}>
      <MapSettings
        fields={fields(over)}
        saving={false}
        onSave={onSave}
        renderField={(f) => (
          <label key={f.key}>
            {f.label}
            <input defaultValue={String(f.value ?? "")} />
          </label>
        )}
      />
    </QueryClientProvider>,
  );
  return onSave;
}

describe("MapSettings", () => {
  it("selecting MapLibre saves map.renderer vector", async () => {
    const onSave = renderSettings({ "map.styleUrl": LIBERTY });
    await userEvent.click(screen.getByRole("radio", { name: /MapLibre GL/ }));
    expect(onSave).toHaveBeenCalledTimes(1);
    expect(onSave.mock.calls[0][0]).toEqual({ "map.renderer": "vector" });
  });

  it("fills the default style when MapLibre is picked with no style saved", async () => {
    const onSave = renderSettings({ "map.styleUrl": "" });
    await userEvent.click(screen.getByRole("radio", { name: /MapLibre GL/ }));
    expect(onSave.mock.calls[0][0]).toEqual({ "map.renderer": "vector", "map.styleUrl": LIBERTY });
  });

  it("selecting Leaflet saves map.renderer raster", async () => {
    const onSave = renderSettings({ "map.renderer": "vector" });
    await userEvent.click(screen.getByRole("radio", { name: /Leaflet/ }));
    expect(onSave.mock.calls[0][0]).toEqual({ "map.renderer": "raster" });
  });

  it("selecting a Leaflet preset saves the tile URL and attribution in one request", async () => {
    const onSave = renderSettings();
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Map style" }), "carto-dark-matter");
    expect(onSave).toHaveBeenCalledTimes(1);
    expect(onSave.mock.calls[0][0]).toEqual({
      "map.tileUrl": "https://{s}.basemaps.cartocdn.com/dark_all/{z}/{x}/{y}.png",
      "map.attribution": "© OpenStreetMap contributors © CARTO",
    });
  });

  it("selecting a MapLibre style preset saves map.styleUrl", async () => {
    const onSave = renderSettings({ "map.renderer": "vector" });
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Map style" }), "bright");
    expect(onSave.mock.calls[0][0]).toEqual({ "map.styleUrl": "https://tiles.openfreemap.org/styles/bright" });
  });

  it("the 3D switch saves map.threeD", async () => {
    const onSave = renderSettings({ "map.renderer": "vector", "map.threeD": true });
    await userEvent.click(screen.getByRole("switch", { name: "3D buildings & terrain" }));
    expect(onSave.mock.calls[0][0]).toEqual({ "map.threeD": false });
  });

  it("shows no 3D switch for the raster provider", () => {
    renderSettings();
    expect(screen.queryByRole("switch", { name: "3D buildings & terrain" })).not.toBeInTheDocument();
  });

  it("the Enable Map View switch saves map.enabled", async () => {
    const onSave = renderSettings();
    await userEvent.click(screen.getByRole("switch", { name: "Enable Map View" }));
    expect(onSave.mock.calls[0][0]).toEqual({ "map.enabled": false });
  });

  it("keeps Advanced collapsed and lists the raw fields in it", () => {
    renderSettings({ "map.renderer": "vector" });
    const details = screen.getByTestId("map-advanced") as HTMLDetailsElement;
    expect(details.open).toBe(false);
    for (const label of ["Tile URL", "Dark theme tile URL", "Terrain tile URL", "Attribution"]) {
      expect(within(details).getByLabelText(label)).toBeInTheDocument();
    }
    expect(screen.queryByLabelText("Map renderer")).not.toBeInTheDocument();
  });

  it("shows the custom tile fields once, outside Advanced, for a custom Leaflet style", () => {
    renderSettings({ "map.tileUrl": "https://tiles.example.com/{z}/{x}/{y}.png" });
    expect(screen.getAllByLabelText("Tile URL")).toHaveLength(1);
    const details = screen.getByTestId("map-advanced");
    expect(within(details).queryByLabelText("Tile URL")).not.toBeInTheDocument();
    expect(within(details).getByLabelText("Terrain tile URL")).toBeInTheDocument();
  });

  it("shows the custom style URL field for an unknown MapLibre style", () => {
    renderSettings({ "map.renderer": "vector", "map.styleUrl": "https://styles.example.com/s.json" });
    expect(screen.getAllByLabelText("Vector style URL")).toHaveLength(1);
    expect(screen.getByText(/fall back to the raster tiles/i)).toBeInTheDocument();
  });

  it("moves focus between the provider cards with the arrow keys", async () => {
    renderSettings();
    const [leaflet, maplibre, mapbox] = screen.getAllByRole("radio");
    expect(screen.getByRole("radiogroup", { name: "Map provider" })).toBeInTheDocument();
    leaflet!.focus();
    await userEvent.keyboard("{ArrowRight}");
    expect(maplibre).toHaveFocus();
    await userEvent.keyboard("{ArrowRight}");
    expect(mapbox).toHaveFocus();
    await userEvent.keyboard("{ArrowRight}");
    expect(leaflet).toHaveFocus();
    await userEvent.keyboard("{ArrowLeft}");
    expect(mapbox).toHaveFocus();
  });

  it("selecting Mapbox GL saves map.renderer mapbox", async () => {
    const onSave = renderSettings();
    expect(screen.getByRole("radio", { name: /Mapbox GL/ })).toHaveTextContent("Vector tiles, 3D buildings & terrain, needs a token");
    await userEvent.click(screen.getByRole("radio", { name: /Mapbox GL/ }));
    expect(onSave.mock.calls[0][0]).toEqual({ "map.renderer": "mapbox" });
  });

  it("asks for a token while the Mapbox renderer has none, and saves a pasted one", async () => {
    const onSave = renderSettings({ "map.renderer": "mapbox" });
    expect(screen.getByText("Add a Mapbox token to use Mapbox GL")).toBeInTheDocument();
    expect(screen.getByText(/Public token \(pk\.…\) from mapbox\.com/)).toBeInTheDocument();
    expect(screen.getByText(/Mapbox bills per map load/)).toBeInTheDocument();
    const save = screen.getByRole("button", { name: "Save token" });
    expect(save).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Mapbox access token"), "pk.abc");
    await userEvent.click(save);
    expect(onSave.mock.calls[0][0]).toEqual({ "map.mapboxToken": "pk.abc" });
  });

  it("lists the Mapbox style presets with their tags and saves the chosen one", async () => {
    const onSave = renderSettings({ "map.renderer": "mapbox", "map.mapboxToken": "pk.abc" });
    expect(screen.queryByText("Add a Mapbox token to use Mapbox GL")).not.toBeInTheDocument();
    const select = screen.getByRole("combobox", { name: "Map style" });
    expect(within(select).getAllByRole("option").map((o) => o.textContent)).toEqual([
      "Standard (3D)",
      "Streets",
      "Outdoors (Terrain)",
      "Light (Minimal)",
      "Dark (Minimal)",
      "Satellite Streets",
      "Custom",
    ]);
    expect(screen.getByLabelText("Mapbox style URL")).toHaveValue("mapbox://styles/mapbox/standard");
    await userEvent.selectOptions(select, "Light (Minimal)");
    expect(onSave.mock.calls[0][0]).toEqual({ "map.mapboxStyleUrl": "mapbox://styles/mapbox/light-v11" });
  });

  it("selects Custom when a style URL of one's own is typed, and saves it", async () => {
    const onSave = renderSettings({ "map.renderer": "mapbox", "map.mapboxToken": "pk.abc" });
    const url = screen.getByLabelText("Mapbox style URL");
    await userEvent.clear(url);
    await userEvent.type(url, "mapbox://styles/me/abc123");
    expect(screen.getByRole("combobox", { name: "Map style" })).toHaveValue("custom");
    await userEvent.click(screen.getByRole("button", { name: "Save style" }));
    expect(onSave.mock.calls[0][0]).toEqual({ "map.mapboxStyleUrl": "mapbox://styles/me/abc123" });
  });

  it("does not offer to save a style URL that is not a mapbox:// style", async () => {
    renderSettings({ "map.renderer": "mapbox", "map.mapboxToken": "pk.abc" });
    const url = screen.getByLabelText("Mapbox style URL");
    await userEvent.clear(url);
    await userEvent.type(url, "https://example.com/style.json");
    expect(screen.getByRole("button", { name: "Save style" })).toBeDisabled();
  });

  it("shows the server's message when a save fails", async () => {
    const onSave = vi.fn((_set, cb) => cb.onError("host not allowed"));
    renderSettings({}, onSave);
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Map style" }), "opentopomap");
    expect(await screen.findByRole("alert")).toHaveTextContent("host not allowed");
  });

  it("renders the preview map", () => {
    renderSettings();
    expect(screen.getByTestId("map-preview")).toHaveTextContent("Map preview");
  });
});
