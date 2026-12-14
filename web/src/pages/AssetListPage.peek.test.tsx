import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes, useParams } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import type { Asset, AssetDetail } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    listAssets: vi.fn(),
    getAsset: vi.fn(),
    getAssetPeople: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn().mockResolvedValue({ cameraMakes: [], cameraModels: [] }),
    listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
    listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
    listTags: vi.fn().mockResolvedValue({ tags: [] }),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    streamUrl: vi.fn((id: number) => `/api/v1/assets/${id}/stream`),
    listCollections: vi.fn().mockResolvedValue({ collections: [] }),
    me: vi.fn().mockResolvedValue({ attributionUserId: 0, isAdmin: false }),
  },
}));

function asset(id: number, overrides: Partial<Asset> = {}): Asset {
  return {
    id,
    nodeUuid: `uuid-${id}`,
    filePath: `/scratch/photo${id}.jpg`,
    fileName: `photo${id}.jpg`,
    fileExt: "jpg",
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

const video = (id: number, overrides: Partial<Asset> = {}) =>
  asset(id, { fileName: `clip${id}.mp4`, fileExt: "mp4", displayWidth: 1920, displayHeight: 1080, ...overrides });

const load = vi.fn();

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  window.innerWidth = 1920;
  window.innerHeight = 1080;
  window.localStorage.clear();
  vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(load);
  vi.spyOn(HTMLMediaElement.prototype, "play").mockResolvedValue();
  vi.mocked(api.getAsset).mockReset().mockResolvedValue({} as AssetDetail);
  vi.mocked(api.getAssetPeople).mockReset().mockResolvedValue({ people: [] });
  load.mockClear();
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  window.localStorage.clear();
  Reflect.deleteProperty(navigator, "connection");
});

function DetailRoute() {
  const { id } = useParams();
  return <div>detail page {id}</div>;
}

async function renderPage(
  assets: Asset[],
  view: "grid" | "table" = "grid",
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
) {
  vi.mocked(api.listAssets).mockResolvedValue({ assets, total: assets.length });
  const utils = render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[`/assets?view=${view}&sections=none`]}>
        <Routes>
          <Route path="/assets" element={<AssetListPage />} />
          <Route path="/assets/:id" element={<DetailRoute />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  await screen.findByRole("button", { name: `Preview ${assets[0].fileName}` });
  return utils;
}

const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
const peek = () => screen.queryByTestId("asset-peek");
const media = () => screen.getByTestId("asset-peek-media");
const button = (name: string) => screen.getByRole("button", { name: `Preview ${name}` });
const tile = (name: string) => button(name).closest<HTMLElement>('[data-testid="asset-tile"]')!;
const tileLink = (name: string) => tile(name).querySelector<HTMLAnchorElement>("a")!;
const cell = (name: string) => tile(name).querySelector<HTMLElement>("[data-asset-id]")!;
const thumbnailCell = (name: string) => button(name).closest<HTMLElement>("[data-peek-anchor]")!;
const escape = () => fireEvent.keyDown(document.activeElement!, { key: "Escape" });
const pressP = (target: Element | null = document.activeElement) => fireEvent.keyDown(target!, { key: "p" });

