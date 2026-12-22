import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import type { Asset, AssetField, Me } from "../api/types";
import { ASSET_COLUMNS_STORAGE_KEY } from "../hooks/useAssetColumns";

vi.mock("../api/client", () => ({
  api: {
    config: vi.fn().mockResolvedValue({}),
    listAssets: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn(),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [{ tag: "travel", count: 2 }] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    getAssetMetadata: vi.fn().mockResolvedValue({ metadata: [] }),
    me: vi.fn(),
    putAssetField: vi.fn(),
    addAssetTag: vi.fn(),
    deleteAssetTag: vi.fn(),
  },
}));

const clip: Asset = {
  id: 7,
  nodeUuid: "uuid-7",
  filePath: "/scratch/DJI_0042.MP4",
  fileName: "DJI_0042.MP4",
  fileExt: ".mp4",
  sizeBytes: 2048,
  indexingStatus: "INDEXED_FULL",
  graphStatus: "UNLINKED",
  lifecycleState: "ACTIVE",
  storageLocationId: 1,
  thumbState: "READY",
  orphanedCompanion: false,
  durationSeconds: 83.5,
  rating: "1",
  label: "Red",
  tags: ["drone", "sunset"],
  place: "Munich, Germany",
  width: 3840,
  height: 2160,
  fps: 29.97,
};

