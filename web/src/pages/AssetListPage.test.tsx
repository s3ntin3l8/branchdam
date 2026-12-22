import { act, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import type { Asset, SmartSearchStatus } from "../api/types";
import { ASSET_COLUMNS_STORAGE_KEY } from "../hooks/useAssetColumns";
import { dateButtonLabel, presetRange } from "./assetList/dateRange";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn(),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    getAssetMetadata: vi.fn().mockResolvedValue({ metadata: [] }),
    deleteAsset: vi.fn(),
    getAssetStack: vi.fn(),
    restoreAsset: vi.fn(),
    me: vi.fn().mockResolvedValue({ kind: "user", authenticated: false, isAdmin: false }),
    putAssetField: vi.fn(),
    addAssetTag: vi.fn(),
    deleteAssetTag: vi.fn(),
  },
}));

function renderWithClient(ui: React.ReactElement, initialEntry?: string) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={initialEntry ? [initialEntry] : undefined}>{ui}</MemoryRouter>
    </QueryClientProvider>
  );
}

function baseAsset(overrides: Partial<Asset>): Asset {
  return {
    id: 1,
    nodeUuid: "uuid-1",
    filePath: "/scratch/photo1.jpg",
    fileName: "photo1.jpg",
    fileExt: ".jpg",
    sizeBytes: 2048,
    indexingStatus: "INDEXED_FULL",
    graphStatus: "UNLINKED",
    lifecycleState: "ACTIVE",
    storageLocationId: 1,
    cameraModel: "Sony A7IV",
    thumbState: "READY",
    orphanedCompanion: false,
    ...overrides,
  };
}

describe("AssetListPage", () => {
  it("renders asset list, filters panel, and pagination", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValueOnce({ cameraMakes: ["Sony", "Canon"], cameraModels: ["Sony A7IV", "Canon R5"], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValueOnce({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValueOnce({
      assets: [baseAsset({})],
      total: 1,
    });

    renderWithClient(<AssetListPage />);

    await waitFor(() => {
      expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument();
    });

    expect(screen.getAllByText("Sony A7IV").length).toBeGreaterThan(0);
    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    expect(screen.getByRole("menuitem", { name: "Unlinked only" })).toBeInTheDocument();
    expect(screen.getByText("Showing 1 to 1 of 1 items")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous page" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next page" })).toBeInTheDocument();
  });
});

describe("AssetListPage media filters", () => {
  it("writes media type and lengths to the URL and sends whole seconds", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [], total: 0 });
    const user = userEvent.setup();
    function CurrentSearch() {
      return <output aria-label="Current URL query">{useLocation().search}</output>;
    }
    const query = () => new URLSearchParams(screen.getByLabelText("Current URL query").textContent ?? "");
    renderWithClient(<><AssetListPage /><CurrentSearch /></>);

    expect(screen.queryByLabelText("Min length")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Videos" }));
    expect(query().get("mediaType")).toBe("video");
    expect(screen.getByRole("button", { name: "Videos" })).toHaveAttribute("aria-pressed", "true");
    const min = screen.getByLabelText("Min length");
    const max = screen.getByLabelText("Max length");
    await user.type(min, "30s");
    await user.type(max, "1:30");
    expect(query().get("minDuration")).toBe("30s");
    expect(query().get("maxDuration")).toBe("1:30");
    await waitFor(() => expect(api.listAssets).toHaveBeenLastCalledWith(
      expect.objectContaining({ mediaType: "video", minDuration: 30, maxDuration: 90 }),
    ));

    await user.clear(max);
    await user.type(max, "1:75");
    expect(max).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByText("Enter a length like 30s, 2m or 1:30.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save as collection" })).toBeDisabled();

    await user.click(screen.getByRole("button", { name: "Photos" }));
    expect(screen.queryByLabelText("Min length")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Max length")).not.toBeInTheDocument();
    expect(query().has("maxDuration")).toBe(false);

    await user.click(screen.getByRole("button", { name: "Audio" }));
    expect(screen.getByLabelText("Min length")).toHaveValue("");
    await user.type(screen.getByLabelText("Max length"), "2m");
    await waitFor(() => expect(api.listAssets).toHaveBeenLastCalledWith(
      expect.objectContaining({ mediaType: "audio", minDuration: undefined, maxDuration: 120 }),
    ));

    for (const [label, value] of [["Timelapses", "timelapse"], ["Panoramas", "panorama"]]) {
      await user.click(screen.getByRole("button", { name: label }));
      expect(query().get("mediaType")).toBe(value);
      expect(query().has("maxDuration")).toBe(false);
      expect(screen.getByRole("button", { name: label })).toHaveAttribute("aria-pressed", "true");
      await waitFor(() => expect(api.listAssets).toHaveBeenLastCalledWith(
        expect.objectContaining({ mediaType: value }),
      ));
    }
  });
});

describe("AssetListPage undescribed filter", () => {
  it("toggles ?undescribed=true, sends it to the API, shows a removable chip and counts as a filter", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [baseAsset({})], total: 1 });
    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());
    expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ undescribed: undefined }));
    expect(screen.queryByRole("button", { name: "Clear Filters" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Undescribed only" }));
    await waitFor(() => expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ undescribed: true })));
    expect(screen.getByRole("button", { name: "Clear Filters" })).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Remove undescribed filter" }));
    await waitFor(() => expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ undescribed: undefined })));
    expect(screen.queryByRole("button", { name: "Remove undescribed filter" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Undescribed only" }));
    await userEvent.click(await screen.findByRole("button", { name: "Clear Filters" }));
    expect(screen.queryByRole("button", { name: "Remove undescribed filter" })).not.toBeInTheDocument();
  });
});