describe("asset peek", () => {
  describe.each(["grid", "table"] as const)("in the %s", (view) => {
    const trigger = (name: string) => (view === "grid" ? tile(name) : thumbnailCell(name));
    const clickTarget = (name: string) => (view === "grid" ? tileLink(name) : thumbnailCell(name));

    it("opens nothing when the pointer rests on a trigger", async () => {
      window.localStorage.setItem("branchdam.assetList.previewOnHover", "true");
      await renderPage([video(1)], view);
      fireEvent.pointerEnter(trigger("clip1.mp4"));
      await advance(1000);
      expect(peek()).not.toBeInTheDocument();
      expect(document.querySelector("video")).toBeNull();
    });

    it("opens on a click, moves to another item, and closes on a second click", async () => {
      await renderPage([video(1), asset(2)], view);
      fireEvent.click(clickTarget("clip1.mp4"), { detail: 1 });
      expect(screen.getByRole("dialog", { name: "Preview of clip1.mp4" })).toHaveFocus();
      const player = document.querySelector("video")!;
      expect(player.getAttribute("src")).toBe("/api/v1/assets/1/stream");

      fireEvent.click(clickTarget("photo2.jpg"), { detail: 1 });
      expect(screen.getAllByRole("dialog")).toHaveLength(1);
      expect(screen.getByRole("dialog", { name: "Preview of photo2.jpg" })).toHaveFocus();
      expect(player).not.toHaveAttribute("src");
      expect(load).toHaveBeenCalled();

      fireEvent.click(clickTarget("photo2.jpg"), { detail: 1 });
      expect(peek()).not.toBeInTheDocument();
      expect(view === "grid" ? cell("photo2.jpg") : button("photo2.jpg")).toHaveFocus();
    });

    it("opens at once from the button and with P, and returns the focus", async () => {
      await renderPage([video(1)], view);
      fireEvent.click(button("clip1.mp4"));
      expect(screen.getByRole("dialog", { name: "Preview of clip1.mp4" })).toHaveFocus();
      fireEvent.click(button("clip1.mp4"));
      expect(peek()).not.toBeInTheDocument();

      const target = view === "grid" ? cell("clip1.mp4") : screen.getByRole("checkbox", { name: "Select clip1.mp4" });
      act(() => target.focus());
      await advance(1000);
      expect(peek()).not.toBeInTheDocument();
      pressP(target);
      expect(peek()).toHaveFocus();
      pressP();
      expect(peek()).not.toBeInTheDocument();
      expect(target).toHaveFocus();
    });
  });

  it("leaves P alone in a text field of a table row", async () => {
    await renderPage([asset(1)], "table");
    const field = document.createElement("input");
    thumbnailCell("photo1.jpg").closest("tr")!.appendChild(field);
    pressP(field);
    expect(peek()).not.toBeInTheDocument();
  });

  it("closes on a click outside, on scroll and on Escape", async () => {
    await renderPage([asset(1)]);
    for (const close of [() => fireEvent.click(document.body), () => fireEvent.scroll(document.body), escape]) {
      fireEvent.click(button("photo1.jpg"));
      fireEvent.click(peek()!);
      fireEvent.scroll(media());
      expect(peek()).toBeInTheDocument();
      close();
      expect(peek()).not.toBeInTheDocument();
    }
  });

  it("closes the peek before Escape clears the grid's selection", async () => {
    await renderPage([asset(1)]);
    fireEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    act(() => cell("photo1.jpg").focus());
    pressP();
    escape();
    expect(peek()).not.toBeInTheDocument();
    expect(cell("photo1.jpg")).toHaveFocus();
    expect(screen.getByRole("checkbox", { name: "Select photo1.jpg" })).toBeChecked();
    escape();
    expect(screen.getByRole("checkbox", { name: "Select photo1.jpg" })).not.toBeChecked();
  });

  it("shows one peek at a time", async () => {
    await renderPage([asset(1), asset(2)]);
    fireEvent.click(button("photo1.jpg"));
    fireEvent.click(button("photo2.jpg"));
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    expect(screen.getByRole("dialog")).toHaveAccessibleName("Preview of photo2.jpg");
  });

  it("navigates on double-click, Enter, and Open details, while modifier-clicks keep link defaults", async () => {
    const { unmount: unmount1 } = await renderPage([asset(1)]);
    for (const init of [{ ctrlKey: true }, { metaKey: true }, { button: 1 }]) {
      const notPrevented = fireEvent.click(tileLink("photo1.jpg"), init);
      expect(notPrevented).toBe(true);
      expect(peek()).not.toBeInTheDocument();
    }
    act(() => cell("photo1.jpg").focus());
    fireEvent.keyDown(cell("photo1.jpg"), { key: "Enter" });
    expect(await screen.findByText("detail page 1")).toBeInTheDocument();
    unmount1();

    const { unmount: unmount2 } = await renderPage([asset(1)]);
    fireEvent.dblClick(tileLink("photo1.jpg"));
    expect(await screen.findByText("detail page 1")).toBeInTheDocument();
    unmount2();

    const { unmount: unmount3 } = await renderPage([asset(1)]);
    fireEvent.click(tileLink("photo1.jpg"), { detail: 1 });
    fireEvent.click(screen.getByRole("link", { name: "Open details" }));
    expect(await screen.findByText("detail page 1")).toBeInTheDocument();
    unmount3();

    await renderPage([asset(1)]);
    fireEvent.click(tileLink("photo1.jpg"));
    expect(peek()).not.toBeInTheDocument();
    expect(await screen.findByText("detail page 1")).toBeInTheDocument();
  });

  it("toggles tiles and range-selects on click once something is selected", async () => {
    await renderPage([asset(1), asset(2), asset(3)]);
    fireEvent.click(screen.getByRole("checkbox", { name: "Select photo1.jpg" }));
    fireEvent.click(tileLink("photo2.jpg"), { detail: 1 });
    expect(peek()).not.toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Select photo2.jpg" })).toBeChecked();

    fireEvent.click(tileLink("photo3.jpg"), { detail: 1, shiftKey: true });
    expect(peek()).not.toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Select photo3.jpg" })).toBeChecked();
  });

  it("keeps the file name link navigating in the table", async () => {
    await renderPage([asset(1)], "table");
    fireEvent.click(screen.getByRole("link", { name: "/scratch/photo1.jpg" }));
    expect(await screen.findByText("detail page 1")).toBeInTheDocument();
  });

  it("is the same size from a tile at either end of the row heights", async () => {
    const sizes: string[] = [];
    const tiles: string[] = [];
    for (const height of ["100", "400"]) {
      window.localStorage.setItem("branchdam.assetList.rowHeight", height);
      const { unmount } = await renderPage([video(1)]);
      tiles.push(tile("clip1.mp4").style.height);
      fireEvent.click(button("clip1.mp4"));
      sizes.push(`${media().style.width} ${media().style.height}`);
      unmount();
    }
    expect(tiles[0]).not.toBe(tiles[1]);
    expect(sizes).toEqual(["960px 540px", "960px 540px"]);
  });

  it("starts a video at the smart match, else 10 % in", async () => {
    await renderPage([video(1, { smartMatch: { score: 0.4, frameMs: 12_000 }, previewNodeId: 9 }), video(2)]);
    for (const [name, src, start] of [
      ["clip1.mp4", "/api/v1/assets/9/stream", 12],
      ["clip2.mp4", "/api/v1/assets/2/stream", 6],
    ] as const) {
      fireEvent.click(button(name));
      const player = document.querySelector("video")!;
      expect(player.getAttribute("src")).toBe(src);
      expect(player).toHaveAttribute("preload", "metadata");
      expect(player.muted).toBe(true);
      expect(player.loop).toBe(true);
      Object.defineProperty(player, "duration", { value: 60 });
      fireEvent.loadedMetadata(player);
      expect(player.currentTime).toBe(start);
      escape();
    }
  });

  it("shows the thumbnail when the video can't play", async () => {
    await renderPage([video(1)]);
    fireEvent.click(button("clip1.mp4"));
    fireEvent.error(document.querySelector("video")!);
    expect(screen.getByRole("img", { name: "clip1.mp4" })).toHaveAttribute("src", "/api/v1/assets/1/thumbnail");
  });

  it("follows a refreshed row and finds the focus a re-rowed tile had", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    await renderPage([video(1)], "grid", client);
    act(() => cell("clip1.mp4").focus());
    pressP();
    const player = document.querySelector("video")!;
    const old = cell("clip1.mp4");

    const wide = [2, 3, 4, 5, 6, 7].map((id) => asset(id, { displayWidth: 9000 }));
    const rows = [...wide, video(1, { rating: "3", fullHash: "new" })];
    vi.mocked(api.listAssets).mockResolvedValue({ assets: rows, total: rows.length });
    await act(() => client.invalidateQueries({ queryKey: ["assets"] }));
    await waitFor(() => expect(peek()).toHaveTextContent("★ 3"));
    expect(document.querySelector("video")).toBe(player);
    expect(old.isConnected).toBe(false);

    escape();
    expect(cell("clip1.mp4")).toHaveFocus();
  });

  it("shows the fields the asset has and fetches it once", async () => {
    vi.mocked(api.getAssetPeople).mockResolvedValue({ people: [{ name: "Anna", source: "user", createdAt: 0 }] });
    await renderPage([
      asset(1, {
        cameraMake: "Sony", cameraModel: "ILCE-7M4", lensModel: "FE 24-70mm", place: "Munich, Germany",
        rating: "4", label: "Red", qualityScore: 81.4, tags: ["a", "b", "c", "d", "e", "f", "g"],
        graphStatus: "NEEDS_REVIEW", companionCount: 2,
      }),
      asset(2, { displayWidth: undefined, displayHeight: undefined }),
    ]);
    fireEvent.click(button("photo1.jpg"));
    await waitFor(() => expect(peek()).toHaveTextContent("Anna"));
    for (const text of [
      "photo1.jpg · Munich, Germany",
      "Sony ILCE-7M4 · FE 24-70mm · 3000×2000 · 2 KB",
      "★ 4 · Red · Quality 81/100 · Anna · a, b, c, d, e +2 · Needs review · 2 companions",
    ]) {
      expect(peek()).toHaveTextContent(text);
    }
    expect(screen.getByRole("link", { name: "Open details" })).toHaveAttribute("href", expect.stringMatching(/^\/assets\/1\?ctx=/));

    vi.mocked(api.getAssetPeople).mockResolvedValue({ people: [] });
    fireEvent.click(button("photo2.jpg"));
    await advance(10);
    expect(peek()).toHaveTextContent("photo2.jpg2 KBOpen details");
    expect(peek()).not.toHaveTextContent("—");

    fireEvent.click(button("photo1.jpg"));
    await advance(10);
    expect(vi.mocked(api.getAsset).mock.calls.map(([id]) => id)).toEqual([1, 2]);
  });
});
