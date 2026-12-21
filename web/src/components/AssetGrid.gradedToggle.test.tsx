import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AssetGrid, { Tile } from "./AssetGrid";
import { GRADED_STORAGE_KEY } from "./GradedVideo";
import type { Asset, DisplayLut } from "../api/types";

const CUBE = [
  "LUT_3D_SIZE 2",
  "0 0 0", "1 0 0", "0 1 0", "1 1 0", "0 0 1", "1 0 1", "0 1 1", "1 1 1",
].join("\n");

let uniq = 0;

function mockGl() {
  const gl = new Proxy({} as Record<string, unknown>, {
    get(target, prop: string) {
      if (prop in target) return target[prop];
      if (/^[A-Z0-9_]+$/.test(prop)) return prop;
      return vi.fn(() => {
        if (prop === "getError") return "NO_ERROR";
        if (prop === "getShaderParameter" || prop === "getProgramParameter") return true;
        if (prop.startsWith("create")) return {};
        return undefined;
      });
    },
  });
  return gl;
}

function videoAsset(id: number, overrides: Partial<Asset> = {}): Asset {
  const lut: DisplayLut = { profile: "dlog_m", camera: "Osmo Pocket 3", etag: `grid-etag-${uniq++}` };
  return {
    id,
    nodeUuid: `uuid-${id}`,
    filePath: `/scratch/clip${id}.mp4`,
    fileName: `clip${id}.mp4`,
    fileExt: ".mp4",
    sizeBytes: 4096,
    indexingStatus: "INDEXED_FULL",
    graphStatus: "UNLINKED",
    lifecycleState: "ACTIVE",
    storageLocationId: 1,
    thumbState: "READY",
    orphanedCompanion: false,
    displayWidth: 1920,
    displayHeight: 1080,
    colorProfile: "D-Log M",
    displayLut: lut,
    ...overrides,
  };
}

function LocationReadout() {
  const loc = useLocation();
  return <div data-testid="location">{loc.pathname}</div>;
}

function renderGrid(asset: Asset) {
  const onToggle = vi.fn();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const utils = render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={["/assets"]}>
        <LocationReadout />
        <Routes>
          <Route
            path="/assets"
            element={
              <AssetGrid
                assets={[asset]}
                rowHeight={180}
                restoreKey="test"
                selectedIds={new Set()}
                selectAllMatching={false}
                canSelect={() => true}
                onToggle={onToggle}
                onSelectRange={vi.fn()}
                onClearSelection={vi.fn()}
                hasMore={false}
                busy={false}
                loadFailed={false}
                onLoadMore={vi.fn()}
                onVisibleChange={vi.fn()}
                onScroll={vi.fn()}
              />
            }
          />
          <Route path="/assets/:id" element={<p>detail page</p>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return { ...utils, onToggle };
}

beforeEach(() => {
  localStorage.clear();
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
    (() => mockGl()) as unknown as HTMLCanvasElement["getContext"],
  );
  vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => {});
  vi.spyOn(console, "debug").mockImplementation(() => {});
  vi.stubGlobal("requestAnimationFrame", vi.fn(() => 1));
  vi.stubGlobal("cancelAnimationFrame", vi.fn());
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => new Response(CUBE, { status: 200 })),
  );
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  localStorage.clear();
});

describe("AssetGrid expanded tile Log/Graded toggle", () => {
  it("switches between Log and Graded without collapsing the tile or navigating", async () => {
    const user = userEvent.setup();
    renderGrid(videoAsset(1));

    const link = screen.getByRole("link", { name: "clip1.mp4" });
    await user.click(link);

    const tile = screen.getByTestId("asset-tile");
    expect(tile).toHaveAttribute("data-expanded", "true");

    const group = await screen.findByRole("group", { name: "Colour" });
    expect(group).toHaveAttribute("data-expanded-control");
    expect(group).toHaveClass("z-[1]");

    const graded = screen.getByRole("button", { name: "Graded" });
    const log = screen.getByRole("button", { name: "Log" });
    expect(graded).toHaveAttribute("aria-pressed", "true");
    expect(log).toHaveAttribute("aria-pressed", "false");

    await user.click(log);
    expect(log).toHaveAttribute("aria-pressed", "true");
    expect(graded).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByTestId("graded-video")).toHaveAttribute("data-graded", "false");
    expect(localStorage.getItem(GRADED_STORAGE_KEY)).toBe("0");
    expect(tile).toHaveAttribute("data-expanded", "true");
    expect(screen.getByTestId("location")).toHaveTextContent("/assets");

    await user.click(graded);
    expect(graded).toHaveAttribute("aria-pressed", "true");
    expect(log).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByTestId("graded-video")).toHaveAttribute("data-graded", "true");
    expect(localStorage.getItem(GRADED_STORAGE_KEY)).toBe("1");
    expect(tile).toHaveAttribute("data-expanded", "true");
    expect(screen.getByTestId("location")).toHaveTextContent("/assets");
  });

  it("does not navigate on a double-click on the toggle", async () => {
    const user = userEvent.setup();
    renderGrid(videoAsset(2));

    await user.click(screen.getByRole("link", { name: "clip2.mp4" }));
    const log = await screen.findByRole("button", { name: "Log" });

    await user.dblClick(log);
    expect(screen.getByTestId("location")).toHaveTextContent("/assets");
    expect(screen.queryByText("detail page")).not.toBeInTheDocument();
    expect(screen.getByTestId("asset-tile")).toHaveAttribute("data-expanded", "true");
  });

  it("does not change selection when clicking the toggle in selection mode", async () => {
    const onToggle = vi.fn();
    const onExpandToggle = vi.fn();
    const asset = videoAsset(3);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={["/assets"]}>
          <LocationReadout />
          <Tile
            asset={asset}
            tile={{ index: 0, width: 320, height: 180 }}
            left={0}
            top={0}
            selected={false}
            selectable={true}
            locked={false}
            selecting={true}
            onToggle={onToggle}
            beforeNavigate={vi.fn()}
            expanded={true}
            onExpandToggle={onExpandToggle}
          />
        </MemoryRouter>
      </QueryClientProvider>,
    );

    const log = await screen.findByRole("button", { name: "Log" });
    fireEvent.click(log);
    await waitFor(() => expect(log).toHaveAttribute("aria-pressed", "true"));
    expect(onToggle).not.toHaveBeenCalled();
    expect(onExpandToggle).not.toHaveBeenCalled();
    expect(screen.getByTestId("location")).toHaveTextContent("/assets");
  });
});