describe("AssetListPage per-row trash", () => {
  it("does not mutate until confirmed, and Cancel dismisses the dialog", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [baseAsset({ id: 1 })], total: 1 });

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("button", { name: "Trash" }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    expect(api.deleteAsset).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: /cancel/i }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.deleteAsset).not.toHaveBeenCalled();
  });

  it("trashes on confirm", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [baseAsset({ id: 1 })], total: 1 });
    vi.mocked(api.deleteAsset).mockResolvedValueOnce({ ok: true });

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("button", { name: "Trash" }));
    await userEvent.click(await screen.findByRole("button", { name: /confirm trash/i }));

    await waitFor(() => expect(api.deleteAsset).toHaveBeenCalledWith(1));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  // Regression test for a Hermes finding: deleteAsset is one shared
  // mutation instance across every row. Without resetting it at the
  // per-row dialog's open/close boundary, a failed archive's error state
  // survives into the NEXT row's dialog before that row has been touched.
  it("does not leak a previous row's archive error into a different row's dialog", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [
        baseAsset({ id: 1, filePath: "/scratch/a.jpg", fileName: "a.jpg" }),
        baseAsset({ id: 2, filePath: "/scratch/b.jpg", fileName: "b.jpg" }),
      ],
      total: 2,
    });
    vi.mocked(api.deleteAsset).mockRejectedValueOnce(new Error("row a failed"));

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/a.jpg")).toBeInTheDocument());

    const archiveButtons = screen.getAllByRole("button", { name: "Trash" });

    // Row A: open, confirm, fail -> dialog stays open showing the error.
    await userEvent.click(archiveButtons[0]);
    await userEvent.click(await screen.findByRole("button", { name: /confirm trash/i }));
    await waitFor(() => expect(screen.getByText(/failed to trash: .*row a failed/i)).toBeInTheDocument());

    // Cancel row A's dialog, then open row B's dialog fresh.
    await userEvent.click(screen.getByRole("button", { name: /cancel/i }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    await userEvent.click(screen.getAllByRole("button", { name: "Trash" })[1]);
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    expect(screen.queryByText(/failed to trash/i)).not.toBeInTheDocument();
  });
});

describe("AssetListPage restore", () => {
  it("restores on click", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [baseAsset({ id: 5, filePath: "/scratch/archived.jpg", fileName: "archived.jpg", lifecycleState: "ARCHIVED" })],
      total: 1,
    });
    vi.mocked(api.restoreAsset).mockResolvedValueOnce({ ok: true });

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/archived.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("button", { name: "Restore" }));
    await waitFor(() => expect(api.restoreAsset).toHaveBeenCalledWith(5));
  });

  it("surfaces an error when restore fails, scoped to that row", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [
        baseAsset({ id: 5, filePath: "/scratch/a.jpg", fileName: "a.jpg", lifecycleState: "ARCHIVED" }),
        baseAsset({ id: 6, filePath: "/scratch/b.jpg", fileName: "b.jpg", lifecycleState: "ARCHIVED" }),
      ],
      total: 2,
    });
    vi.mocked(api.restoreAsset).mockRejectedValueOnce(new Error("restore failed"));

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/a.jpg")).toBeInTheDocument());

    const restoreButtons = screen.getAllByRole("button", { name: "Restore" });
    await userEvent.click(restoreButtons[0]);

    await waitFor(() => expect(screen.getByText(/failed to restore: .*restore failed/i)).toBeInTheDocument());
    // The error is scoped to row A -- row B's Restore button shows no error.
    expect(screen.getAllByText(/failed to restore/i)).toHaveLength(1);
  });

  it("disables every row's Restore button while one restore is in flight", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [
        baseAsset({ id: 5, filePath: "/scratch/a.jpg", fileName: "a.jpg", lifecycleState: "ARCHIVED" }),
        baseAsset({ id: 6, filePath: "/scratch/b.jpg", fileName: "b.jpg", lifecycleState: "ARCHIVED" }),
      ],
      total: 2,
    });
    // Row A's restore never settles during this test -- it stands in for a
    // slow request so we can assert row B's button is inert while it's in
    // flight, which is what stops a second click from clobbering row A's
    // pending/error state on the single shared mutation.
    let resolveA: (() => void) | undefined;
    vi.mocked(api.restoreAsset).mockImplementationOnce(
      () => new Promise((resolve) => { resolveA = () => resolve({ ok: true }); })
    );

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/a.jpg")).toBeInTheDocument());

    const restoreButtons = screen.getAllByRole("button", { name: /restor/i });
    await userEvent.click(restoreButtons[0]);

    await waitFor(() => expect(screen.getAllByRole("button", { name: /restor/i })[0]).toHaveTextContent(/restoring/i));
    const [rowA, rowB] = screen.getAllByRole("button", { name: /restor/i });
    expect(rowA).toBeDisabled();
    expect(rowB).toBeDisabled();

    resolveA?.();
    await waitFor(() => expect(api.restoreAsset).toHaveBeenCalledWith(5));
  });
});

