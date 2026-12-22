import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import type { Asset } from "../api/types";
import { mockAssetFacets } from "../test/assetFacets";

vi.mock("../api/client", () => ({
  api: {
    me: vi.fn(),
    listUsers: vi.fn(),
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn(),
    listLocations: vi.fn(),
    listTags: vi.fn(),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    deleteAsset: vi.fn(),
    restoreAsset: vi.fn(),
  },
  ApiError: class ApiError extends Error {
    status: number;
    constructor(status: number, message: string) {
      super(message);
      this.status = status;
    }
  },
}));

let observers: { callback: IntersectionObserverCallback; elements: Set<Element> }[] = [];
const RealObserver = globalThis.IntersectionObserver;

class ControlledObserver {
  private entry: { callback: IntersectionObserverCallback; elements: Set<Element> };
  constructor(callback: IntersectionObserverCallback) {
    this.entry = { callback, elements: new Set() };
    observers.push(this.entry);
  }
  observe(el: Element) {
    this.entry.elements.add(el);
  }
  unobserve(el: Element) {
    this.entry.elements.delete(el);
  }
  disconnect() {
    this.entry.elements.clear();
  }
  takeRecords() {
    return [];
  }
}

function setFilterCardVisible(isIntersecting: boolean) {
  act(() => {
    for (const o of observers) {
      for (const target of o.elements) {
        if (target.querySelector("#asset-search")) {
          o.callback([{ isIntersecting, target } as IntersectionObserverEntry], {} as IntersectionObserver);
        }
      }
    }
  });
}

function LocationProbe() {
  const { search } = useLocation();
  return <output data-testid="location-search">{search}</output>;
}

function renderWithLocation(path: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[path]}>
        <AssetListPage />
        <LocationProbe />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function currentParams(): URLSearchParams {
  return new URLSearchParams(screen.getByTestId("location-search").textContent ?? "");
}

function asset(overrides: Partial<Asset>): Asset {
  const fileName = overrides.fileName ?? "photo1.jpg";
  return {
    id: 1,
    nodeUuid: "uuid-1",
    filePath: `/scratch/${fileName}`,
    fileName,
    fileExt: ".jpg",
    sizeBytes: 2048,
    indexingStatus: "INDEXED_FULL",
    graphStatus: "UNLINKED",
    lifecycleState: "ACTIVE",
    storageLocationId: 1,
    thumbState: "READY",
    orphanedCompanion: false,
    ...overrides,
  };
}

