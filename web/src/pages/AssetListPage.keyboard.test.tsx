import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import type { Asset, AssetQueryParams } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    listCollections: vi.fn().mockResolvedValue({ collections: [] }),
    me: vi.fn().mockResolvedValue({ attributionUserId: 0, isAdmin: false }),
  },
}));

const CAPTURED = 1_786_000_000;

function asset(id: number, overrides: Partial<Asset> = {}): Asset {
  return {
    id,
    nodeUuid: `uuid-${id}`,
    filePath: `/scratch/photo${id}.jpg`,
    fileName: `photo${id}.jpg`,
    fileExt: ".jpg",
    sizeBytes: 2048,
    indexingStatus: "INDEXED_FULL",
    graphStatus: "UNLINKED",
    lifecycleState: "ACTIVE",
    storageLocationId: 1,
    thumbState: "READY",
    orphanedCompanion: false,
    displayWidth: 3000,
    displayHeight: 2000,
    ...overrides,
  };
}

const photos = (count: number) => Array.from({ length: count }, (_, i) => asset(i + 1));

function listing(assets: Asset[], total = assets.length) {
  vi.mocked(api.listAssets).mockImplementation(async (params: AssetQueryParams & { limit?: number; offset?: number } = {}) => ({
    assets: assets.slice(params.offset ?? 0, (params.offset ?? 0) + (params.limit ?? 50)),
    total,
  }));
}