describe("AssetListPage batch trash", () => {
  const assets = [
    baseAsset({ id: 1, filePath: "/scratch/a.jpg", fileName: "a.jpg" }),
    baseAsset({ id: 2, filePath: "/scratch/b.jpg", fileName: "b.jpg" }),
    baseAsset({ id: 3, filePath: "/scratch/c.jpg", fileName: "c.jpg", lifecycleState: "ARCHIVED" }),
  ];

  it("select-all only selects non-archived rows on the page", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets, total: 3 });

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/a.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));

    expect(screen.getByRole("checkbox", { name: "Select a.jpg" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select b.jpg" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select c.jpg" })).toBeDisabled();
    expect(screen.getByRole("checkbox", { name: "Select c.jpg" })).not.toBeChecked();
    expect(screen.getByText("2 selected")).toBeInTheDocument();
  });

  // TRASHED rows offer Restore, and a MISSING row's file is already gone,
  // so neither can be selected for (or individually offered) Trash.
  it("TRASHED and MISSING rows can't be selected or trashed", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [
        baseAsset({ id: 1, filePath: "/scratch/a.jpg", fileName: "a.jpg" }),
        baseAsset({ id: 4, filePath: "/scratch/t.jpg", fileName: "t.jpg", lifecycleState: "TRASHED" }),
        baseAsset({ id: 5, filePath: "/scratch/m.jpg", fileName: "m.jpg", lifecycleState: "MISSING" }),
      ],
      total: 3,
    });

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/a.jpg")).toBeInTheDocument());

    expect(screen.getByRole("checkbox", { name: "Select t.jpg" })).toBeDisabled();
    expect(screen.getByRole("checkbox", { name: "Select m.jpg" })).toBeDisabled();
    // Only a.jpg's row offers Trash.
    expect(screen.getAllByRole("button", { name: "Trash" })).toHaveLength(1);

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    expect(screen.getByText("1 selected")).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Select all on this page" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select t.jpg" })).not.toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select m.jpg" })).not.toBeChecked();
  });

  it("drops a selected row from the selection when a refetch shows it untrashable", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [
        baseAsset({ id: 1, filePath: "/scratch/a.jpg", fileName: "a.jpg" }),
        baseAsset({ id: 2, filePath: "/scratch/b.jpg", fileName: "b.jpg" }),
      ],
      total: 2,
    });
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter>
          <AssetListPage />
        </MemoryRouter>
      </QueryClientProvider>
    );
    await waitFor(() => expect(screen.getByText("/scratch/a.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    expect(screen.getByText("2 selected")).toBeInTheDocument();

    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [
        baseAsset({ id: 1, filePath: "/scratch/a.jpg", fileName: "a.jpg" }),
        baseAsset({ id: 2, filePath: "/scratch/b.jpg", fileName: "b.jpg", lifecycleState: "MISSING" }),
      ],
      total: 2,
    });
    await act(async () => {
      await queryClient.invalidateQueries();
    });

    await waitFor(() => expect(screen.getByText("1 selected")).toBeInTheDocument());
    expect(screen.getByRole("checkbox", { name: "Select b.jpg" })).not.toBeChecked();
  });

  it("issues one trash call per selected id on confirm", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets, total: 3 });
    vi.mocked(api.deleteAsset).mockResolvedValue({ ok: true });

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/a.jpg")).toBeInTheDocument());
    // Page fetches only: a selection also counts the unstacked matches (limit 1).
    const pageCalls = () => vi.mocked(api.listAssets).mock.calls.filter(([p]) => p?.limit !== 1).length;
    const listCallsBeforeBatch = pageCalls();

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Trash selected" }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /confirm trash/i }));

    await waitFor(() => expect(api.deleteAsset).toHaveBeenCalledTimes(2));
    expect(api.deleteAsset).toHaveBeenCalledWith(1);
    expect(api.deleteAsset).toHaveBeenCalledWith(2);
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await waitFor(() => expect(screen.queryByText(/selected/)).not.toBeInTheDocument());

    // The list refetches exactly ONCE after the whole batch settles, not
    // once per archived row -- confirms the batch loop calls api.deleteAsset
    // directly instead of the useDeleteAsset hook (whose per-call
    // invalidation would refetch mid-batch and re-render the rows the loop
    // is still iterating over).
    await waitFor(() => expect(pageCalls()).toBe(listCallsBeforeBatch + 1));
  });

  it("Cancel dismisses the batch dialog without archiving, keeping the selection", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets, total: 3 });

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/a.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Trash selected" }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /cancel/i }));

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.deleteAsset).not.toHaveBeenCalled();
    expect(screen.getByText("2 selected")).toBeInTheDocument();
  });

  it("Escape dismisses the batch dialog without archiving", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets, total: 3 });

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/a.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Trash selected" }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();

    await userEvent.keyboard("{Escape}");

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.deleteAsset).not.toHaveBeenCalled();
  });

  it("keeps failed ids selected and surfaces the failure count on partial failure", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets, total: 3 });
    vi.mocked(api.deleteAsset).mockImplementation((id: number) =>
      id === 2 ? Promise.reject(new Error("archive failed")) : Promise.resolve({ ok: true })
    );

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/a.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select all on this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Trash selected" }));
    await userEvent.click(await screen.findByRole("button", { name: /confirm trash/i }));

    await waitFor(() => expect(api.deleteAsset).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.getByText(/1 failed to trash/)).toBeInTheDocument());
    expect(screen.getByText("1 selected")).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Select b.jpg" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select a.jpg" })).not.toBeChecked();
  });
});

describe("AssetListPage metadata export menu", () => {
  function renderAt(url: string) {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    return render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={[url]}>
          <AssetListPage />
        </MemoryRouter>
      </QueryClientProvider>
    );
  }

  it("links the current filter, without paging and with the filter's params", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [baseAsset({ id: 1 })], total: 1 });

    renderAt("/?minRating=4&tag=seagull");
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("button", { name: "Export metadata" }));
    const link = screen.getByRole("menuitem", { name: "CSV — current filter" });
    const href = link.getAttribute("href") ?? "";
    expect(href.startsWith("/api/v1/export/metadata.csv?")).toBe(true);
    expect(href).toContain("minRating=4");
    expect(href).toContain("tag=seagull");
    expect(href).not.toContain("offset=");
    expect(href).not.toContain("limit=");
  });

  it("exports exactly the rows selected on the page", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [baseAsset({ id: 1 }), baseAsset({ id: 2, filePath: "/scratch/photo2.jpg", fileName: "photo2.jpg" })],
      total: 2,
    });

    renderAt("/");
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());

    await userEvent.click(screen.getByRole("checkbox", { name: "Select photo2.jpg" }));
    await userEvent.click(screen.getByRole("button", { name: "Export metadata" }));

    expect(screen.getByRole("menuitem", { name: "CSV — selected (1)" })).toHaveAttribute(
      "href",
      "/api/v1/export/metadata.csv?ids=2",
    );
  });
});

