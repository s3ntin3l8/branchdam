import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetLocationPanel from "./AssetLocationPanel";
import { api } from "../api/client";
import type { AssetLocation } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    getAssetLocation: vi.fn(),
    putAssetLocation: vi.fn(),
    deleteAssetLocation: vi.fn(),
  },
}));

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
