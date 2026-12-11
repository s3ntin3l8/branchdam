import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import AuditQueuePage from "./AuditQueuePage";
import { api } from "../api/client";
import type { FaceReviewItem } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    me: vi.fn().mockResolvedValue({ kind: "user", name: "bob", isAdmin: false }),
    listAuditQueue: vi.fn().mockResolvedValue({ entries: [], total: 0 }),
    confirmEdge: vi.fn(),
    rejectEdge: vi.fn(),
    resetEdgeReview: vi.fn(),
    createEdge: vi.fn(),
    listAssets: vi.fn().mockResolvedValue({ assets: [], total: 0 }),
    listLocationSuggestions: vi.fn().mockResolvedValue({ suggestions: [], total: 0 }),
    listFaceReview: vi.fn(),
    listFaceNameSuggestions: vi.fn(),
    reviewFaceNameSuggestion: vi.fn(),
    confirmFace: vi.fn(),
    rejectFace: vi.fn(),
    reviewFacesBulk: vi.fn(),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
    faceCropUrl: (id: number) => `/api/v1/faces/appearances/${id}/crop`,
  },
}));

function item(overrides: Partial<FaceReviewItem> = {}): FaceReviewItem {
  return {
    appearanceId: 5,
    assetId: 27,
    assetUuid: "u-27",
    fileName: "DSC01401.RAF",
    clusterId: 1,
    name: "Anna",
    similarity: 0.52,
    bestFrameMs: 0,
    ...overrides,
  };
}

function renderAt(
  path: string,
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } }),
) {
  const router = createMemoryRouter(
    [
      { path: "/audit", element: <AuditQueuePage /> },
      { path: "/assets/:id", element: <div>asset page</div> },
    ],
    { initialEntries: [path] },
  );
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return router;
}

async function openFacesTab(queryClient?: QueryClient) {
  const router = renderAt("/audit", queryClient);
  await userEvent.click(await screen.findByRole("tab", { name: "Faces" }));
  return router;
}