describe("AssetListPage sticky filter toolbar", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    observers = [];
    globalThis.IntersectionObserver = ControlledObserver as unknown as typeof IntersectionObserver;

    vi.mocked(api.me).mockResolvedValue({ authenticated: true, kind: "user", isAdmin: false });
    vi.mocked(api.listUsers).mockResolvedValue({ users: [], total: 0 });
    vi.mocked(api.getAssetFacets).mockResolvedValue(
      mockAssetFacets({
        cameraMakes: ["Sony"],
        cameraModels: ["A7IV"],
        cameraMake: [{ value: "Sony", label: "Sony", count: 2 }],
      }),
    );
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listLocations).mockResolvedValue({ countries: [], cities: [], places: [] });
    vi.mocked(api.listTags).mockResolvedValue({ tags: [{ tag: "trip", count: 3 }] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [asset({ id: 1, fileName: "photo1.jpg" }), asset({ id: 2, fileName: "photo2.jpg" })],
      total: 2,
    });
  });

  afterEach(() => {
    globalThis.IntersectionObserver = RealObserver;
  });

  it("appears when the filter card leaves the viewport and updates the URL when its search field is edited", async () => {
    renderWithLocation("/assets");
    await screen.findByText("/scratch/photo1.jpg");

    expect(screen.queryByRole("region", { name: "Filter toolbar" })).not.toBeInTheDocument();

    setFilterCardVisible(false);
    const toolbar = screen.getByRole("region", { name: "Filter toolbar" });
    expect(toolbar).toBeInTheDocument();

    const searchInput = within(toolbar).getByRole("searchbox", { name: "Search" });
    await userEvent.type(searchInput, "sunset{Enter}");

    await waitFor(() => expect(currentParams().get("q")).toBe("sunset"));
    expect((screen.getByLabelText("Search", { selector: "#asset-search" }) as HTMLInputElement).value).toBe("sunset");

    setFilterCardVisible(true);
    expect(screen.queryByRole("region", { name: "Filter toolbar" })).not.toBeInTheDocument();
  });

  it("shares a single [data-sticky-top] container with the bulk selection bar", async () => {
    const { container } = renderWithLocation("/assets");
    await screen.findByText("/scratch/photo1.jpg");

    setFilterCardVisible(false);
    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));

    const stickyElements = container.querySelectorAll("[data-sticky-top]");
    expect(stickyElements).toHaveLength(1);

    const sticky = stickyElements[0] as HTMLElement;
    const toolbar = within(sticky).getByRole("region", { name: "Filter toolbar" });
    const bulkBar = within(sticky).getByRole("region", { name: "Bulk selection actions" });
    expect(sticky.contains(toolbar)).toBe(true);
    expect(sticky.contains(bulkBar)).toBe(true);
    expect(sticky.children).toHaveLength(2);
  });

  it("shows active-filter chips with +N overflow and opens the Filters dropdown", async () => {
    renderWithLocation("/assets?q=sunset&mediaType=photo&location=Lisbon");
    await screen.findByText("/scratch/photo1.jpg");

    setFilterCardVisible(false);
    const toolbar = screen.getByRole("region", { name: "Filter toolbar" });

    const chipGroup = within(toolbar).getByRole("group", { name: "Active filters" });
    expect(within(chipGroup).getAllByRole("button", { name: /^Remove / })).toHaveLength(2);
    const overflowBtn = within(chipGroup).getByRole("button", { name: "1 more active filter" });
    expect(overflowBtn).toHaveTextContent("+1");

    await userEvent.click(overflowBtn);
    const dropdown = within(toolbar).getByRole("region", { name: "Toolbar filters" });
    expect(dropdown).toBeInTheDocument();

    const allChips = within(dropdown).getByRole("group", { name: "All active filters" });
    expect(within(allChips).getAllByRole("button", { name: /^Remove / })).toHaveLength(3);
    await userEvent.click(within(allChips).getByRole("button", { name: "Remove location filter" }));
    await waitFor(() => expect(currentParams().get("location")).toBeNull());

    await userEvent.click(within(dropdown).getByRole("button", { name: "+ Filter" }));
    await userEvent.click(within(dropdown).getByRole("menuitem", { name: "Camera make" }));
    await userEvent.click(await within(dropdown).findByRole("option", { name: /Sony/ }));
    await waitFor(() => expect(currentParams().get("cameraMake")).toBe("Sony"));

    await userEvent.keyboard("{Escape}");
    await userEvent.keyboard("{Escape}");
    expect(within(toolbar).queryByRole("region", { name: "Toolbar filters" })).not.toBeInTheDocument();
  });

  it("renders the full filter row inside the toolbar Filters dropdown", async () => {
    renderWithLocation("/assets");
    await screen.findByText("/scratch/photo1.jpg");

    setFilterCardVisible(false);
    const toolbar = screen.getByRole("region", { name: "Filter toolbar" });
    await userEvent.click(within(toolbar).getByRole("button", { name: /^Filters/ }));

    const dropdown = toolbar.querySelector("#toolbar-filters") as HTMLElement;
    expect(dropdown).not.toBeNull();
    for (const label of ["Place", "Person"]) {
      expect(within(dropdown).getByLabelText(label)).toBeInTheDocument();
    }
    expect(within(dropdown).getByRole("group", { name: "Type" })).toBeInTheDocument();
    await userEvent.click(within(dropdown).getByRole("button", { name: "Any date" }));
    const dateDialog = within(dropdown).getByRole("dialog", { name: "Date filter" });

    fireEvent.change(within(dateDialog).getByLabelText("From"), { target: { value: "2025-01-01" } });
    await waitFor(() => expect(currentParams().get("capturedFrom")).toBe("2025-01-01"));
  });

  it("does not repeat any id while the toolbar filter dropdown is open", async () => {
    const { container } = renderWithLocation("/assets");
    await screen.findByText("/scratch/photo1.jpg");

    setFilterCardVisible(false);
    const toolbar = screen.getByRole("region", { name: "Filter toolbar" });
    await userEvent.click(within(toolbar).getByRole("button", { name: /^Filters/ }));
    expect(toolbar.querySelector("#toolbar-filters")).not.toBeNull();
    const dropdown = toolbar.querySelector("#toolbar-filters") as HTMLElement;
    await userEvent.click(within(dropdown).getByRole("button", { name: "+ Filter" }));
    expect(within(dropdown).getByRole("menu", { name: "Add filter" })).toBeInTheDocument();

    const ids = Array.from(container.querySelectorAll("[id]"), (el) => el.id);
    expect(new Set(ids).size).toBe(ids.length);
  });

  it("labels the filter row as Filters and the view row as View options", async () => {
    renderWithLocation("/assets?view=grid&sections=none");
    await screen.findByRole("link", { name: "photo1.jpg" });

    const filtersRegion = screen.getByRole("region", { name: "Filters" });
    for (const label of ["Search", "Place", "Person"]) {
      expect(within(filtersRegion).getByLabelText(label)).toBeInTheDocument();
    }
    expect(within(filtersRegion).getByRole("button", { name: "Any date" })).toBeInTheDocument();
    const viewRegion = screen.getByRole("region", { name: "View options" });
    expect(within(viewRegion).getByLabelText("Sort")).toBeInTheDocument();
    expect(within(viewRegion).getByLabelText("Sections")).toBeInTheDocument();
    expect(within(viewRegion).getByRole("checkbox", { name: "Stack versions" })).toBeInTheDocument();
    expect(within(viewRegion).getByRole("radio", { name: "Table" })).toBeInTheDocument();
    expect(within(viewRegion).getByRole("radio", { name: "Grid" })).toBeInTheDocument();
    expect(within(viewRegion).getByRole("slider", { name: "Row height" })).toBeInTheDocument();
    expect(within(viewRegion).getByRole("button", { name: "Latest ingest" })).toBeInTheDocument();
    expect(within(viewRegion).queryByRole("button", { name: "Columns" })).not.toBeInTheDocument();
  });

  it("offers Columns in the view row for the table and Row height for the grid", async () => {
    const { unmount } = renderWithLocation("/assets");
    await screen.findByText("/scratch/photo1.jpg");
    const tableView = screen.getByRole("region", { name: "View options" });
    expect(within(tableView).getByRole("button", { name: "Columns" })).toBeInTheDocument();
    expect(within(tableView).queryByRole("slider", { name: "Row height" })).not.toBeInTheDocument();
    unmount();

    renderWithLocation("/assets?view=grid&sections=none");
    await screen.findByRole("link", { name: "photo1.jpg" });
    const gridView = screen.getByRole("region", { name: "View options" });
    expect(within(gridView).getByRole("slider", { name: "Row height" })).toBeInTheDocument();
    expect(within(gridView).queryByRole("button", { name: "Columns" })).not.toBeInTheDocument();
  });

  it("updates sort and view from the toolbar", async () => {
    renderWithLocation("/assets");
    await screen.findByText("/scratch/photo1.jpg");

    setFilterCardVisible(false);
    const toolbar = screen.getByRole("region", { name: "Filter toolbar" });

    await userEvent.selectOptions(within(toolbar).getByLabelText("Sort"), "name_asc");
    await waitFor(() => expect(currentParams().get("sort")).toBe("name_asc"));

    await userEvent.click(within(toolbar).getByRole("button", { name: "Grid" }));
    await waitFor(() => expect(currentParams().get("view")).toBe("grid"));
  });

  it("pluralises the overflow button label when multiple filters are hidden", async () => {
    renderWithLocation("/assets?q=sunset&mediaType=photo&location=Lisbon&capturedFrom=2025-01-01");
    await screen.findByText("/scratch/photo1.jpg");

    setFilterCardVisible(false);
    const toolbar = screen.getByRole("region", { name: "Filter toolbar" });
    const chipGroup = within(toolbar).getByRole("group", { name: "Active filters" });
    const overflowBtn = within(chipGroup).getByRole("button", { name: "2 more active filters" });
    expect(overflowBtn).toHaveTextContent("+2");
  });

  it("compensates scroller.scrollTop by the measured flow gap delta when the toolbar flips", async () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { container } = render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={["/assets"]}>
          <main>
            <AssetListPage />
            <LocationProbe />
          </main>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await screen.findByText("/scratch/photo1.jpg");

    const scroller = container.querySelector("main") as HTMLElement;
    const card = screen.getByLabelText("Search", { selector: "#asset-search" }).closest("div.rounded-lg") as HTMLElement;
    const below = card.nextElementSibling as HTMLElement;

    const offsetTopSpy = vi.spyOn(HTMLElement.prototype, "offsetTop", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      if (this === below) {
        return container.querySelector("[data-sticky-top]") ? 194 : 124;
      }
      return 0;
    });
    const offsetHeightSpy = vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      if (this.hasAttribute("data-sticky-top")) return 46;
      if (this === card) return 100;
      return 0;
    });
    onTestFinished(() => {
      offsetTopSpy.mockRestore();
      offsetHeightSpy.mockRestore();
    });

    // Seed prevStickyGapRef with the stubbed layout (124 - 100 = 24) before flipping.
    scroller.scrollTop = 200;
    setFilterCardVisible(false);
    setFilterCardVisible(true);
    scroller.scrollTop = 200;

    setFilterCardVisible(false);
    expect(scroller.scrollTop).toBe(270);

    setFilterCardVisible(true);
    expect(scroller.scrollTop).toBe(200);
  });
});
