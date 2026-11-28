import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { PlacesSettings } from "./PlacesSettings";
import { api, ApiError } from "../../api/client";
import type { Place } from "../../api/types";

vi.mock("../../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: {
      listPlaces: vi.fn(),
      listLocations: vi.fn(),
      createPlace: vi.fn(),
      updatePlace: vi.fn(),
      deletePlace: vi.fn(),
    },
  };
});

function renderPlaces() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <PlacesSettings />
    </QueryClientProvider>,
  );
}

const samplePlace: Place = {
  id: 1,
  name: "Dolomites Basecamp",
  lat: 46.5405,
  lon: 12.1357,
  radiusM: 1000,
  createdByUserId: 1,
  createdAt: 1000,
  updatedAt: 1000,
};

describe("PlacesSettings", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.listLocations).mockResolvedValue({
      countries: [],
      cities: [],
      places: [{ id: 1, name: "Dolomites Basecamp", count: 4 }],
    });
  });

  it("lists places with coordinates, radius, and asset count", async () => {
    vi.mocked(api.listPlaces).mockResolvedValue({ places: [samplePlace] });
    renderPlaces();

    expect(await screen.findByText("Dolomites Basecamp")).toBeInTheDocument();
    expect(screen.getByText("4 assets")).toBeInTheDocument();
    expect(screen.getByText("46.5405, 12.1357 · 1000 m")).toBeInTheDocument();
  });

  it("validates radius and creates a place", async () => {
    vi.mocked(api.listPlaces).mockResolvedValue({ places: [] });
    vi.mocked(api.createPlace).mockResolvedValue(samplePlace);
    renderPlaces();

    await screen.findByText("No named places yet.");
    await userEvent.click(screen.getByRole("button", { name: "Add place" }));

    await userEvent.type(screen.getByLabelText("Name"), "Studio");
    await userEvent.type(screen.getByLabelText("Latitude"), "52.52");
    await userEvent.type(screen.getByLabelText("Longitude"), "13.405");
    await userEvent.clear(screen.getByLabelText("Radius (m)"));
    await userEvent.type(screen.getByLabelText("Radius (m)"), "5");
    await userEvent.click(screen.getByRole("button", { name: "Create place" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Radius must be between 10 and 50000 metres.");
    expect(api.createPlace).not.toHaveBeenCalled();

    await userEvent.clear(screen.getByLabelText("Radius (m)"));
    await userEvent.type(screen.getByLabelText("Radius (m)"), "250");
    await userEvent.click(screen.getByRole("button", { name: "Create place" }));

    await waitFor(() =>
      expect(api.createPlace).toHaveBeenCalledWith({
        name: "Studio",
        lat: 52.52,
        lon: 13.405,
        radiusM: 250,
      }),
    );
  });

  it("surfaces server 409 error on duplicate place name", async () => {
    vi.mocked(api.listPlaces).mockResolvedValue({ places: [] });
    vi.mocked(api.createPlace).mockRejectedValue(new ApiError(409, "place name already exists"));
    renderPlaces();

    await screen.findByText("No named places yet.");
    await userEvent.click(screen.getByRole("button", { name: "Add place" }));
    await userEvent.type(screen.getByLabelText("Name"), "Dolomites Basecamp");
    await userEvent.type(screen.getByLabelText("Latitude"), "46.5405");
    await userEvent.type(screen.getByLabelText("Longitude"), "12.1357");
    await userEvent.click(screen.getByRole("button", { name: "Create place" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("place name already exists");
  });

  it("edits a place", async () => {
    vi.mocked(api.listPlaces).mockResolvedValue({ places: [samplePlace] });
    vi.mocked(api.updatePlace).mockResolvedValue({ ...samplePlace, radiusM: 2000 });
    renderPlaces();

    await screen.findByText("Dolomites Basecamp");
    await userEvent.click(screen.getByRole("button", { name: "Edit" }));

    const radiusInput = screen.getByLabelText("Radius (m)");
    await userEvent.clear(radiusInput);
    await userEvent.type(radiusInput, "2000");
    await userEvent.click(screen.getByRole("button", { name: "Save place" }));

    await waitFor(() =>
      expect(api.updatePlace).toHaveBeenCalledWith(1, {
        name: "Dolomites Basecamp",
        lat: 46.5405,
        lon: 12.1357,
        radiusM: 2000,
      }),
    );
  });

  it("deletes a place after ConfirmDialog confirmation", async () => {
    vi.mocked(api.listPlaces).mockResolvedValue({ places: [samplePlace] });
    vi.mocked(api.deletePlace).mockResolvedValue({ ok: true });
    renderPlaces();

    await screen.findByText("Dolomites Basecamp");
    await userEvent.click(screen.getByRole("button", { name: "Delete" }));

    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.deletePlace).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(dialog.querySelector("button.bg-red-600")!);

    await waitFor(() => expect(api.deletePlace).toHaveBeenCalledWith(1));
  });

  it("renders an em dash instead of 0 assets when location facets fail to load", async () => {
    vi.mocked(api.listPlaces).mockResolvedValue({ places: [samplePlace] });
    vi.mocked(api.listLocations).mockRejectedValue(new Error("facets unavailable"));
    renderPlaces();

    await screen.findByText("Dolomites Basecamp");
    await waitFor(() => expect(screen.getByText("—")).toBeInTheDocument());
    expect(screen.queryByText(/0 assets/)).not.toBeInTheDocument();
  });
});
