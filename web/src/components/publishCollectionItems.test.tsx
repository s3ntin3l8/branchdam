import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import type { ReactElement } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AddToCollectionButton from "./AddToCollectionButton";
import BulkSelectionBar from "./BulkSelectionBar";
import { api, ApiError } from "../api/client";
import type { Collection } from "../api/types";

vi.mock("../api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../api/client")>()),
  api: {
    me: vi.fn(),
    listCollections: vi.fn(),
    getPublishStatus: vi.fn(),
    previewPublish: vi.fn(),
    updateCollectionItems: vi.fn(),
  },
}));

const PUBLISHING: Collection = {
  id: 4,
  name: "Phone photos",
  query: {},
  shared: true,
  publishEnabled: true,
  ownerUserId: 7,
  ownerName: "me",
  createdAt: 1,
  updatedAt: 1,
  queryValid: true,
  includedCount: 1,
  excludedCount: 0,
};

function renderWithClient(ui: ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const asAdmin = (isAdmin: boolean) =>
  vi.mocked(api.me).mockResolvedValue({ authenticated: true, isAdmin, attributionUserId: 7 } as never);

const preview = (toPublish: number, token: string) => ({ toPublish, toUnpublish: 0, byReason: {}, token });

beforeEach(() => {
  vi.resetAllMocks();
  asAdmin(true);
  vi.mocked(api.listCollections).mockResolvedValue({ collections: [PUBLISHING] });
  vi.mocked(api.getPublishStatus).mockResolvedValue({ enabled: true } as never);
  vi.mocked(api.previewPublish).mockResolvedValue(preview(2, "t1"));
  vi.mocked(api.updateCollectionItems).mockResolvedValue(PUBLISHING);
});

const openAdd = async (ids: number[]) => {
  const user = userEvent.setup();
  renderWithClient(<AddToCollectionButton resolveIds={async () => ids} />);
  await user.click(screen.getByRole("button", { name: "Add to collection…" }));
  await user.selectOptions(await screen.findByRole("combobox", { name: "Collection" }), await screen.findByRole("option", { name: "Phone photos" }));
  await user.click(screen.getByRole("button", { name: "Add" }));
  return user;
};

describe("adding to a publishing collection", () => {
  it("saves nothing without the confirmation", async () => {
    const user = await openAdd([11, 12]);
    expect(await screen.findByText("2 files will appear in Immich, 0 will be removed.")).toBeInTheDocument();
    expect(api.previewPublish).toHaveBeenCalledWith({ collectionId: 4, add: [11, 12] });
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(api.updateCollectionItems).not.toHaveBeenCalled();
    expect(screen.getByRole("combobox", { name: "Collection" })).toHaveValue("4");
  });

  it("previews again on a 409 and sends the new token", async () => {
    vi.mocked(api.previewPublish).mockResolvedValueOnce(preview(2, "t1")).mockResolvedValue(preview(1, "t2"));
    vi.mocked(api.updateCollectionItems).mockRejectedValueOnce(new ApiError(409, "changed"));
    const user = await openAdd([11, 12]);
    await screen.findByText("2 files will appear in Immich, 0 will be removed.");
    await user.click(screen.getByRole("button", { name: "Add" }));
    expect(await screen.findByText("1 file will appear in Immich, 0 will be removed.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Add" }));
    expect(await screen.findByText("Included 2 assets in Phone photos.")).toBeInTheDocument();
    expect(vi.mocked(api.updateCollectionItems).mock.calls).toEqual([
      [4, { add: [11, 12], token: "t1" }],
      [4, { add: [11, 12], token: "t2" }],
    ]);
  });

  it("refuses more than one request's worth", async () => {
    await openAdd(Array.from({ length: 501 }, (_, i) => i + 1));
    expect(await screen.findByRole("alert")).toHaveTextContent("at most 500 assets at a time");
    expect(api.previewPublish).not.toHaveBeenCalled();
    expect(api.updateCollectionItems).not.toHaveBeenCalled();
  });

  it("is not offered to a non-admin", async () => {
    asAdmin(false);
    vi.mocked(api.listCollections).mockResolvedValue({
      collections: [PUBLISHING, { ...PUBLISHING, id: 5, name: "Plain", publishEnabled: false }],
    });
    const user = userEvent.setup();
    renderWithClient(<AddToCollectionButton resolveIds={async () => [11]} />);
    await user.click(screen.getByRole("button", { name: "Add to collection…" }));
    expect(await screen.findByRole("option", { name: "Plain" })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: "Phone photos" })).not.toBeInTheDocument();
  });
});

describe("removing from a publishing collection", () => {
  const onRemoved = vi.fn();
  const bar = (publishEnabled: boolean) => (
    <BulkSelectionBar
      selectedCount={1}
      totalMatching={1}
      selectedIds={[11]}
      selectAllMatching={false}
      resolveMatchingIds={async () => []}
      currentFilter={{}}
      collectionLoading={false}
      batchError={null}
      writableCollection={{ ...PUBLISHING, publishEnabled }}
      onRemoveFromCollection={onRemoved}
      onSelectAllMatching={() => {}}
      onClearSelection={() => {}}
      onTrashSelected={() => {}}
    />
  );

  it("saves only on confirmation, with the preview's token", async () => {
    const user = userEvent.setup();
    renderWithClient(bar(true));
    const open = await screen.findByRole("button", { name: "Remove from Phone photos" });
    await user.click(open);
    await screen.findByText("2 files will appear in Immich, 0 will be removed.");
    expect(api.previewPublish).toHaveBeenCalledWith({ collectionId: 4, remove: [11] });
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(api.updateCollectionItems).not.toHaveBeenCalled();

    await user.click(open);
    await screen.findByText("2 files will appear in Immich, 0 will be removed.");
    await user.click(screen.getByRole("button", { name: "Remove" }));
    expect(api.updateCollectionItems).toHaveBeenCalledWith(4, { remove: [11], token: "t1" });
    expect(onRemoved).toHaveBeenCalledOnce();
  });

  it("is not offered to a non-admin", async () => {
    asAdmin(false);
    renderWithClient(bar(true));
    // The picker's options show up only once the user is known.
    await userEvent.click(screen.getByRole("button", { name: "Add to collection…" }));
    await vi.waitFor(() => expect(screen.getByRole("combobox", { name: "Collection" })).toBeEnabled());
    expect(screen.queryByRole("button", { name: "Remove from Phone photos" })).not.toBeInTheDocument();
  });
});
