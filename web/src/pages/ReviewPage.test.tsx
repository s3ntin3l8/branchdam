import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import ReviewPage from "./ReviewPage";
import type { Me, RetireActionsRequest, RetireActionsResponse, RetireCandidate } from "../api/types";

const meMock = vi.fn<() => Promise<Me>>();
const listMock = vi.fn();
const statusMock = vi.fn();
const actionMock = vi.fn<(body: RetireActionsRequest) => Promise<RetireActionsResponse>>();

vi.mock("../api/client", () => ({
  api: {
    me: () => meMock(),
    listRetire: () => listMock(),
    runRetireActions: (body: RetireActionsRequest) => actionMock(body),
    getPublishStatus: () => statusMock(),
    listPairings: () => Promise.resolve({ pairings: [{ agentId: "phone-1", friendlyLabel: "Anna's Pixel" }], total: 1 }),
    getAsset: (id: number) =>
      Promise.resolve({
        id,
        fileName: `asset-${id}.mp4`,
        filePath: `/archive/asset-${id}.mp4`,
        fileExt: ".mp4",
        thumbState: "UNSUPPORTED",
      }),
    thumbnailUrl: () => "",
  },
}));

function candidate(id: number, overrides: Partial<RetireCandidate> = {}): RetireCandidate {
  return {
    id,
    nodeId: id + 100,
    fileName: `file-${id}.jpg`,
    filePath: `/archive/file-${id}.jpg`,
    trigger: "REJECTED",
    state: "OPEN",
    finalNodeIds: [],
    agentIds: [],
    usedInFinal: false,
    createdAt: 1,
    updatedAt: 1,
    ...overrides,
  };
}

const DELETE_AFTER = 1800000000;

function answer(body: RetireActionsRequest, failed: Record<number, string> = {}): RetireActionsResponse {
  const results = body.ids.map((id) => (failed[id] ? { id, ok: false, error: failed[id] } : { id, ok: true }));
  const bad = results.filter((r) => !r.ok).length;
  return {
    succeeded: results.length - bad,
    failed: bad,
    results,
    ...(body.action === "trash" && { trash: { files: 3, bytes: 2048, deleteAfter: DELETE_AFTER } }),
  };
}

function renderPage(items: RetireCandidate[], path = "/review") {
  listMock.mockResolvedValue({ items, hasMore: false });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[path]}>
        <ReviewPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const actionNames = () =>
  within(screen.getByRole("group", { name: "Actions" }))
    .getAllByRole("button")
    .map((b) => b.textContent)
    .filter((t) => t !== "Select all");

const button = (name: string) => screen.getByRole("button", { name });
const cell = (name: string) => screen.getByRole("link", { name }).closest<HTMLElement>('[role="gridcell"]')!;
const findCell = async (name: string) => {
  await screen.findByRole("link", { name });
  return cell(name);
};

