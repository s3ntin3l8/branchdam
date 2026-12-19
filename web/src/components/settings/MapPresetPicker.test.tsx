import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MapPresetPicker } from "./MapPresetPicker";

const OSM = "https://tile.openstreetmap.org/{z}/{x}/{y}.png";
const POSITRON = "https://{s}.basemaps.cartocdn.com/light_all/{z}/{x}/{y}.png";

describe("MapPresetPicker", () => {
  it("shows the matching preset with its attribution and usage terms", () => {
    render(<MapPresetPicker tileUrl={POSITRON} saving={false} onSelect={vi.fn()} />);
    expect(screen.getByRole("combobox", { name: "Map style" })).toHaveValue("carto-positron");
    expect(screen.getByTestId("map-preset-attribution")).toHaveTextContent("© OpenStreetMap contributors © CARTO");
    expect(screen.getByText(/non-commercial use/i)).toBeInTheDocument();
  });

  it("reads an unknown URL as Custom", () => {
    render(<MapPresetPicker tileUrl="https://tiles.example.com/{z}/{x}/{y}.png" saving={false} onSelect={vi.fn()} />);
    expect(screen.getByRole("combobox", { name: "Map style" })).toHaveValue("custom");
    expect(screen.queryByTestId("map-preset-attribution")).not.toBeInTheDocument();
  });

  it("saves the chosen preset's URL and attribution, then reports Saved", async () => {
    const onSelect = vi.fn((_preset, cb) => cb.onSuccess());
    render(<MapPresetPicker tileUrl={OSM} saving={false} onSelect={onSelect} />);
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Map style" }), "carto-dark-matter");
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(onSelect.mock.calls[0][0]).toMatchObject({
      url: "https://{s}.basemaps.cartocdn.com/dark_all/{z}/{x}/{y}.png",
      attribution: "© OpenStreetMap contributors © CARTO",
    });
    expect(await screen.findByRole("status")).toHaveTextContent("Saved");
  });

  it("shows the server's message when saving a preset fails", async () => {
    const onSelect = vi.fn((_preset, cb) => cb.onError("host not allowed"));
    render(<MapPresetPicker tileUrl={OSM} saving={false} onSelect={onSelect} />);
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Map style" }), "opentopomap");
    expect(await screen.findByRole("alert")).toHaveTextContent("host not allowed");
  });

  it("choosing Custom saves nothing", async () => {
    const onSelect = vi.fn();
    render(<MapPresetPicker tileUrl={OSM} saving={false} onSelect={onSelect} />);
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Map style" }), "custom");
    expect(onSelect).not.toHaveBeenCalled();
    expect(screen.getByRole("combobox", { name: "Map style" })).toHaveValue("custom");
  });

  it("reads a preset URL saved after choosing Custom as that preset", async () => {
    const { rerender } = render(<MapPresetPicker tileUrl={OSM} saving={false} onSelect={vi.fn()} />);
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Map style" }), "custom");
    expect(screen.getByRole("combobox", { name: "Map style" })).toHaveValue("custom");
    rerender(<MapPresetPicker tileUrl={POSITRON} saving={false} onSelect={vi.fn()} />);
    expect(screen.getByRole("combobox", { name: "Map style" })).toHaveValue("carto-positron");
    expect(screen.getByTestId("map-preset-attribution")).toBeInTheDocument();
  });
});