describe("AssetListPage cameraMake filter and column", () => {
  it("filters by cameraMake and displays the sortable camera model", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({
      cameraMakes: ["DJI", "Sony", "Canon"],
      cameraModels: ["NEO2", "Sony A7IV", "Canon EOS 600D"],
    hasAltitude: false,
  });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [
        baseAsset({ id: 1, cameraMake: "DJI", cameraModel: "NEO2" }),
        baseAsset({ id: 2, fileName: "canon.cr2", filePath: "/canon.cr2", cameraMake: "Canon", cameraModel: "Canon EOS 600D" }),
        baseAsset({ id: 3, fileName: "canon-unknown.cr2", filePath: "/canon-unknown.cr2", cameraMake: "Canon", cameraModel: undefined }),
      ],
      total: 3,
    });

    renderWithClient(<AssetListPage />);
    expect(await screen.findByRole("cell", { name: "NEO2" })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Camera" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "Canon EOS 600D" })).toBeInTheDocument();
    const makeOnlyRow = screen.getByRole("link", { name: "/canon-unknown.cr2" }).closest("tr")!;
    expect(within(makeOnlyRow).queryByRole("cell", { name: "Canon" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "+ Filter" }));
    await userEvent.click(screen.getByRole("menuitem", { name: "Camera make" }));
    await userEvent.selectOptions(screen.getByLabelText("Camera make"), "DJI");
    await waitFor(() =>
      expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ cameraMake: "DJI" })),
    );
  });
});

describe("AssetListPage orphaned companion badge", () => {
  it("renders the Orphaned badge only for orphaned companions", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [
        baseAsset({ id: 1, fileName: "DJI_0002.SRT", filePath: "/scratch/DJI_0002.SRT", fileExt: "srt", orphanedCompanion: true }),
        baseAsset({ id: 2, fileName: "photo1.jpg", orphanedCompanion: false }),
      ],
      total: 2,
    });

    renderWithClient(<AssetListPage />);
    await waitFor(() => expect(screen.getByText("/scratch/DJI_0002.SRT")).toBeInTheDocument());

    const badges = screen.getAllByText("Orphaned");
    expect(badges).toHaveLength(1);
    expect(badges[0]).toHaveAttribute("title", "Companion file whose parent is missing, trashed or archived");
  });
});

// CodeQL models StorageEvent as zero-parameter, so Reflect.construct keeps the
// type argument without its superfluous-argument alert (as in useTheme.test).
function makeStorageEvent(key: string): StorageEvent {
  const event = Reflect.construct(StorageEvent, ["storage"]) as StorageEvent;
  Object.defineProperty(event, "key", { value: key });
  return event;
}