function renderPage(url = "/assets?view=grid&sections=none") {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter initialEntries={[url]}>
        <Routes>
          <Route
            path="/assets"
            element={
              <>
                <button type="button">before</button>
                <AssetListPage />
                <button type="button">after</button>
              </>
            }
          />
          <Route path="/assets/:id" element={<p>detail page</p>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const cell = (id: number) => screen.getByRole("gridcell", { name: new RegExp(`^photo${id}\\.jpg,`) });
const findCell = (id: number) => screen.findByRole("gridcell", { name: new RegExp(`^photo${id}\\.jpg,`) });
const selected = () =>
  screen
    .queryAllByRole("gridcell", { selected: true })
    .map((el) => Number(el.getAttribute("data-asset-id")));
const press = (user: ReturnType<typeof userEvent.setup>, keys: string) => user.keyboard(keys);
async function focusTile(id: number) {
  const el = await findCell(id);
  act(() => el.focus());
  return el;
}

beforeEach(() => {
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
  window.localStorage.clear();
  vi.mocked(api.listAssets).mockClear();
});
afterEach(() => window.localStorage.clear());

// The test setup gives every element an offsetWidth of 800, so 3:2 tiles at
// the default row height of 180 px come out three to a row.
describe("AssetGrid keyboard", () => {
  it("lays out rows of three with one tab stop", async () => {
    listing(photos(9));
    renderPage();
    await findCell(1);
    const rows = screen.getAllByRole("row");
    expect(rows).toHaveLength(3);
    expect(within(rows[0]).getAllByRole("gridcell")).toHaveLength(3);
    expect(screen.getAllByRole("gridcell").filter((el) => el.tabIndex === 0)).toEqual([cell(1)]);
  });

  it("names a tile by file name, capture time and selection state", async () => {
    listing([asset(1, { capturedAtUnix: CAPTURED })]);
    const user = userEvent.setup();
    renderPage();
    const el = await focusTile(1);
    const time = new Date(CAPTURED * 1000).toLocaleString();
    expect(el).toHaveAccessibleName(`photo1.jpg, ${time}, not selected`);
    await press(user, " ");
    expect(el).toHaveAccessibleName(`photo1.jpg, ${time}, selected`);
    expect(el).toHaveAttribute("aria-selected", "true");
  });

  it("describes a tile without repeating what its name says", async () => {
    listing([asset(1, { capturedAtUnix: CAPTURED, qualityScore: 80, companionCount: 2 })]);
    renderPage();
    const el = await findCell(1);
    expect(el).toHaveAccessibleDescription(/^Quality 80\/100\s*2 companions$/);
  });

  it("enters the grid on one Tab and leaves it on the next, back to the last focused tile", async () => {
    listing(photos(9));
    const user = userEvent.setup();
    renderPage();
    await findCell(1);
    // The last control before the grid.
    const after = screen.getByRole("button", { name: "after" });
    let tabs = 0;
    act(() => screen.getByRole("button", { name: "before" }).focus());
    while (document.activeElement !== cell(1) && tabs++ < 100) await user.tab();
    expect(cell(1)).toHaveFocus();
    await user.tab();
    expect(screen.getByRole("grid")).not.toContainElement(document.activeElement as HTMLElement);
    expect(after).toHaveFocus();

    await user.tab({ shift: true });
    expect(cell(1)).toHaveFocus();
    await press(user, "{ArrowRight}");
    await user.tab();
    expect(after).toHaveFocus();
    await user.tab({ shift: true });
    expect(cell(2)).toHaveFocus();
  });

  it("moves along the list with left and right, across rows", async () => {
    listing(photos(9));
    const user = userEvent.setup();
    renderPage();
    await focusTile(3);
    await press(user, "{ArrowRight}");
    expect(cell(4)).toHaveFocus();
    await press(user, "{ArrowLeft}{ArrowLeft}");
    expect(cell(2)).toHaveFocus();
    await press(user, "{End}");
    expect(cell(9)).toHaveFocus();
    await press(user, "{Home}");
    expect(cell(1)).toHaveFocus();
  });

  it("moves up and down to the tile with the nearest centre", async () => {
    const portrait = { displayWidth: 2000, displayHeight: 3000 };
    // Four portraits and a landscape fill the first row; the second holds
    // three landscapes. The third tile of row one sits above the second of
    // row two, not the third.
    listing([asset(1, portrait), asset(2, portrait), asset(3, portrait), asset(4, portrait), ...photos(8).slice(4)]);
    const user = userEvent.setup();
    renderPage();
    await focusTile(3);
    const rows = screen.getAllByRole("row");
    expect(within(rows[0]).getAllByRole("gridcell").length).toBeGreaterThan(3);
    await press(user, "{ArrowDown}");
    const second = within(rows[1]).getAllByRole("gridcell");
    expect(second[1]).toHaveFocus();
    // Up goes by the centre too, not back the way it came.
    await press(user, "{ArrowUp}");
    expect(cell(4)).toHaveFocus();
  });

  it("moves a screen at a time with PageDown and PageUp", async () => {
    listing(photos(60));
    const user = userEvent.setup();
    renderPage();
    await focusTile(2);
    // jsdom's window is 768 px high, about four rows.
    await press(user, "{PageDown}");
    expect(cell(14)).toHaveFocus();
    await press(user, "{PageUp}");
    expect(cell(2)).toHaveFocus();
  });

  it("toggles with Space, extends with Shift and the arrows, and clears with Escape", async () => {
    listing(photos(9));
    const user = userEvent.setup();
    renderPage();
    await focusTile(2);
    await press(user, " ");
    expect(selected()).toEqual([2]);
    await press(user, " ");
    expect(selected()).toEqual([]);

    await press(user, "{Shift>}{ArrowRight}{ArrowRight}{/Shift}");
    expect(selected()).toEqual([2, 3, 4]);
    // Back towards the anchor, the range shrinks and turns round it.
    await press(user, "{Shift>}{ArrowLeft}{/Shift}");
    expect(selected()).toEqual([2, 3]);
    await press(user, "{Shift>}{ArrowLeft}{ArrowLeft}{/Shift}");
    expect(selected()).toEqual([1, 2]);
    await press(user, "{Escape}");
    expect(selected()).toEqual([]);
    expect(screen.queryByLabelText("Bulk selection actions")).not.toBeInTheDocument();
  });

  it("extends a range with Shift and Home, PageUp and PageDown", async () => {
    listing(photos(60));
    const user = userEvent.setup();
    renderPage();
    await focusTile(14);
    const ids = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => from + i);
    await press(user, "{Shift>}{PageDown}{/Shift}");
    expect(selected()).toEqual(ids(14, 26));
    await press(user, "{Shift>}{PageUp}{/Shift}");
    expect(selected()).toEqual([14]);
    await press(user, "{Shift>}{PageUp}{/Shift}");
    expect(selected()).toEqual(ids(2, 14));
    await press(user, "{Shift>}{Home}{/Shift}");
    expect(selected()).toEqual(ids(1, 14));
  });

  it("keeps what was selected before a range that passes over it", async () => {
    listing(photos(9));
    const user = userEvent.setup();
    renderPage();
    await focusTile(3);
    await press(user, " ");
    await press(user, "{ArrowLeft}{ArrowLeft} ");
    expect(selected()).toEqual([1, 3]);
    await press(user, "{Shift>}{ArrowRight}{ArrowRight}{ArrowRight}{ArrowLeft}{ArrowLeft}{ArrowLeft}{/Shift}");
    expect(selected()).toEqual([1, 3]);
  });

  it("starts a new range after the bulk bar's Clear, and keeps a toggled-off tile as anchor", async () => {
    listing(photos(9));
    const user = userEvent.setup();
    renderPage();
    await focusTile(1);
    await press(user, " ");
    await user.click(screen.getByRole("button", { name: /clear/i }));
    expect(selected()).toEqual([]);
    await focusTile(5);
    await press(user, "{Shift>}{ArrowRight}{/Shift}");
    expect(selected()).toEqual([5, 6]);

    await press(user, "{Escape}");
    await focusTile(2);
    await press(user, "  {ArrowRight}{ArrowRight}");
    expect(selected()).toEqual([]);
    await press(user, "{Shift>}{ArrowRight}{/Shift}");
    expect(selected()).toEqual([2, 3, 4, 5]);
  });

  it("ignores Ctrl+A when nothing listed can be selected", async () => {
    listing(photos(3).map((a) => ({ ...a, lifecycleState: "MISSING" as const })));
    const user = userEvent.setup();
    renderPage();
    await focusTile(1);
    await press(user, "{Control>}a{/Control}");
    expect(screen.queryByLabelText("Bulk selection actions")).not.toBeInTheDocument();
  });

  it("opens the asset with Enter when nothing is selected", async () => {
    listing(photos(3));
    const user = userEvent.setup();
    renderPage();
    await focusTile(2);
    await press(user, "{Enter}");
    expect(screen.getByText("detail page")).toBeInTheDocument();
  });

  it("toggles with Enter once something is selected", async () => {
    listing(photos(3));
    const user = userEvent.setup();
    renderPage();
    await focusTile(1);
    await press(user, " {ArrowRight}{Enter}");
    expect(selected()).toEqual([1, 2]);
    await press(user, "{Enter}");
    expect(selected()).toEqual([1]);
    expect(screen.queryByText("detail page")).not.toBeInTheDocument();
  });

  it("selects all matching with Ctrl+A or Cmd+A", async () => {
    listing(photos(3), 40);
    const user = userEvent.setup();
    renderPage();
    await focusTile(1);
    await press(user, "{Control>}a{/Control}");
    expect(screen.getByText("All 40 matching selected")).toBeInTheDocument();
    expect(selected()).toEqual([1, 2, 3]);
    await press(user, "{Escape}");
    await press(user, "{Meta>}a{/Meta}");
    expect(screen.getByText("All 40 matching selected")).toBeInTheDocument();
  });

  it("selects only the loaded assets with Ctrl+A in the trash, and says so", async () => {
    listing(
      photos(3).map((a) => ({ ...a, lifecycleState: "TRASHED" as const })),
      200,
    );
    vi.mocked(api.me).mockResolvedValue({ attributionUserId: 0, isAdmin: true } as Awaited<ReturnType<typeof api.me>>);
    const user = userEvent.setup();
    renderPage("/assets?view=grid&sections=none&lifecycleState=TRASHED");
    await focusTile(1);
    await waitFor(() => expect(screen.getByRole("checkbox", { name: "Select photo1.jpg" })).toBeEnabled());
    await press(user, "{Control>}a{/Control}");
    expect(screen.getByText("3 selected")).toBeInTheDocument();
    expect(screen.getByText("Only loaded assets are selected.")).toBeInTheDocument();
    // A range inside them doesn't make that untrue.
    fireEvent.click(screen.getByRole("link", { name: "photo2.jpg" }), { shiftKey: true });
    expect(screen.getByText("Only loaded assets are selected.")).toBeInTheDocument();
  });

  it("selects the range from the anchor on shift-click, in both directions", async () => {
    listing(photos(9));
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("checkbox", { name: "Select photo4.jpg" }));
    await user.keyboard("{Shift>}");
    await user.click(screen.getByRole("link", { name: "photo7.jpg" }));
    expect(selected()).toEqual([4, 5, 6, 7]);
    await user.click(screen.getByRole("link", { name: "photo2.jpg" }));
    expect(selected()).toEqual([2, 3, 4]);
    // The checkbox does the same.
    await user.click(screen.getByRole("checkbox", { name: "Select photo8.jpg" }));
    await user.keyboard("{/Shift}");
    expect(selected()).toEqual([4, 5, 6, 7, 8]);
    expect(screen.queryByText("detail page")).not.toBeInTheDocument();
  });

  it("shift-clicks with nothing selected before", async () => {
    listing(photos(3));
    renderPage();
    await findCell(1);
    fireEvent.click(screen.getByRole("link", { name: "photo2.jpg" }), { shiftKey: true });
    expect(selected()).toEqual([2]);
    fireEvent.click(screen.getByRole("link", { name: "photo3.jpg" }), { shiftKey: true });
    expect(selected()).toEqual([2, 3]);
  });

  it("notes a range that stops at the loaded tiles, and loads more", async () => {
    // The second page never answers, so 100 tiles stay loaded.
    vi.mocked(api.listAssets).mockImplementation((params = {}) =>
      params.offset ? new Promise(() => {}) : Promise.resolve({ assets: photos(100), total: 150 }),
    );
    const user = userEvent.setup();
    renderPage();
    await focusTile(1);
    await press(user, "{End}{ArrowLeft}{ArrowLeft}");
    await press(user, "{Shift>}{End}{/Shift}");
    expect(screen.getByText("3 selected")).toBeInTheDocument();
    expect(screen.getByText("Only loaded assets are selected.")).toBeInTheDocument();
    await waitFor(() => expect(api.listAssets).toHaveBeenCalledWith(expect.objectContaining({ offset: 100 })));
    await press(user, "{Escape}");
    await press(user, " ");
    expect(screen.queryByText("Only loaded assets are selected.")).not.toBeInTheDocument();
  });

  it("drops the note once a range reaches the true end of the list", async () => {
    let release = () => {};
    vi.mocked(api.listAssets).mockImplementation((params = {}) => {
      const page = { assets: photos(150).slice(params.offset ?? 0, (params.offset ?? 0) + 100), total: 150 };
      return params.offset ? new Promise((resolve) => (release = () => resolve(page))) : Promise.resolve(page);
    });
    const user = userEvent.setup();
    renderPage();
    await focusTile(1);
    await press(user, "{End}");
    await press(user, "{Shift>}{End}{/Shift}");
    expect(screen.getByText("Only loaded assets are selected.")).toBeInTheDocument();
    await act(async () => release());
    await press(user, "{Shift>}{End}{/Shift}");
    await waitFor(() => expect(screen.queryByText("Only loaded assets are selected.")).not.toBeInTheDocument());
    expect(screen.getByText("51 selected")).toBeInTheDocument();
  });

  it("keeps the focused tile mounted while scrolled far away", async () => {
    listing(photos(90));
    const user = userEvent.setup();
    renderPage();
    const focused = await focusTile(2);
    const grid = screen.getByRole("grid");
    const rect = vi.spyOn(grid, "getBoundingClientRect").mockReturnValue({ top: -3000 } as DOMRect);
    fireEvent.scroll(document);
    await waitFor(() => expect(screen.queryByRole("gridcell", { name: /^photo5\.jpg,/ })).not.toBeInTheDocument());
    expect(cell(2)).toBe(focused);
    expect(focused).toHaveFocus();
    rect.mockReturnValue({ top: 0 } as DOMRect);
    fireEvent.scroll(document);
    await findCell(5);
    expect(cell(2)).toBe(focused);
    await press(user, "{ArrowRight}");
    expect(cell(3)).toHaveFocus();
  });

  it("takes Tab into the grid while the first tile is scrolled away", async () => {
    listing(photos(90));
    const user = userEvent.setup();
    renderPage();
    await findCell(1);
    const grid = screen.getByRole("grid");
    vi.spyOn(grid, "getBoundingClientRect").mockReturnValue({ top: -3000 } as DOMRect);
    fireEvent.scroll(document);
    await waitFor(() => expect(screen.queryByRole("gridcell", { name: /^photo1\.jpg,/ })).not.toBeInTheDocument());
    expect(grid).toHaveAttribute("tabindex", "0");
    act(() => grid.focus());
    expect(cell(1)).toHaveFocus();
    expect(grid).not.toHaveAttribute("tabindex");
    await user.tab({ shift: true });
    expect(grid).not.toContainElement(document.activeElement as HTMLElement);
  });

  it("mounts and focuses a tile a key moves to beyond the window", async () => {
    listing(photos(90));
    const user = userEvent.setup();
    renderPage();
    await focusTile(1);
    expect(screen.queryByRole("gridcell", { name: /^photo90\.jpg,/ })).not.toBeInTheDocument();
    await press(user, "{End}");
    expect(cell(90)).toHaveFocus();
  });
});
