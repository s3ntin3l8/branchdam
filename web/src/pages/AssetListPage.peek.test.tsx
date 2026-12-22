import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes, useParams } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetListPage from "./AssetListPage";
import { api } from "../api/client";
import { mockAssetFacets } from "../test/assetFacets";
import type { Asset, AssetDetail } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    listAssets: vi.fn(),
    getAsset: vi.fn(),
    getAssetPeople: vi.fn(),
    listPeople: vi.fn().mockResolvedValue({ people: [] }),
    getSmartSearchStatus: vi.fn().mockResolvedValue({ enabled: false, configured: false }),
    getAssetFacets: vi.fn(),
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
  vi.mocked(api.getAssetFacets).mockResolvedValue(mockAssetFacets());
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
  view: "grid" | "table" = "table",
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
const thumbnailCell = (name: string) => button(name).closest<HTMLElement>("[data-peek-anchor]")!;
const checkbox = (name: string) => screen.getByRole("checkbox", { name: `Select ${name}` });
const escape = () => fireEvent.keyDown(document.activeElement!, { key: "Escape" });
const pressP = (target: Element | null = document.activeElement) => fireEvent.keyDown(target!, { key: "p" });

describe("asset peek", () => {
  // The grid has no popover: it expands the tile (AssetListPage.expand.test.tsx).
  it("opens nothing when the pointer rests on a thumbnail", async () => {
    window.localStorage.setItem("branchdam.assetList.previewOnHover", "true");
    await renderPage([video(1)]);
    fireEvent.pointerEnter(thumbnailCell("clip1.mp4"));
    await advance(1000);
    expect(peek()).not.toBeInTheDocument();
    expect(document.querySelector("video")).toBeNull();
  });

  it("opens on a click, moves to another item, and closes on a second click", async () => {
    await renderPage([video(1), asset(2)]);
    fireEvent.click(thumbnailCell("clip1.mp4"), { detail: 1 });
    expect(screen.getByRole("dialog", { name: "Preview of clip1.mp4" })).toHaveFocus();
    const player = document.querySelector("video")!;
    expect(player.getAttribute("src")).toBe("/api/v1/assets/1/stream");

    fireEvent.click(thumbnailCell("photo2.jpg"), { detail: 1 });
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    expect(screen.getByRole("dialog", { name: "Preview of photo2.jpg" })).toHaveFocus();
    expect(player).not.toHaveAttribute("src");
    expect(load).toHaveBeenCalled();

    fireEvent.click(thumbnailCell("photo2.jpg"), { detail: 1 });
    expect(peek()).not.toBeInTheDocument();
    expect(button("photo2.jpg")).toHaveFocus();
  });

  it("opens at once from the button and with P, and returns the focus", async () => {
    await renderPage([video(1)]);
    fireEvent.click(button("clip1.mp4"));
    expect(screen.getByRole("dialog", { name: "Preview of clip1.mp4" })).toHaveFocus();
    fireEvent.click(button("clip1.mp4"));
    expect(peek()).not.toBeInTheDocument();

    const target = checkbox("clip1.mp4");
    act(() => target.focus());
    await advance(1000);
    expect(peek()).not.toBeInTheDocument();
    pressP(target);
    expect(peek()).toHaveFocus();
    pressP();
    expect(peek()).not.toBeInTheDocument();
    expect(target).toHaveFocus();
  });

  it("leaves P alone in a text field of a table row", async () => {
    await renderPage([asset(1)], "table");
    const field = document.createElement("input");
    thumbnailCell("photo1.jpg").closest("tr")!.appendChild(field);
    pressP(field);
    expect(peek()).not.toBeInTheDocument();
  });

  it("follows a refreshed row", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    await renderPage([video(1)], "table", client);
    fireEvent.click(button("clip1.mp4"));
    const player = document.querySelector("video")!;
    const rows = [video(1, { rating: "3", fullHash: "new" })];
    vi.mocked(api.listAssets).mockResolvedValue({ assets: rows, total: 1 });
    await act(() => client.invalidateQueries({ queryKey: ["assets"] }));
    await waitFor(() => expect(peek()).toHaveTextContent("★ 3"));
    expect(document.querySelector("video")).toBe(player);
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

  it("shows one peek at a time", async () => {
    await renderPage([asset(1), asset(2)]);
    fireEvent.click(button("photo1.jpg"));
    fireEvent.click(button("photo2.jpg"));
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    expect(screen.getByRole("dialog")).toHaveAccessibleName("Preview of photo2.jpg");
  });

  it("keeps the file name link navigating in the table", async () => {
    await renderPage([asset(1)], "table");
    fireEvent.click(screen.getByRole("link", { name: "/scratch/photo1.jpg" }));
    expect(await screen.findByText("detail page 1")).toBeInTheDocument();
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
    expect(within(media()).getByRole("img", { name: "clip1.mp4" })).toHaveAttribute("src", "/api/v1/assets/1/thumbnail");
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