describe("AuditQueuePage Faces tab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.listFaceNameSuggestions).mockResolvedValue({ items: [], hasMore: false });
    vi.mocked(api.listFaceReview).mockResolvedValue({
      items: [item(), item({ appearanceId: 8, assetId: 9, fileName: "DSC01101.ARW", clusterId: 2, name: "Ben", similarity: 0.48 })],
      total: 2,
    });
  });

  it("shows assistant suggestions and reviews each with an explicit action", async () => {
    let items = [
      { id: 11, appearanceId: 7, assetId: 27, fileName: "DSC01401.RAF", name: "Mara", rationale: "Named in the event caption." },
      { id: 12, appearanceId: 8, assetId: 9, fileName: "DSC01101.ARW", name: "Nina", rationale: "" },
    ];
    vi.mocked(api.listFaceNameSuggestions).mockImplementation(async () => ({ items, hasMore: false }));
    vi.mocked(api.reviewFaceNameSuggestion).mockImplementation(async (id) => {
      items = items.filter((item) => item.id !== id);
      return { ok: true };
    });

    await openFacesTab();
    const mara = await screen.findByTestId("face-name-suggestion-row-11");
    expect(mara).toHaveTextContent("Suggested by assistant: Mara");
    expect(mara).toHaveTextContent("Named in the event caption.");
    expect(within(mara).getByRole("link", { name: "DSC01401.RAF" })).toHaveAttribute("href", "/assets/27");
    expect(api.reviewFaceNameSuggestion).not.toHaveBeenCalled();

    await userEvent.click(within(mara).getByRole("button", { name: /^Accept Mara/ }));
    await waitFor(() => expect(mara).not.toBeInTheDocument());
    expect(api.reviewFaceNameSuggestion).toHaveBeenNthCalledWith(1, 11, "accept");

    const nina = screen.getByTestId("face-name-suggestion-row-12");
    await userEvent.click(within(nina).getByRole("button", { name: /^Dismiss Nina/ }));
    await waitFor(() => expect(nina).not.toBeInTheDocument());
    expect(api.reviewFaceNameSuggestion).toHaveBeenNthCalledWith(2, 12, "dismiss");
    expect(screen.getByTestId("face-review-row-5")).toBeInTheDocument();
  });

  it("asks whether each face is the proposed person, with similarity, file and crop", async () => {
    await openFacesTab();
    expect(screen.getByRole("tab", { name: "Faces" })).toHaveAttribute("aria-selected", "true");
    const row = await screen.findByTestId("face-review-row-5");
    expect(row).toHaveTextContent("Is this Anna?");
    expect(row).toHaveTextContent("52% similar");
    expect(within(row).getByRole("link", { name: "DSC01401.RAF" })).toHaveAttribute("href", "/assets/27");
    expect(within(row).getByRole("link", { name: "Anna" })).toHaveAttribute("href", "/people/1");
    expect(row.querySelector("img")).toHaveAttribute("src", "/api/v1/faces/appearances/5/crop");
    expect(screen.getByText(/2 face matches awaiting review/)).toBeInTheDocument();
  });

  it("opens on the Faces tab from ?tab=faces and keeps the selected tab in the URL", async () => {
    const router = renderAt("/audit?tab=faces");
    expect(await screen.findByRole("tab", { name: "Faces" })).toHaveAttribute("aria-selected", "true");
    await screen.findByTestId("face-review-row-5");
    await userEvent.click(screen.getByRole("tab", { name: "Edges" }));
    expect(router.state.location.search).toBe("");
    await userEvent.click(screen.getByRole("tab", { name: "Faces" }));
    expect(router.state.location.search).toBe("?tab=faces");
  });

  it("follows a later change of ?tab= such as the sidebar's bare /audit link", async () => {
    const router = renderAt("/audit?tab=faces");
    expect(await screen.findByRole("tab", { name: "Faces" })).toHaveAttribute("aria-selected", "true");
    await act(() => router.navigate("/audit"));
    expect(screen.getByRole("tab", { name: "Edges" })).toHaveAttribute("aria-selected", "true");
    await act(() => router.navigate("/audit?tab=faces"));
    expect(screen.getByRole("tab", { name: "Faces" })).toHaveAttribute("aria-selected", "true");
  });

  it("confirms and rejects a single face", async () => {
    vi.mocked(api.confirmFace).mockResolvedValue({ ok: true });
    vi.mocked(api.rejectFace).mockResolvedValue({ ok: true });
    await openFacesTab();
    const anna = await screen.findByTestId("face-review-row-5");
    await userEvent.click(within(anna).getByRole("button", { name: /^Confirm/ }));
    await waitFor(() => expect(api.confirmFace).toHaveBeenCalledWith(5));
    const ben = screen.getByTestId("face-review-row-8");
    await userEvent.click(within(ben).getByRole("button", { name: /^Reject/ }));
    await waitFor(() => expect(api.rejectFace).toHaveBeenCalledWith(8));
    // Each write refreshes the queue.
    await waitFor(() => expect(vi.mocked(api.listFaceReview).mock.calls.length).toBeGreaterThan(1));
  });

  it("bulk-confirms and bulk-rejects the selected faces", async () => {
    vi.mocked(api.reviewFacesBulk).mockResolvedValue({ done: 2, skipped: [] });
    await openFacesTab();
    await screen.findByTestId("face-review-row-5");
    await userEvent.click(screen.getByRole("checkbox", { name: "Select this page" }));
    await userEvent.click(screen.getByRole("button", { name: "Confirm selected (2)" }));
    await waitFor(() => expect(api.reviewFacesBulk).toHaveBeenCalledWith([5, 8], "confirm"));
    expect(await screen.findByText("2 confirmed.")).toBeInTheDocument();

    vi.mocked(api.reviewFacesBulk).mockResolvedValue({ done: 0, skipped: [8] });
    await userEvent.click(screen.getByRole("checkbox", { name: "Select the face in DSC01101.ARW" }));
    await userEvent.click(screen.getByRole("button", { name: "Reject selected (1)" }));
    await waitFor(() => expect(api.reviewFacesBulk).toHaveBeenCalledWith([8], "reject"));
    expect(await screen.findByText("0 rejected, 1 skipped (no longer awaiting review).")).toBeInTheDocument();
  });

  it("shows the empty state", async () => {
    vi.mocked(api.listFaceReview).mockResolvedValue({ items: [], total: 0 });
    await openFacesTab();
    expect(await screen.findByText("No face matches awaiting review.")).toBeInTheDocument();
  });

  it("steps back a page when deciding empties the last one", async () => {
    let remaining = 51;
    vi.mocked(api.listFaceReview).mockImplementation(async (limit = 50, offset = 0) => {
      const count = Math.max(0, Math.min(limit, remaining - offset));
      const items = Array.from({ length: count }, (_, i) => item({ appearanceId: 100 + offset + i, fileName: `F${offset + i}.MP4` }));
      return { items, total: remaining };
    });
    vi.mocked(api.confirmFace).mockImplementation(async () => {
      remaining = 50;
      return { ok: true };
    });
    await openFacesTab();
    await screen.findByTestId("face-review-row-100");
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    const last = await screen.findByTestId("face-review-row-150");
    await userEvent.click(within(last).getByRole("button", { name: /^Confirm/ }));
    expect(await screen.findByTestId("face-review-row-100")).toBeInTheDocument();
    expect(screen.queryByText("No face matches awaiting review.")).not.toBeInTheDocument();
  });

  it("does not dim on a background refetch, but dims while a page change loads", async () => {
    const page0 = {
      items: Array.from({ length: 50 }, (_, i) => item({ appearanceId: 100 + i, fileName: `F${i}.MP4` })),
      total: 51,
    };
    const page1 = {
      items: [item({ appearanceId: 150, fileName: "F50.MP4" })],
      total: 51,
    };
    vi.mocked(api.listFaceReview).mockResolvedValue(page0);
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
    await openFacesTab(queryClient);

    const firstRow = await screen.findByTestId("face-review-row-100");
    const list = firstRow.closest("ul");
    expect(list).not.toBeNull();
    expect(list).not.toHaveClass("opacity-70");

    // Pause a background refetch and verify the list stays at full opacity.
    let pendingResolve: (() => void) | null = null;
    vi.mocked(api.listFaceReview).mockImplementationOnce(
      () => new Promise((r) => { pendingResolve = () => r(page0); }),
    );
    act(() => {
      void queryClient.invalidateQueries({ queryKey: ["face-review"] });
    });
    await waitFor(() => expect(pendingResolve).not.toBeNull());
    expect(list).not.toHaveClass("opacity-70");
    expect(screen.getByRole("button", { name: "Next page" })).toBeEnabled();
    pendingResolve!();
    pendingResolve = null;

    // Pause a page change and verify the list dims until the next page arrives.
    vi.mocked(api.listFaceReview).mockImplementationOnce(
      () => new Promise((r) => { pendingResolve = () => r(page1); }),
    );
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    await waitFor(() => expect(list).toHaveClass("opacity-70"));
    expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();
    pendingResolve!();

    const nextRow = await screen.findByTestId("face-review-row-150");
    expect(nextRow.closest("ul")).not.toHaveClass("opacity-70");
  });

  it("keeps FaceNameSuggestions paging buttons enabled on a background refetch and disables them while paging", async () => {
    const makeSuggestion = (i: number) => ({
      id: 100 + i,
      appearanceId: 200 + i,
      assetId: 300 + i,
      fileName: `SUGG_${i}.JPG`,
      name: `Person ${i}`,
      rationale: "",
    });
    const page0 = { items: Array.from({ length: 50 }, (_, i) => makeSuggestion(i)), hasMore: true };
    const page1 = { items: Array.from({ length: 50 }, (_, i) => makeSuggestion(50 + i)), hasMore: true };
    const page2 = { items: [makeSuggestion(100)], hasMore: false };

    vi.mocked(api.listFaceNameSuggestions).mockImplementation(async (_limit, offset = 0) => {
      if (offset === 0) return page0;
      if (offset === 50) return page1;
      return page2;
    });
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
    await openFacesTab(queryClient);

    await screen.findByTestId("face-name-suggestion-row-100");
    // Advance to page 1 so both Previous (offset > 0) and Next (hasMore) are enabled.
    await userEvent.click(screen.getByRole("button", { name: "Next page of face name suggestions" }));
    await screen.findByTestId("face-name-suggestion-row-150");

    const prevBtn = () => screen.getByRole("button", { name: "Previous page of face name suggestions" });
    const nextBtn = () => screen.getByRole("button", { name: "Next page of face name suggestions" });
    expect(prevBtn()).toBeEnabled();
    expect(nextBtn()).toBeEnabled();

    // Pause a background refetch and verify both paging buttons stay enabled.
    let pendingResolve: (() => void) | null = null;
    vi.mocked(api.listFaceNameSuggestions).mockImplementationOnce(
      () => new Promise((r) => { pendingResolve = () => r(page1); }),
    );
    act(() => {
      void queryClient.invalidateQueries({ queryKey: ["face-name-suggestions"] });
    });
    await waitFor(() => expect(pendingResolve).not.toBeNull());
    expect(prevBtn()).toBeEnabled();
    expect(nextBtn()).toBeEnabled();
    pendingResolve!();
    pendingResolve = null;

    // Pause a page change and verify both paging buttons are disabled until the next page arrives.
    vi.mocked(api.listFaceNameSuggestions).mockImplementationOnce(
      () => new Promise((r) => { pendingResolve = () => r(page2); }),
    );
    await userEvent.click(nextBtn());
    await waitFor(() => expect(prevBtn()).toBeDisabled());
    expect(nextBtn()).toBeDisabled();
    pendingResolve!();

    await screen.findByTestId("face-name-suggestion-row-200");
    expect(prevBtn()).toBeEnabled();
  });
});
