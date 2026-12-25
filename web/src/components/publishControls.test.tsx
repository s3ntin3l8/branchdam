import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import type { ReactElement } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetPublishPanel from "./AssetPublishPanel";
import BulkPublishActions from "./BulkPublishActions";
import CollectionPublishSwitch from "./CollectionPublishSwitch";
import { api, ApiError } from "../api/client";
import type { Collection } from "../api/types";

vi.mock("../api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../api/client")>()),
  api: {
    me: vi.fn(),
    getAssetPublish: vi.fn(),
    getPublishStatus: vi.fn(),
    setPublishOverrides: vi.fn(),
    previewPublish: vi.fn(),
    setCollectionPublish: vi.fn(),
    updateCollection: vi.fn(),
  },
}));

const COLLECTION: Collection = {
  id: 4,
  name: "Phone photos",
  query: { origin: "mobile" },
  shared: true,
  publishEnabled: false,
  ownerUserId: 7,
  ownerName: "me",
  createdAt: 1,
  updatedAt: 1,
  queryValid: true,
  includedCount: 0,
  excludedCount: 0,
};

function renderWithClient(ui: ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const asAdmin = (isAdmin: boolean) => vi.mocked(api.me).mockResolvedValue({ authenticated: true, isAdmin } as never);

beforeEach(() => {
  vi.clearAllMocks();
  asAdmin(true);
  vi.mocked(api.getPublishStatus).mockResolvedValue({ enabled: false } as never);
  vi.mocked(api.getAssetPublish).mockResolvedValue({
    nodeId: 1,
    state: "published",
    reason: "rule",
    rules: [{ id: 4, name: "Phone photos" }],
    choice: "",
    pinned: false,
    awaitingExport: false,
    outdated: false,
  });
  vi.mocked(api.previewPublish).mockResolvedValue({ toPublish: 142, toUnpublish: 3, byReason: {}, token: "t1" });
  vi.mocked(api.setCollectionPublish).mockResolvedValue(COLLECTION);
  vi.mocked(api.updateCollection).mockResolvedValue(COLLECTION);
});

describe("CollectionPublishSwitch", () => {
  const open = async () => {
    const user = userEvent.setup();
    renderWithClient(<CollectionPublishSwitch collection={COLLECTION} isOwner />);
    await user.click(screen.getByRole("switch", { name: "Publish to Immich" }));
    expect(await screen.findByText("142 files will appear in Immich, 3 will be removed.")).toBeInTheDocument();
    return user;
  };

  it("saves nothing without the confirmation", async () => {
    const user = await open();
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(api.setCollectionPublish).not.toHaveBeenCalled();
    expect(api.updateCollection).not.toHaveBeenCalled();
  });

  it("suggests photos only and saves that before applying the preview", async () => {
    const user = await open();
    expect(api.previewPublish).toHaveBeenCalledWith({
      collectionId: 4,
      enabled: true,
      query: { origin: "mobile", mediaType: "photo" },
    });
    await user.click(screen.getByRole("button", { name: "Publish" }));
    expect(api.updateCollection).toHaveBeenCalledWith(4, {
      name: "Phone photos",
      query: { origin: "mobile", mediaType: "photo" },
      shared: true,
    });
    expect(api.setCollectionPublish).toHaveBeenCalledWith(4, { enabled: true, token: "t1" });
  });

  it("puts the filters back when publishing fails", async () => {
    vi.mocked(api.setCollectionPublish).mockRejectedValueOnce(new ApiError(500, "boom"));
    const user = await open();
    await user.click(screen.getByRole("button", { name: "Publish" }));
    expect(await screen.findByText(/Could not apply/)).toBeInTheDocument();
    expect(api.updateCollection).toHaveBeenLastCalledWith(4, {
      name: "Phone photos",
      query: { origin: "mobile" },
      shared: true,
    });
  });

  it("previews again after a 409 and says the library changed", async () => {
    vi.mocked(api.setCollectionPublish).mockRejectedValueOnce(new ApiError(409, "changed"));
    const user = await open();
    await user.click(screen.getByRole("checkbox", { name: /Photos only/ }));
    expect(await screen.findByText("142 files will appear in Immich, 3 will be removed.")).toBeInTheDocument();
    vi.mocked(api.previewPublish).mockResolvedValue({ toPublish: 143, toUnpublish: 0, byReason: {}, token: "t2" });
    await user.click(screen.getByRole("button", { name: "Publish" }));
    expect(await screen.findByText(/library changed since the preview/)).toBeInTheDocument();
    expect(await screen.findByText("143 files will appear in Immich, 0 will be removed.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Publish" }));
    expect(api.setCollectionPublish).toHaveBeenLastCalledWith(4, { enabled: true, token: "t2" });
  });
});

