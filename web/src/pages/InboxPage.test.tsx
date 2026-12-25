import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import InboxPage from "./InboxPage";
import type { InboxItem, ListInboxResponse, Me } from "../api/types";

const meMock = vi.fn<() => Promise<Me>>();
const listInboxMock = vi.fn<() => Promise<ListInboxResponse>>();
const fileMock = vi.fn<(id: number, body: unknown) => Promise<unknown>>();
const dismissMock = vi.fn<(id: number) => Promise<unknown>>();
const retryMock = vi.fn<(id: number) => Promise<unknown>>();

const asset = (id: number, fileName: string) => ({
  id,
  nodeUuid: `uuid-${id}`,
  fileName,
  filePath: `/archive/${fileName}`,
  thumbState: "UNSUPPORTED",
});

vi.mock("../api/client", () => ({
  api: {
    me: () => meMock(),
    listInbox: () => listInboxMock(),
    listPairings: () => Promise.resolve({ pairings: [{ agentId: "phone-1", friendlyLabel: "Anna's Pixel" }], total: 1 }),
    getAsset: (id: number) => Promise.resolve(asset(id, "IMG_1.jpg")),
    listAssets: () => Promise.resolve({ assets: [asset(77, "IMG_9.jpg")], total: 1 }),
    thumbnailUrl: () => "",
    fileInboxItem: (id: number, body: unknown) => fileMock(id, body),
    dismissInboxItem: (id: number) => dismissMock(id),
    retryInboxItem: (id: number) => retryMock(id),
  },
}));

function item(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: 5,
    fileName: "clip.mp4",
    path: "/inbox/clip.mp4",
    originKind: "share",
    sizeBytes: 2048,
    state: "HELD",
    reason: "several_matches",
    candidates: [{ nodeId: 11, fileName: "IMG_1.jpg", filePath: "/archive/IMG_1.jpg" }],
    createdAt: 1700000000,
    updatedAt: 1700000000,
    ...overrides,
  };
}

function renderPage(items: InboxItem[], { configured = true, path = "/inbox" } = {}) {
  listInboxMock.mockResolvedValue({ items, configured });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[path]}>
        <InboxPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("InboxPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    meMock.mockResolvedValue({ kind: "user", authenticated: true, isAdmin: true } as Me);
    fileMock.mockResolvedValue({});
    dismissMock.mockResolvedValue({});
    retryMock.mockResolvedValue({});
  });

  it("shows why a file is held and files it with a suggested original", async () => {
    renderPage([item({ agentId: "phone-1" })]);
    expect(await screen.findByText("More than one file could be the original.")).toBeInTheDocument();
    expect(await screen.findByText(/From Anna's Pixel/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Use as original: IMG_1.jpg" }));
    await waitFor(() => expect(fileMock).toHaveBeenCalledWith(5, { as: "edit", originalId: 11 }));
  });

  it("files it with a searched original", async () => {
    renderPage([item({ reason: "no_match", candidates: undefined })]);
    await userEvent.click(await screen.findByRole("button", { name: "Search for the original…" }));
    await userEvent.click(await screen.findByText("IMG_9.jpg"));
    await waitFor(() => expect(fileMock).toHaveBeenCalledWith(5, { as: "edit", originalId: 77 }));
  });

  it("files a video as a final", async () => {
    renderPage([item()]);
    await userEvent.click(await screen.findByRole("button", { name: "This is a final" }));
    await waitFor(() => expect(fileMock).toHaveBeenCalledWith(5, { as: "final", originalId: undefined }));
  });

  it("offers no final for a photo", async () => {
    renderPage([item({ fileName: "a.jpg" })]);
    await screen.findByRole("button", { name: "Dismiss" });
    expect(screen.queryByRole("button", { name: "This is a final" })).not.toBeInTheDocument();
  });

  it("shows a server error on the item", async () => {
    fileMock.mockRejectedValue(new Error("the archive already holds this file"));
    renderPage([item()]);
    await userEvent.click(await screen.findByRole("button", { name: "This is a final" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("the archive already holds this file");
  });

  it("dismisses and retries", async () => {
    renderPage([item()]);
    await userEvent.click(await screen.findByRole("button", { name: "Dismiss" }));
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(retryMock).toHaveBeenCalledWith(5));
    expect(dismissMock).toHaveBeenCalledWith(5);
  });

  it("links a filed file to its asset under the Filed tab", async () => {
    renderPage([item(), item({ id: 6, state: "FILED", reason: "edit", filedNodeId: 42, fileName: "done.jpg" })]);
    await userEvent.click(await screen.findByRole("button", { name: "Filed (1)" }));
    expect(screen.getByRole("link", { name: "Open the asset" })).toHaveAttribute("href", "/assets/42");
    expect(screen.queryByText("clip.mp4")).not.toBeInTheDocument();
  });

  it("explains the setup without an inbox location", async () => {
    renderPage([], { configured: false });
    expect(await screen.findByText("No inbox is set up")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Read how to set up the inbox" })).toBeInTheDocument();
  });

  it("shows a non-admin nothing of the inbox", async () => {
    meMock.mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false } as Me);
    renderPage([item()]);
    expect(await screen.findByText("The inbox is managed by an administrator.")).toBeInTheDocument();
    expect(listInboxMock).not.toHaveBeenCalled();
  });
});