describe("ReviewPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    meMock.mockResolvedValue({ kind: "user", authenticated: true, isAdmin: true } as Me);
    statusMock.mockResolvedValue({ enabled: true });
    actionMock.mockImplementation((body) => Promise.resolve(answer(body)));
  });

  it.each([
    ["/review", "REJECTED", ["Keep", "Move to trash"]],
    ["/review?tab=used", "USED_IN_FINAL", ["Keep", "Remove from Immich"]],
    ["/review?tab=deleted", "DEVICE_DELETE", ["Keep", "Remove from Immich", "Move to trash"]],
  ] as const)("offers exactly its actions on %s", async (path, trigger, actions) => {
    renderPage([candidate(1, { trigger })], path);
    await findCell("file-1.jpg");
    expect(actionNames()).toEqual(actions);
  });

  it("says the archive keeps used clips and links each to its film", async () => {
    renderPage([candidate(1, { trigger: "USED_IN_FINAL", usedInFinal: true, finalNodeIds: [7] })], "/review?tab=used");
    expect(await screen.findByText(/The archive keeps these clips/)).toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "asset-7.mp4" })).toHaveAttribute("href", "/assets/7");
  });

  it("shows the device and the other half of a pair", async () => {
    renderPage(
      [candidate(1, { trigger: "DEVICE_DELETE", agentIds: ["phone-1"], pairedWith: { nodeId: 500, fileName: "file-1.ARW" } })],
      "/review?tab=deleted",
    );
    expect(await screen.findByText("Deleted on Anna's Pixel")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "file-1.ARW" }).parentElement).toHaveTextContent("(not selected)");
  });

  it("sends keep and unpublish for the selected files", async () => {
    renderPage([candidate(1, { trigger: "USED_IN_FINAL" }), candidate(2, { trigger: "USED_IN_FINAL" })], "/review?tab=used");
    await userEvent.click(await screen.findByRole("checkbox", { name: "Select file-2.jpg" }));
    await userEvent.click(button("Remove from Immich"));
    await waitFor(() => expect(actionMock).toHaveBeenCalledWith({ ids: [2], action: "unpublish" }));
    expect(await screen.findByText("Remove from Immich: 1 done, 0 failed")).toBeInTheDocument();
  });

  it("confirms a trash with the server's numbers and sends nothing before that", async () => {
    renderPage([candidate(1), candidate(2, { usedInFinal: true })]);
    await findCell("file-2.jpg");
    expect(screen.getByText("Used in a film: not moved to trash")).toBeInTheDocument();
    await userEvent.click(button("Select all"));
    expect(screen.getByText(/1 selected file used in a film will not be moved/)).toBeInTheDocument();
    await userEvent.click(button("Move to trash"));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText(/3 files \(2 KB\)/)).toBeInTheDocument();
    expect(within(dialog).getByText(new RegExp(new Date(DELETE_AFTER * 1000).toLocaleDateString()))).toBeInTheDocument();
    expect(actionMock.mock.calls).toEqual([[{ ids: [1], action: "trash", dryRun: true }]]);

    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(actionMock).toHaveBeenCalledTimes(1);

    await userEvent.click(button("Move to trash"));
    const confirm = within(await screen.findByRole("dialog")).getByRole("button", { name: "Move to trash" });
    await waitFor(() => expect(confirm).toBeEnabled());
    await userEvent.click(confirm);
    await waitFor(() => expect(actionMock).toHaveBeenLastCalledWith({ ids: [1], action: "trash" }));
  });

  it("says a read-only location frees no space", async () => {
    actionMock.mockResolvedValue({
      succeeded: 1,
      failed: 0,
      results: [{ id: 1, ok: true, note: "on a read-only location: the file stays on disk and no space is freed" }],
      trash: { files: 0, bytes: 0 },
    });
    renderPage([candidate(1)]);
    await userEvent.click(await screen.findByRole("checkbox", { name: "Select file-1.jpg" }));
    await userEvent.click(button("Move to trash"));
    expect(await screen.findByText(/1 file on a read-only location.*no space is freed/)).toBeInTheDocument();
  });

  it("shows a partial failure per file and keeps the failed one listed", async () => {
    actionMock.mockImplementation((body) => Promise.resolve(answer(body, { 2: "publishing is off" })));
    renderPage([candidate(1), candidate(2)]);
    await findCell("file-2.jpg");
    await userEvent.click(button("Select all"));
    listMock.mockResolvedValue({ items: [candidate(2)], hasMore: false });
    await userEvent.click(button("Keep"));
    expect(await screen.findByText("Keep: 1 done, 1 failed")).toBeInTheDocument();
    const results = screen.getByRole("region", { name: "Results" });
    expect(within(results).getByText("file-1.jpg: done")).toBeInTheDocument();
    expect(within(results).getByText("file-2.jpg: failed: publishing is off")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("link", { name: "file-1.jpg" })).not.toBeInTheDocument());
    expect(within(cell("file-2.jpg")).getByText("Failed: publishing is off")).toBeInTheDocument();
  });

  it("keeps a failure that arrives after switching tabs", async () => {
    let settle: (r: RetireActionsResponse) => void = () => {};
    actionMock.mockImplementation(() => new Promise((resolve) => (settle = resolve)));
    renderPage([candidate(1)]);
    await userEvent.click(await screen.findByRole("checkbox", { name: "Select file-1.jpg" }));
    await userEvent.click(button("Keep"));
    await userEvent.click(button("Used in a film (0)"));
    act(() => settle(answer({ ids: [1], action: "keep" }, { 1: "publishing is off" })));
    await userEvent.click(button("Rejected (1)"));
    expect(await screen.findByText("file-1.jpg: failed: publishing is off")).toBeInTheDocument();
  });

  it("selects with the keyboard", async () => {
    renderPage([candidate(1), candidate(2), candidate(3)]);
    (await findCell("file-1.jpg")).focus();
    await userEvent.keyboard(" ");
    expect(cell("file-1.jpg")).toHaveAttribute("aria-selected", "true");
    await userEvent.keyboard("{Shift>}{ArrowRight}{/Shift}");
    expect(screen.getByText("2 selected")).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    expect(screen.getByText("0 selected")).toBeInTheDocument();
    await userEvent.keyboard("{Control>}a{/Control}");
    expect(screen.getByText("3 selected")).toBeInTheDocument();
  });

  it("selects a range with shift-click", async () => {
    renderPage([candidate(1), candidate(2), candidate(3)]);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("checkbox", { name: "Select file-1.jpg" }));
    await user.keyboard("{Shift>}");
    await user.click(cell("file-3.jpg"));
    await user.keyboard("{/Shift}");
    expect(screen.getByText("3 selected")).toBeInTheDocument();
  });

  it("says publishing is off and links to the setting", async () => {
    statusMock.mockResolvedValue({ enabled: false });
    renderPage([]);
    expect(await screen.findByText("Publishing is off")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Go to the publishing setting" })).toHaveAttribute("href", "/settings/connections");
  });

  it("is for administrators only", async () => {
    meMock.mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false } as Me);
    renderPage([candidate(1)]);
    expect(await screen.findByText("The review list is managed by an administrator.")).toBeInTheDocument();
    expect(listMock).not.toHaveBeenCalled();
  });
});