describe("AssetListPage columns", () => {
  const defaults = ["File name", "Lifecycle", "Camera", "Captured", "Duration", "Rating", "Size", "Graph status", "Uploaded by", "Actions"];

  afterEach(() => localStorage.clear());

  // The checkbox and thumbnail headers carry no text.
  const headers = () => screen.getAllByRole("columnheader").map((h) => h.textContent).filter(Boolean);

  async function renderList(smartEnabled = false) {
    vi.mocked(api.getSmartSearchStatus).mockResolvedValue({
      enabled: smartEnabled,
      configured: smartEnabled,
    } as SmartSearchStatus);
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [baseAsset({ fastHash: "abc123", capturedAtUnix: 1_700_000_000, captureTimeSource: "exif_local", indexedAtUnix: 1_700_000_060, qualityScore: 87.5 })],
      total: 1,
    });
    function CurrentSearch() {
      return <output aria-label="Current URL query">{useLocation().search}</output>;
    }
    const view = renderWithClient(<><AssetListPage /><CurrentSearch /></>);
    await waitFor(() => expect(screen.getByText("/scratch/photo1.jpg")).toBeInTheDocument());
    return view;
  }

  it("renders the default columns", async () => {
    await renderList();
    expect(headers()).toEqual(defaults);
    expect(screen.getByRole("cell", { name: "2 KB" })).toBeInTheDocument();
    expect(document.querySelector("time")).toHaveAttribute("datetime", "2023-11-14T22:13:20.000Z");
    expect(screen.queryByText("abc123")).not.toBeInTheDocument();
    expect(screen.queryByText("INDEXED_FULL")).not.toBeInTheDocument();
  });

  it("names the capture-time source in the Captured cell's tooltip", async () => {
    await renderList();
    expect(screen.getByTitle("Camera local time")).toHaveAttribute("datetime", "2023-11-14T22:13:20.000Z");
  });

  it("shows the hidden columns when picked", async () => {
    await renderList();
    await userEvent.click(screen.getByRole("button", { name: "Columns" }));
    expect(screen.getByRole("checkbox", { name: "Indexed" })).not.toBeChecked();
    for (const name of ["Indexed", "Type", "Tier status", "Fast Hash"]) {
      await userEvent.click(screen.getByRole("checkbox", { name }));
    }
    expect(screen.getByRole("cell", { name: "JPG" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "INDEXED_FULL" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "abc123" })).toBeInTheDocument();
    expect(screen.getByRole("table").querySelector('time[datetime="2023-11-14T22:14:20.000Z"]')).toBeInTheDocument();
  });

  it("keeps sortable headers, the URL, and the Sort select in sync", async () => {
    await renderList();
    const user = userEvent.setup();
    const header = (name: string) => screen.getByRole("columnheader", { name });
    const query = () => new URLSearchParams(screen.getByLabelText("Current URL query").textContent ?? "");
    const select = screen.getByLabelText("Sort");

    expect(within(header("Duration")).queryByRole("button")).toBeNull();
    expect(header("Size")).not.toHaveAttribute("aria-sort");

    await user.click(within(header("Size")).getByRole("button"));
    expect(query().get("sort")).toBe("size_desc");
    expect(select).toHaveValue("size_desc");
    expect(await screen.findByRole("columnheader", { name: "Size" })).toHaveAttribute("aria-sort", "descending");

    expect(within(header("Size")).getByRole("button")).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(query().get("sort")).toBe("size_asc");
    expect(select).toHaveValue("size_asc");
    expect(await screen.findByRole("columnheader", { name: "Size" })).toHaveAttribute("aria-sort", "ascending");

    await user.selectOptions(select, "camera_desc");
    expect(await screen.findByRole("columnheader", { name: "Camera" })).toHaveAttribute("aria-sort", "descending");
    expect(header("Size")).not.toHaveAttribute("aria-sort");

    await user.click(within(header("File name")).getByRole("button"));
    expect(query().get("sort")).toBe("name_asc");
    expect(select).toHaveValue("name_asc");
    expect(await screen.findByRole("columnheader", { name: "File name" })).toHaveAttribute("aria-sort", "ascending");
  });

  it("hides a column and remembers it across a remount", async () => {
    const view = await renderList();
    expect(document.querySelector("table")).toHaveStyle({ minWidth: "1140px" });
    await userEvent.click(screen.getByRole("button", { name: "Columns" }));
    await userEvent.click(screen.getByRole("checkbox", { name: "Camera" }));
    expect(document.querySelector("table")).toHaveStyle({ minWidth: "1040px" });
    expect(headers()).not.toContain("Camera");
    expect(screen.queryByRole("cell", { name: "Sony A7IV" })).not.toBeInTheDocument();
    expect(JSON.parse(localStorage.getItem(ASSET_COLUMNS_STORAGE_KEY)!).hidden).toContain("camera");

    view.unmount();
    await renderList();
    expect(headers()).toEqual(defaults.filter((h) => h !== "Camera"));
    expect(screen.queryByRole("cell", { name: "Sony A7IV" })).not.toBeInTheDocument();
  });

  it("restores the default set with Reset to default", async () => {
    localStorage.setItem(ASSET_COLUMNS_STORAGE_KEY, JSON.stringify({ visible: ["fastHash"], hidden: ["camera"] }));
    await renderList();
    expect(headers()).toContain("Fast Hash");
    await userEvent.click(screen.getByRole("button", { name: "Columns" }));
    await userEvent.click(screen.getByRole("button", { name: "Reset to default" }));
    expect(headers()).toEqual(defaults);
    expect(localStorage.getItem(ASSET_COLUMNS_STORAGE_KEY)).toBeNull();
  });

  it("follows another tab's write through the storage event", async () => {
    await renderList();
    await userEvent.click(screen.getByRole("button", { name: "Columns" }));
    localStorage.setItem(ASSET_COLUMNS_STORAGE_KEY, JSON.stringify({ visible: ["fastHash"], hidden: ["camera"] }));

    act(() => {
      window.dispatchEvent(makeStorageEvent("something-else"));
    });
    expect(headers()).toEqual(defaults);

    act(() => {
      window.dispatchEvent(makeStorageEvent(ASSET_COLUMNS_STORAGE_KEY));
    });
    expect(headers()).toContain("Fast Hash");
    expect(headers()).not.toContain("Camera");
    expect(screen.getByRole("checkbox", { name: "Fast Hash" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Camera" })).not.toBeChecked();
  });

  it("ignores unknown stored ids and gives unlisted columns their default", async () => {
    localStorage.setItem(ASSET_COLUMNS_STORAGE_KEY, JSON.stringify({ visible: ["gone"], hidden: ["size", "old"] }));
    await renderList();
    expect(headers()).toEqual(defaults.filter((h) => h !== "Size"));
  });

  it.each(["not json", JSON.stringify(["camera"])])("falls back to the default set for %s", async (raw) => {
    localStorage.setItem(ASSET_COLUMNS_STORAGE_KEY, raw);
    await renderList();
    expect(headers()).toEqual(defaults);
  });

  it("does not offer or show Quality while smart search is disabled", async () => {
    localStorage.setItem(ASSET_COLUMNS_STORAGE_KEY, JSON.stringify({ visible: ["quality"], hidden: [] }));
    await renderList();
    await userEvent.click(screen.getByRole("button", { name: "Columns" }));
    expect(screen.queryByRole("checkbox", { name: "Quality" })).not.toBeInTheDocument();
    expect(headers()).toEqual(defaults);
  });

  it("offers Quality while smart search is enabled", async () => {
    await renderList(true);
    await userEvent.click(screen.getByRole("button", { name: "Columns" }));
    await userEvent.click(await screen.findByRole("checkbox", { name: "Quality" }));
    expect(screen.getByRole("cell", { name: "87.5" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Quality" }));
    expect(await screen.findByRole("columnheader", { name: "Quality" })).toHaveAttribute("aria-sort", "descending");
    const activeQuality = screen.getByRole("button", { name: "Quality" });
    expect(activeQuality).toHaveAttribute("aria-disabled", "true");
    expect(activeQuality).toHaveAttribute("title", "Quality is always ordered best first");
    expect(activeQuality).toHaveFocus();
    await userEvent.keyboard("{Enter}");
    expect(screen.getByLabelText("Sort")).toHaveValue("quality");
  });
});
describe("AssetListPage compact filter bar", () => {
  function CurrentSearch() {
    return <output aria-label="Current URL query">{useLocation().search}</output>;
  }
  const query = () => new URLSearchParams(screen.getByLabelText("Current URL query").textContent ?? "");
  const addFilterBtn = () => screen.getByRole("button", { name: "+ Filter" });
  const chips = () => within(screen.getByRole("group", { name: "Active filters" })).getAllByRole("button", { name: /^Remove / });

  function renderAt(url: string, hasAltitude = false) {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: ["DJI"], cameraModels: ["X"], hasAltitude });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [], total: 0 });
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    return render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={[url]}>
          <AssetListPage />
          <CurrentSearch />
        </MemoryRouter>
      </QueryClientProvider>
    );
  }

  it("shows only the primary controls without filters", () => {
    renderAt("/assets");
    for (const label of ["Search", "Sort", "Location", "Person"]) {
      expect(screen.getByLabelText(label)).toBeInTheDocument();
    }
    expect(screen.getByRole("button", { name: "Any date" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Columns" })).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "Type" })).toBeInTheDocument();
    for (const label of ["Camera make", "Camera model", "Rating", "Undescribed only", "My uploads"]) {
      expect(screen.queryByLabelText(label)).not.toBeInTheDocument();
    }
    expect(addFilterBtn()).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("group", { name: "Active filters" })).not.toBeInTheDocument();
  });

  it("shows chips for a shared link and opens an editor when a chip is clicked", async () => {
    renderAt("/assets?cameraModel=X&minRating=3");
    expect(chips()).toHaveLength(2);
    expect(screen.getByRole("button", { name: "Camera: X" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Rating ≥ 3" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Rating ≥ 3" }));
    expect(screen.getByLabelText("Rating")).toHaveValue("3");
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByLabelText("Rating")).not.toBeInTheDocument();
    expect(chips()).toHaveLength(2);
  });

  it("removes exactly the chip's param", async () => {
    renderAt("/assets?cameraModel=X&minRating=3&person=Alice&sort=name_asc");
    await userEvent.click(screen.getByRole("button", { name: "Remove camera model filter" }));
    expect(query().has("cameraModel")).toBe(false);
    expect(query().get("minRating")).toBe("3");
    expect(query().get("person")).toBe("Alice");
    expect(query().get("sort")).toBe("name_asc");
    expect(screen.getByRole("button", { name: "Rating ≥ 3" })).toBeInTheDocument();
  });

  it("filters the + Filter menu as you type", async () => {
    renderAt("/assets");
    await userEvent.click(addFilterBtn());
    const menu = screen.getByRole("menu", { name: "Add filter" });
    expect(within(menu).getByRole("menuitem", { name: "Frame rate" })).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: "Camera make" })).toBeInTheDocument();

    await userEvent.type(screen.getByLabelText("Search filters"), "fra");
    const items = within(menu).getAllByRole("menuitem");
    expect(items).toHaveLength(1);
    expect(items[0]).toHaveTextContent("Frame rate");
  });

  it("returns focus to + Filter when Escape closes the menu", async () => {
    renderAt("/assets");
    await userEvent.click(addFilterBtn());
    expect(screen.getByRole("menu", { name: "Add filter" })).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("menu", { name: "Add filter" })).not.toBeInTheDocument();
    expect(addFilterBtn()).toHaveFocus();
  });

  it("adds a Rating chip from + Filter, sets minRating in the URL, and removes it with x", async () => {
    renderAt("/assets");
    await userEvent.click(addFilterBtn());
    await userEvent.click(screen.getByRole("menuitem", { name: "Rating (at least N stars)" }));

    expect(screen.getByRole("button", { name: "Rating" })).toBeInTheDocument();
    const ratingSelect = screen.getByLabelText("Rating");
    await userEvent.selectOptions(ratingSelect, "4");
    expect(query().get("minRating")).toBe("4");
    expect(screen.getByRole("button", { name: "Rating ≥ 4" })).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Remove rating filter" }));
    expect(query().has("minRating")).toBe(false);
    expect(screen.queryByRole("button", { name: /^Rating/ })).not.toBeInTheDocument();
  });

  it("hides the Video group when Type is Photos", async () => {
    renderAt("/assets?mediaType=photo");
    await userEvent.click(addFilterBtn());
    const menu = screen.getByRole("menu", { name: "Add filter" });
    expect(within(menu).queryByRole("group", { name: "Video" })).not.toBeInTheDocument();
    expect(within(menu).queryByRole("menuitem", { name: "Frame rate" })).not.toBeInTheDocument();
  });

  it("clears active video filters when switching Type to Photos", async () => {
    renderAt("/assets?mediaType=video&fps=24");
    await userEvent.click(within(screen.getByRole("group", { name: "Type" })).getByRole("button", { name: "Photos" }));
    expect(screen.getByText("Video filters removed")).toBeInTheDocument();
    expect(query().has("fps")).toBe(false);
  });

  it("hides Altitude when hasAltitude is false", async () => {
    renderAt("/assets", false);
    await userEvent.click(addFilterBtn());
    const menu = screen.getByRole("menu", { name: "Add filter" });
    await waitFor(() => expect(within(menu).queryByRole("menuitem", { name: /Altitude/ })).not.toBeInTheDocument());
  });

  it("shows Altitude when hasAltitude is true", async () => {
    renderAt("/assets", true);
    await userEvent.click(addFilterBtn());
    const menu = screen.getByRole("menu", { name: "Add filter" });
    expect(await within(menu).findByRole("menuitem", { name: /Altitude/ })).toBeInTheDocument();
  });

  it("keeps the length filters when the type chip is removed", async () => {
    renderAt("/assets?mediaType=video&minDuration=30s&maxDuration=2m");
    await userEvent.click(screen.getByRole("button", { name: "Remove type filter" }));
    expect(query().has("mediaType")).toBe(false);
    expect(query().get("minDuration")).toBe("30s");
    expect(query().get("maxDuration")).toBe("2m");
    expect(chips()).toHaveLength(2);
  });

  it("removes both capture days with one chip", async () => {
    renderAt("/assets?capturedFrom=2020-08-02&capturedTo=2020-08-25");
    expect(screen.getByText("Captured: 2–25 Aug 2020")).toBeInTheDocument();
    expect(addFilterBtn()).toHaveAttribute("aria-expanded", "false");
    await userEvent.click(screen.getByRole("button", { name: "Remove captured filter" }));
    expect(query().has("capturedFrom")).toBe(false);
    expect(query().has("capturedTo")).toBe(false);
  });

  it("clears every filter but keeps the sort with Clear all", async () => {
    renderAt("/assets?q=tram&tag=night&mediaType=video&minDuration=30s&cameraModel=X&includeCompanions=true&sort=name_asc");
    await userEvent.click(screen.getByRole("button", { name: "Clear all" }));
    expect(query().toString()).toBe("sort=name_asc");
    expect(screen.getByLabelText("Search")).toHaveValue("");
    expect(screen.queryByRole("group", { name: "Active filters" })).not.toBeInTheDocument();
  });

  it("offers Clear all only from two filters on", () => {
    renderAt("/assets?minRating=3");
    expect(chips()).toHaveLength(1);
    expect(screen.queryByRole("button", { name: "Clear all" })).not.toBeInTheDocument();
  });

  it("does not let a pending search come back after its chip is removed", async () => {
    renderAt("/assets?q=tram");
    await userEvent.type(screen.getByLabelText("Search"), "s");
    await userEvent.click(screen.getByRole("button", { name: "Remove search filter" }));
    await act(() => new Promise((resolve) => setTimeout(resolve, 400)));
    expect(query().has("q")).toBe(false);
    expect(screen.getByLabelText("Search")).toHaveValue("");
  });

  it("shows a compact date label and opens the popover with focus inside", async () => {
    renderAt("/assets?capturedFrom=2024-06-01&capturedTo=2024-06-30");
    const trigger = screen.getByRole("button", { name: "Jun 2024" });
    await userEvent.click(trigger);
    const dialog = screen.getByRole("dialog", { name: "Date filter" });
    expect(dialog.contains(document.activeElement)).toBe(true);
    expect(within(dialog).getByRole("button", { name: "Captured" })).toHaveAttribute("aria-pressed", "true");
    expect(within(dialog).getByLabelText("From")).toHaveValue("2024-06-01");
    expect(within(dialog).getByLabelText("To")).toHaveValue("2024-06-30");
    expect(within(dialog).getByLabelText("From")).toHaveAttribute("max", "2024-06-30");
    expect(within(dialog).getByLabelText("To")).toHaveAttribute("min", "2024-06-01");
  });

  it("applies the Last 7 days preset to the URL and the button label", async () => {
    renderAt("/assets");
    await userEvent.click(screen.getByRole("button", { name: "Any date" }));
    const expected = presetRange("last7");
    await userEvent.click(screen.getByRole("button", { name: "Last 7 days" }));
    await waitFor(() => {
      expect(query().get("capturedFrom")).toBe(expected.from);
      expect(query().get("capturedTo")).toBe(expected.to);
    });
    expect(screen.getByRole("button", { name: dateButtonLabel("captured", expected.from, expected.to) })).toBeInTheDocument();
  });

  it("moves the range to Added when switching the date field", async () => {
    renderAt("/assets?capturedFrom=2025-01-01&capturedTo=2025-01-31");
    await userEvent.click(screen.getByRole("button", { name: "Jan 2025" }));
    const dialog = screen.getByRole("dialog", { name: "Date filter" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Added" }));
    await waitFor(() => {
      expect(query().has("capturedFrom")).toBe(false);
      expect(query().has("capturedTo")).toBe(false);
      expect(query().get("addedFrom")).toBe("2025-01-01");
      expect(query().get("addedTo")).toBe("2025-01-31");
    });
    expect(screen.getByRole("button", { name: "Added: Jan 2025" })).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Added" })).toHaveAttribute("aria-pressed", "true");
  });

  it("clears both date values and closes on Escape with focus returned", async () => {
    renderAt("/assets?addedFrom=2025-01-01&addedTo=2025-01-31");
    const trigger = screen.getByRole("button", { name: "Added: Jan 2025" });
    await userEvent.click(trigger);
    const dialog = screen.getByRole("dialog", { name: "Date filter" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Clear" }));
    await waitFor(() => {
      expect(query().has("addedFrom")).toBe(false);
      expect(query().has("addedTo")).toBe(false);
    });
    expect(screen.getByRole("button", { name: "Any date" })).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "Date filter" })).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("defaults the popover to Added when only added days are set", async () => {
    renderAt("/assets?addedFrom=2024-06-01&addedTo=2024-06-30");
    await userEvent.click(screen.getByRole("button", { name: "Added: Jun 2024" }));
    const dialog = screen.getByRole("dialog", { name: "Date filter" });
    expect(within(dialog).getByRole("button", { name: "Added" })).toHaveAttribute("aria-pressed", "true");
    expect(within(dialog).getByLabelText("From")).toHaveValue("2024-06-01");
  });

  it("labels a Latest-ingest instant range in local time and defaults to Added", async () => {
    vi.stubEnv("TZ", "America/New_York");
    try {
      renderAt("/assets?addedFrom=2026-03-09T02:30:00Z&addedTo=2026-03-09T03:30:00Z");
      await userEvent.click(screen.getByRole("button", { name: "Added: 8 Mar 2026" }));
      const dialog = screen.getByRole("dialog", { name: "Date filter" });
      expect(within(dialog).getByRole("button", { name: "Added" })).toHaveAttribute("aria-pressed", "true");
      expect(within(dialog).getByLabelText("From")).toHaveValue("2026-03-08");
      expect(within(dialog).getByLabelText("To")).toHaveValue("2026-03-08");
    } finally {
      vi.unstubAllEnvs();
    }
  });

  it("moves the range back to Captured when switching from Added", async () => {
    renderAt("/assets?addedFrom=2025-01-01&addedTo=2025-01-31");
    await userEvent.click(screen.getByRole("button", { name: "Added: Jan 2025" }));
    const dialog = screen.getByRole("dialog", { name: "Date filter" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Captured" }));
    await waitFor(() => {
      expect(query().has("addedFrom")).toBe(false);
      expect(query().has("addedTo")).toBe(false);
      expect(query().get("capturedFrom")).toBe("2025-01-01");
      expect(query().get("capturedTo")).toBe("2025-01-31");
    });
    expect(screen.getByRole("button", { name: "Jan 2025" })).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Captured" })).toHaveAttribute("aria-pressed", "true");
  });
});

describe("AssetListPage frame sets", () => {
  it("badges a set's first frame with its kind and frame count", async () => {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [
        baseAsset({ id: 1, frameSet: { kind: "timelapse", frameCount: 240, foldedCount: 239 } }),
        baseAsset({ id: 2, filePath: "/scratch/pano.jpg", frameSet: { kind: "panorama", frameCount: 12, foldedCount: 11 } }),
        baseAsset({ id: 3, filePath: "/scratch/plain.jpg" }),
      ],
      total: 3,
    });

    renderWithClient(<AssetListPage />);

    expect(await screen.findByText("Timelapse · 240")).toBeInTheDocument();
    expect(screen.getByText("Panorama · 12")).toBeInTheDocument();
    expect(screen.getAllByText(/^(Timelapse|Panorama) · /)).toHaveLength(2);
  });
});

describe("AssetListPage version stacks", () => {
  const original = baseAsset({ id: 1, fileName: "clip.mp4", filePath: "/scratch/clip.mp4", stackCount: 2 });
  const versions = [
    baseAsset({ id: 2, fileName: "clip_edit.mp4", filePath: "/scratch/clip_edit.mp4" }),
    baseAsset({ id: 3, fileName: "clip_export.mp4", filePath: "/scratch/clip_export.mp4" }),
  ];

  function setup() {
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockImplementation(async (params) =>
      params?.stack === false
        ? { assets: [{ ...original, stackCount: 0 }, ...versions], total: 3 }
        : { assets: [original], total: 1 },
    );
    vi.mocked(api.getAssetStack).mockResolvedValue({ assets: versions });
    renderWithClient(<AssetListPage />);
  }

  it("shows a badge and expands the versions as rows", async () => {
    setup();
    const badge = await screen.findByRole("button", { name: "+2 versions of clip.mp4" });
    expect(badge).toHaveTextContent("+2 versions");
    expect(screen.queryByText("/scratch/clip_edit.mp4")).not.toBeInTheDocument();

    await userEvent.click(badge);
    expect(await screen.findByText("/scratch/clip_edit.mp4")).toBeInTheDocument();
    expect(screen.getByText("/scratch/clip_export.mp4")).toBeInTheDocument();
    expect(api.getAssetStack).toHaveBeenCalledWith(1, expect.anything());
    expect(badge).toHaveAttribute("aria-expanded", "true");

    await userEvent.click(badge);
    expect(screen.queryByText("/scratch/clip_edit.mp4")).not.toBeInTheDocument();
  });

  it("offers select all matching for every version, not only the rows", async () => {
    setup();
    await userEvent.click(await screen.findByRole("checkbox", { name: "Select clip.mp4" }));
    expect(await screen.findByRole("button", { name: "Select all 3 matching" })).toBeInTheDocument();
  });

  it("sends stack=false when the toggle is off", async () => {
    setup();
    await screen.findByRole("button", { name: "+2 versions of clip.mp4" });
    await userEvent.click(screen.getByRole("checkbox", { name: "Stack versions" }));
    expect(await screen.findByText("/scratch/clip_edit.mp4")).toBeInTheDocument();
    expect(api.listAssets).toHaveBeenLastCalledWith(expect.objectContaining({ stack: false }));
  });
});

describe("AssetListPage Show on map", () => {
  it("links to /map with active filter params and without page or sort", async () => {
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.0.0",
      map: { enabled: true, tileUrl: "https://tile.openstreetmap.org/{z}/{x}/{y}.png", attribution: "© OpenStreetMap contributors" },
    });
    vi.mocked(api.getAssetFacets).mockResolvedValue({ cameraMakes: [], cameraModels: [], hasAltitude: false });
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: [] });
    vi.mocked(api.listAssets).mockResolvedValue({ assets: [baseAsset({})], total: 1 });

    renderWithClient(
      <AssetListPage />,
      "/assets?capturedFrom=2026-09-01&location=Italy&page=2&sort=name_asc",
    );

    const link = await screen.findByRole("link", { name: "Show on map" });
    const href = link.getAttribute("href") ?? "";
    expect(href).toMatch(/^\/map\?/);
    const qs = new URLSearchParams(href.split("?")[1]);
    expect(qs.get("location")).toBe("Italy");
    expect(qs.get("capturedFrom")).toBeTruthy();
    expect(qs.has("page")).toBe(false);
    expect(qs.has("sort")).toBe(false);
  });
});