function show(columns: string[] = []) {
  localStorage.setItem(ASSET_COLUMNS_STORAGE_KEY, JSON.stringify({ visible: columns, hidden: [] }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <AssetListPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

// The server's list, which writes change and refetches read.
let listed: Asset;

beforeEach(() => {
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
  vi.clearAllMocks();
  localStorage.clear();
  listed = { ...clip };
  vi.mocked(api.listAssets).mockImplementation(async () => ({ assets: [listed], total: 1 }));
  vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false } as Me);
});

const star = (n: number) => screen.findByRole("button", { name: `Rate DJI_0042.MP4 ${n} ${n === 1 ? "star" : "stars"}` });

describe("AssetListPage columns with inline editing", () => {
  it("shows duration by default and the other new columns once enabled", async () => {
    show(["place", "resolution", "frameRate"]);
    expect(await screen.findByRole("cell", { name: "1:23" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "Munich, Germany" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "3840×2160" })).toBeInTheDocument();
    expect(screen.getByRole("cell", { name: "29.97 fps" })).toBeInTheDocument();
    expect(screen.queryByText("drone")).not.toBeInTheDocument();
  });

  it("shows the tag chips once Tags is enabled", async () => {
    show();
    await screen.findByText("/scratch/DJI_0042.MP4");
    await userEvent.click(screen.getByRole("button", { name: "Columns" }));
    await userEvent.click(screen.getByRole("checkbox", { name: "Tags" }));
    expect(screen.getByText("drone")).toBeInTheDocument();
    expect(screen.getByText("sunset")).toBeInTheDocument();
  });

  it("renders the clicked rating before the server answers", async () => {
    let answer!: (field: AssetField) => void;
    vi.mocked(api.putAssetField).mockReturnValue(new Promise((resolve) => (answer = resolve)));
    show();
    await userEvent.click(await star(3));
    expect(api.putAssetField).toHaveBeenCalledWith(7, "rating", "3");
    await waitFor(async () => expect(await star(3)).toHaveAttribute("aria-pressed", "true"));
    listed = { ...listed, rating: "3" };
    await act(async () => {
      answer({ field: "rating", effective: { value: "3", source: "user", updatedAt: 0 }, sources: [] });
    });
    expect(await star(3)).toHaveAttribute("aria-pressed", "true");
  });

  it("clears the rating when the current star is clicked", async () => {
    vi.mocked(api.putAssetField).mockReturnValue(new Promise(() => {}));
    show();
    await userEvent.click(await star(1));
    expect(api.putAssetField).toHaveBeenCalledWith(7, "rating", "0");
  });

  it("rolls a failed write back and says so", async () => {
    vi.mocked(api.putAssetField).mockRejectedValue(new Error("boom"));
    show();
    await userEvent.click(await star(3));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not set the rating of DJI_0042.MP4: boom");
    await waitFor(async () => expect(await star(1)).toHaveAttribute("aria-pressed", "true"));
    expect(await star(3)).toHaveAttribute("aria-pressed", "false");
  });

  it("sets the colour label from the menu", async () => {
    vi.mocked(api.putAssetField).mockReturnValue(new Promise(() => {}));
    show(["label"]);
    const menu = await screen.findByRole("combobox", { name: "Label for DJI_0042.MP4" });
    await userEvent.selectOptions(menu, "Blue");
    expect(api.putAssetField).toHaveBeenCalledWith(7, "label", "Blue");
    await waitFor(() => expect(menu).toHaveValue("Blue"));
  });

  it("writes a label stepped to from the keyboard once, on leaving the menu", async () => {
    vi.mocked(api.putAssetField).mockReturnValue(new Promise(() => {}));
    show(["label"]);
    const menu = await screen.findByRole("combobox", { name: "Label for DJI_0042.MP4" });
    for (const value of ["Yellow", "Green"]) {
      fireEvent.keyDown(menu, { key: "ArrowDown" });
      fireEvent.change(menu, { target: { value } });
    }
    expect(menu).toHaveValue("Green");
    expect(api.putAssetField).not.toHaveBeenCalled();
    fireEvent.blur(menu);
    await waitFor(() => expect(api.putAssetField).toHaveBeenCalledWith(7, "label", "Green"));
    expect(api.putAssetField).toHaveBeenCalledTimes(1);
  });

  it("lets a pointer pick replace a label stepped to from the keyboard", async () => {
    vi.mocked(api.putAssetField).mockReturnValue(new Promise(() => {}));
    show(["label"]);
    const menu = await screen.findByRole("combobox", { name: "Label for DJI_0042.MP4" });
    fireEvent.keyDown(menu, { key: "ArrowDown" });
    fireEvent.change(menu, { target: { value: "Yellow" } });
    fireEvent.pointerDown(menu);
    fireEvent.change(menu, { target: { value: "Blue" } });
    fireEvent.blur(menu);
    await waitFor(() => expect(menu).toHaveValue("Blue"));
    expect(api.putAssetField).toHaveBeenCalledTimes(1);
    expect(api.putAssetField).toHaveBeenCalledWith(7, "label", "Blue");
  });

  it("removes a tag chip", async () => {
    vi.mocked(api.deleteAssetTag).mockImplementation(async () => {
      listed = { ...listed, tags: ["sunset"] };
      return { ok: true };
    });
    show(["tags"]);
    await userEvent.click(await screen.findByRole("button", { name: "Remove tag drone from DJI_0042.MP4" }));
    expect(api.deleteAssetTag).toHaveBeenCalledWith(7, "drone");
    await waitFor(() => expect(screen.queryByText("drone")).not.toBeInTheDocument());
    expect(screen.getByRole("button", { name: "Add tag to DJI_0042.MP4" })).toHaveFocus();
  });

  it("adds a tag with suggestions, from the keyboard", async () => {
    vi.mocked(api.addAssetTag).mockReturnValue(new Promise(() => {}));
    show(["tags"]);
    const plus = await screen.findByRole("button", { name: "Add tag to DJI_0042.MP4" });
    plus.focus();
    await userEvent.keyboard("{Enter}");
    const input = screen.getByLabelText("New tag for DJI_0042.MP4");
    expect(input).toHaveAttribute("list", "asset-tag-suggestions");
    await userEvent.type(input, "travel{Enter}");
    expect(api.addAssetTag).toHaveBeenCalledWith(7, "travel");
    expect(await screen.findByRole("button", { name: "Remove tag travel from DJI_0042.MP4" })).toBeInTheDocument();
  });

  it("offers no editors to a read-only caller", async () => {
    vi.mocked(api.me).mockResolvedValue({ kind: "user", authenticated: false, isAdmin: false } as Me);
    show(["label", "tags"]);
    expect(await screen.findByRole("img", { name: "1 of 5 stars" })).toBeInTheDocument();
    await waitFor(() => expect(api.me).toHaveBeenCalled());
    expect(screen.getByText("drone")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Rate / })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Remove tag|^Add tag/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("combobox", { name: /^Label for/ })).not.toBeInTheDocument();
  });
});