describe("publish controls", () => {
  it("shows the reason, the actions and that publishing is off", async () => {
    renderWithClient(<AssetPublishPanel assetId={1} publishState={undefined} />);
    expect(await screen.findByText("Published by the collection Phone photos")).toBeInTheDocument();
    expect(await screen.findByText(/Publishing is off/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Clear choice" })).toBeDisabled();
    await userEvent.setup().click(screen.getByRole("button", { name: "Unpublish" }));
    expect(api.setPublishOverrides).toHaveBeenCalledWith({ ids: [1], action: "unpublish" });
  });

  it("says why a RAW is awaiting export", async () => {
    vi.mocked(api.getAssetPublish).mockResolvedValue({
      nodeId: 1,
      state: "not_published",
      reason: "awaiting_export",
      rules: [],
      choice: "",
      pinned: false,
      awaitingExport: true,
      outdated: false,
      detail: "awaiting export: the RAW has no embedded preview",
    });
    renderWithClient(<AssetPublishPanel assetId={1} publishState={undefined} />);
    expect(await screen.findByText("Awaiting export: the RAW has no embedded preview")).toBeInTheDocument();
    // The RAW reason already says it; the edit line would repeat it.
    expect(screen.queryByText(/this file has edits/)).not.toBeInTheDocument();
  });

  it.each([
    [{ awaitingExport: true, outdated: false }, /^Awaiting export:/],
    [{ awaitingExport: false, outdated: true }, /^Outdated:/],
  ])("shows the edit state %o", async (state, line) => {
    vi.mocked(api.getAssetPublish).mockResolvedValue({
      nodeId: 1, state: "published", reason: "rule", rules: [], choice: "", pinned: false, ...state,
    });
    renderWithClient(<AssetPublishPanel assetId={1} publishState={undefined} />);
    expect(await screen.findByText(line)).toBeInTheDocument();
  });

  it("shows a non-admin the state and no controls", async () => {
    asAdmin(false);
    renderWithClient(
      <>
        <AssetPublishPanel assetId={1} publishState="yes" />
        <BulkPublishActions selectAllMatching={false} selectedIds={[1]} currentFilter={{}} count={1} />
      </>,
    );
    expect(await screen.findByText("Published to Immich")).toBeInTheDocument();
    await vi.waitFor(() => expect(api.me).toHaveBeenCalled());
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    expect(api.getAssetPublish).not.toHaveBeenCalled();
  });

  it("publishes a selection only after confirming", async () => {
    vi.mocked(api.setPublishOverrides).mockResolvedValue({ total: 2, succeeded: 2, hasMore: false } as never);
    const user = userEvent.setup();
    renderWithClient(<BulkPublishActions selectAllMatching={false} selectedIds={[1, 2]} currentFilter={{}} count={2} />);
    await user.click(await screen.findByRole("button", { name: "Publish" }));
    expect(api.setPublishOverrides).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Confirm" }));
    expect(await screen.findByText("Updated 2 of 2 assets.")).toBeInTheDocument();
    expect(api.setPublishOverrides).toHaveBeenCalledWith({ ids: [1, 2], action: "publish" });
  });
});
