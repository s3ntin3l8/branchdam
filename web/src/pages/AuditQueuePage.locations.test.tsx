import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import AuditQueuePage from "./AuditQueuePage";
import { api } from "../api/client";
import type { LocationSuggestion } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    me: vi.fn().mockResolvedValue({ kind: "user", name: "bob", isAdmin: false }),
    listAuditQueue: vi.fn().mockResolvedValue({ entries: [], total: 0 }),
    confirmEdge: vi.fn(),
    rejectEdge: vi.fn(),
    resetEdgeReview: vi.fn(),
    createEdge: vi.fn(),
    listAssets: vi.fn().mockResolvedValue({ assets: [], total: 0 }),
    listLocationSuggestions: vi.fn(),
    confirmLocationSuggestion: vi.fn(),
    rejectLocationSuggestion: vi.fn(),
    bulkLocationSuggestions: vi.fn(),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
  },
}));

function renderPage(
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } }),
  path = "/audit",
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

function suggestion(overrides: Partial<LocationSuggestion> = {}): LocationSuggestion {
  return {
    id: 42,
    nodeId: 10,
    node: {
      id: 10,
      fileName: "A001.MP4",
      filePath: "/media/cam/A001.MP4",
      thumbState: "READY",
      capturedAtUnix: 1750000000,
      cameraModel: "Sony FX3",
    },
    lat: 38.7223,
    lon: -9.1393,
    city: "Lisbon",
    country: "Portugal",
    countryCode: "PT",
    basisNodeId: 12,
    basisNode: {
      id: 12,
      fileName: "IMG_0042.MOV",
      filePath: "/media/phone/IMG_0042.MOV",
      thumbState: "READY",
      capturedAtUnix: 1750000600,
      cameraModel: "iPhone",
    },
    captureDeltaSeconds: 600,
    mode: "nearest",
    state: "NEEDS_REVIEW",
    located: false,
    evidenceJson: JSON.stringify({ windowMinutes: 30, neighbourCount: 2, spreadKm: 0.4 }),
    createdAt: 1750001000,
    ...overrides,
  };
}

// The Locations tab is the second panel of the audit queue page.
async function openLocationsTab(queryClient?: QueryClient) {
  const user = userEvent.setup();
  renderPage(queryClient);
  await user.click(await screen.findByRole("tab", { name: "Locations" }));
  await user.click(await screen.findByRole("button", { name: "One by one" }));
  return user;
}

beforeEach(() => {
  vi.mocked(api.listLocationSuggestions).mockReset();
  vi.mocked(api.confirmLocationSuggestion).mockReset();
  vi.mocked(api.rejectLocationSuggestion).mockReset();
  vi.mocked(api.bulkLocationSuggestions).mockReset();
});

describe("AuditQueuePage location suggestions", () => {
  it("keeps the edge queue as the default tab", async () => {
    vi.mocked(api.listAuditQueue).mockResolvedValue({ entries: [], total: 0 });
    renderPage();

    const edges = await screen.findByRole("tab", { name: "Edges" });
    expect(edges).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByText(/nothing needs review/i)).toBeInTheDocument();
    // The locations list is not fetched while its tab is closed.
    expect(api.listLocationSuggestions).not.toHaveBeenCalled();
  });

  it("lists a suggestion with its clip, the suggested city and the basis clip", async () => {
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({ suggestions: [suggestion()], total: 1 });
    await openLocationsTab();

    const row = await screen.findByTestId("location-suggestion-row-42");
    expect(within(row).getByRole("link", { name: "A001.MP4" })).toHaveAttribute("href", "/assets/10");
    expect(within(row).getByText("Lisbon, Portugal")).toBeInTheDocument();
    expect(within(row).getByRole("link", { name: "IMG_0042.MOV" })).toHaveAttribute("href", "/assets/12");
    expect(within(row).getByText("10 min apart")).toBeInTheDocument();
    expect(api.listLocationSuggestions).toHaveBeenCalledWith({ limit: 50, offset: 0, sort: "delta" });
  });

  it("shows capture times at the place of capture when the node has an offset", async () => {
    const base = suggestion();
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({
      suggestions: [
        suggestion({
          node: {
            ...base.node,
            capturedAtUnix: 1755417600,
            captureUtcOffsetMin: 480,
          },
          basisNode: { ...base.basisNode, capturedAtUnix: 1755417600 },
        }),
      ],
      total: 1,
    });
    await openLocationsTab();

    const row = await screen.findByTestId("location-suggestion-row-42");
    const withOffset = new Date((1755417600 + 480 * 60) * 1000).toLocaleString(
      undefined,
      { timeZone: "UTC" },
    );
    const local = within(row).getByText(`${withOffset} (UTC+8)`);
    expect(local).toHaveAttribute(
      "title",
      "Local time at the place of capture",
    );
    // The basis clip has no offset: the browser zone, no suffix, no title.
    const browser = within(row).getByText(
      new Date(1755417600 * 1000).toLocaleString(),
    );
    expect(browser).not.toHaveAttribute("title");
    expect(within(row).getAllByText(/UTC[+-]/)).toHaveLength(1);
    // The gap compares instants, not wall-clock times.
    expect(within(row).getByText("10 min apart")).toBeInTheDocument();
  });

  it("shows an interpolated suggestion between the clips shot before and after", async () => {
    const node = { thumbState: "READY" as const, cameraModel: "iPhone" };
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({
      suggestions: [
        suggestion({
          mode: "interpolated",
          basisNodeId: 12,
          basisNode: { ...node, id: 12, fileName: "BEFORE.MOV", filePath: "/p/BEFORE.MOV", capturedAtUnix: 1750000000 - 720, captureUtcOffsetMin: 480 },
          basisAfterNode: { ...node, id: 13, fileName: "AFTER.MOV", filePath: "/p/AFTER.MOV", capturedAtUnix: 1750000000 + 480, captureUtcOffsetMin: 60 },
        }),
      ],
      total: 1,
    });
    await openLocationsTab();

    const row = await screen.findByTestId("location-suggestion-row-42");
    expect(within(row).getByText("Estimated between")).toBeInTheDocument();
    expect(within(row).getByRole("link", { name: "BEFORE.MOV" })).toHaveAttribute("href", "/assets/12");
    expect(within(row).getByRole("link", { name: "AFTER.MOV" })).toHaveAttribute("href", "/assets/13");
    expect(within(row).getByText("12 min before")).toBeInTheDocument();
    expect(within(row).getByText("8 min after")).toBeInTheDocument();
    expect(within(row).getAllByText(/\(UTC\+8\)/)).toHaveLength(1);
    expect(within(row).getAllByText(/\(UTC\+1\)/)).toHaveLength(1);
    // The same gap the API sorts by.
    expect(within(row).getByText("Closest clip:")).toBeInTheDocument();
    expect(within(row).getByText("10 min apart")).toBeInTheDocument();
  });

  it("defaults the sort to the closest clip and calls the other order newest first", async () => {
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({ suggestions: [suggestion()], total: 1 });
    const user = await openLocationsTab();

    const select = await screen.findByLabelText("Sort");
    expect(select).toHaveValue("delta");
    expect(within(select).getByRole("option", { name: "Closest in time" })).toBeInTheDocument();
    expect(within(select).getByRole("option", { name: "Newest first" })).toBeInTheDocument();
    expect(within(select).queryByRole("option", { name: "Confidence" })).not.toBeInTheDocument();

    await user.selectOptions(select, "confidence");
    await waitFor(() =>
      expect(api.listLocationSuggestions).toHaveBeenLastCalledWith({ limit: 50, offset: 0 }),
    );
  });

  it("keeps an existing ?sort=confidence link on newest first", async () => {
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({ suggestions: [suggestion()], total: 1 });
    const user = userEvent.setup();
    renderPage(undefined, "/audit?sort=confidence");
    await user.click(await screen.findByRole("tab", { name: "Locations" }));

    expect(await screen.findByLabelText("Sort")).toHaveValue("confidence");
    expect(api.listLocationSuggestions).toHaveBeenCalledWith({ limit: 50, offset: 0 });
  });

  it("requests only non-default Show states and starts each filter on page one", async () => {
    vi.mocked(api.listLocationSuggestions).mockImplementation(async (params) =>
      params?.state === "decided"
        ? { suggestions: [suggestion({ id: 43, state: "CONFIRMED" })], total: 1 }
        : { suggestions: [suggestion()], total: 60 },
    );
    const user = userEvent.setup();
    const router = renderPage(undefined, "/audit?tab=locations&sort=confidence&page=2");
    const show = await screen.findByLabelText("Show");
    await screen.findByText("Page 2 of 2");
    expect(show).toHaveValue("pending");
    expect(api.listLocationSuggestions).toHaveBeenLastCalledWith({ limit: 50, offset: 50 });

    await user.selectOptions(show, "decided");
    expect(await screen.findByText("1 suggestion in the queue · showing 1–1")).toBeInTheDocument();
    expect(api.listLocationSuggestions).toHaveBeenLastCalledWith({ limit: 50, offset: 0, state: "decided" });
    expect(router.state.location.search).toBe("?tab=locations&sort=confidence&state=decided&view=list");

    await user.selectOptions(show, "all");
    await waitFor(() => {
      expect(api.listLocationSuggestions).toHaveBeenLastCalledWith({ limit: 50, offset: 0, state: "all" });
    });
    expect(router.state.location.search).toContain("state=all");

    await user.selectOptions(show, "pending");
    await waitFor(() => {
      expect(api.listLocationSuggestions).toHaveBeenLastCalledWith({ limit: 50, offset: 0 });
    });
    expect(router.state.location.search).toBe("?tab=locations&sort=confidence&view=list");
  });

  it("badges a suggestion on a frame set's first frame with its frame count", async () => {
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({
      suggestions: [suggestion({ frameSet: { kind: "timelapse", frameCount: 312, foldedCount: 311 } })],
      total: 1,
    });
    await openLocationsTab();

    const row = await screen.findByTestId("location-suggestion-row-42");
    expect(within(row).getByText("timelapse · 312 frames")).toBeInTheDocument();
  });

  it("shows no frame-set badge on a plain suggestion", async () => {
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({ suggestions: [suggestion()], total: 1 });
    await openLocationsTab();

    const row = await screen.findByTestId("location-suggestion-row-42");
    expect(within(row).queryByText(/frames$/)).not.toBeInTheDocument();
  });

  it("confirms a suggestion through the confirm endpoint", async () => {
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({ suggestions: [suggestion()], total: 1 });
    vi.mocked(api.confirmLocationSuggestion).mockResolvedValue({ ok: true });
    const user = await openLocationsTab();

    const row = await screen.findByTestId("location-suggestion-row-42");
    await user.click(within(row).getByRole("button", { name: "Confirm" }));

    await waitFor(() => expect(api.confirmLocationSuggestion).toHaveBeenCalledWith(42));
  });

  it("rejects a suggestion only after the confirm step", async () => {
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({ suggestions: [suggestion()], total: 1 });
    vi.mocked(api.rejectLocationSuggestion).mockResolvedValue({ ok: true });
    const user = await openLocationsTab();

    const row = await screen.findByTestId("location-suggestion-row-42");
    await user.click(within(row).getByRole("button", { name: "Reject" }));
    const dialog = await screen.findByRole("dialog", { name: /reject suggestion #42/i });
    expect(api.rejectLocationSuggestion).not.toHaveBeenCalled();

    await user.click(within(dialog).getByRole("button", { name: "Reject Suggestion" }));
    await waitFor(() => expect(api.rejectLocationSuggestion).toHaveBeenCalledWith(42));
  });

  it("sends the selected suggestions to the bulk endpoint", async () => {
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({
      suggestions: [suggestion(), suggestion({ id: 43, nodeId: 11 })],
      total: 2,
    });
    vi.mocked(api.bulkLocationSuggestions).mockResolvedValue({
      ok: true,
      confirmed: 1,
      rejected: 0,
      failed: 0,
    });
    const user = await openLocationsTab();

    await screen.findByTestId("location-suggestion-row-42");
    await user.click(screen.getByRole("checkbox", { name: "Select location suggestion #42" }));
    await user.click(screen.getByRole("button", { name: "Confirm selected (1)" }));

    await waitFor(() =>
      expect(api.bulkLocationSuggestions).toHaveBeenCalledWith({ ids: [42], action: "confirm" }),
    );
  });

  it("shows an empty state when nothing needs review", async () => {
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({ suggestions: [], total: 0 });
    await openLocationsTab();

    expect(await screen.findByText(/no location suggestions awaiting review/i)).toBeInTheDocument();
  });

  it("offers no decision on a suggestion that was already reviewed", async () => {
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({
      suggestions: [suggestion({ id: 42, state: "CONFIRMED" }), suggestion({ id: 43, state: "REJECTED" })],
      total: 2,
    });
    renderPage(undefined, "/audit?tab=locations&state=decided");

    const confirmed = await screen.findByTestId("location-suggestion-row-42");
    expect(within(confirmed).queryByRole("button", { name: "Confirm" })).not.toBeInTheDocument();
    expect(within(confirmed).queryByRole("button", { name: "Reject" })).not.toBeInTheDocument();
    expect(within(confirmed).queryByRole("checkbox")).not.toBeInTheDocument();
    expect(within(confirmed).getByText("CONFIRMED")).toBeInTheDocument();

    const rejected = await screen.findByTestId("location-suggestion-row-43");
    expect(within(rejected).queryByRole("button", { name: "Confirm" })).not.toBeInTheDocument();
    expect(within(rejected).queryByRole("checkbox")).not.toBeInTheDocument();
    expect(within(rejected).getByText("REJECTED")).toBeInTheDocument();

    // No selection to bulk-decide either.
    expect(screen.queryByRole("checkbox", { name: "Select this page" })).not.toBeInTheDocument();
  });

  it("bulk-decides only the proposals that await a decision", async () => {
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({
      suggestions: [suggestion({ id: 42 }), suggestion({ id: 43, state: "CONFIRMED" })],
      total: 2,
    });
    vi.mocked(api.bulkLocationSuggestions).mockResolvedValue({
      ok: true,
      confirmed: 1,
      rejected: 0,
      failed: 0,
    });
    const user = userEvent.setup();
    renderPage(undefined, "/audit?tab=locations&state=all");

    await screen.findByTestId("location-suggestion-row-42");
    await user.click(screen.getByRole("checkbox", { name: "Select this page" }));
    await user.click(await screen.findByRole("button", { name: "Confirm selected (1)" }));

    await waitFor(() =>
      expect(api.bulkLocationSuggestions).toHaveBeenCalledWith({ ids: [42], action: "confirm" }),
    );
    expect(api.bulkLocationSuggestions).toHaveBeenCalledTimes(1);
  });

  it("offers only a rejection on a proposal whose clip is already located", async () => {
    // The clip carries a location now (a scan found GPS in the file, or a
    // person set the place by hand). The backend refuses to confirm such
    // a proposal, so the row must not offer a confirm that could only
    // answer with a conflict, and it must stay out of the bulk selection.
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({
      suggestions: [suggestion({ id: 42, located: true }), suggestion({ id: 43, nodeId: 11 })],
      total: 2,
    });
    vi.mocked(api.bulkLocationSuggestions).mockResolvedValue({
      ok: true,
      confirmed: 1,
      rejected: 0,
      failed: 0,
    });
    const user = await openLocationsTab();

    const stale = await screen.findByTestId("location-suggestion-row-42");
    expect(within(stale).queryByRole("button", { name: "Confirm" })).not.toBeInTheDocument();
    expect(within(stale).getByRole("button", { name: "Reject" })).toBeInTheDocument();
    expect(within(stale).queryByRole("checkbox")).not.toBeInTheDocument();
    expect(within(stale).getByText(/already located/i)).toBeInTheDocument();

    // The stale proposal is not part of the bulk selection.
    await user.click(screen.getByRole("checkbox", { name: "Select this page" }));
    await user.click(await screen.findByRole("button", { name: "Confirm selected (1)" }));
    await waitFor(() =>
      expect(api.bulkLocationSuggestions).toHaveBeenCalledWith({ ids: [43], action: "confirm" }),
    );
  });

  it("hides the decision buttons once a suggestion was confirmed", async () => {
    vi.mocked(api.listLocationSuggestions).mockResolvedValue({ suggestions: [suggestion()], total: 1 });
    vi.mocked(api.confirmLocationSuggestion).mockResolvedValue({ ok: true });
    const user = await openLocationsTab();

    const row = await screen.findByTestId("location-suggestion-row-42");
    await user.click(within(row).getByRole("button", { name: "Confirm" }));
    await waitFor(() => expect(api.confirmLocationSuggestion).toHaveBeenCalledWith(42));

    // The row is decided now: it offers no second decision, so it cannot
    // be confirmed twice.
    await waitFor(() =>
      expect(within(row).queryByRole("button", { name: "Confirm" })).not.toBeInTheDocument(),
    );
    expect(within(row).getByText("CONFIRMED")).toBeInTheDocument();
  });

  it("does not dim on a background refetch, but dims while a page change loads", async () => {
    const page0 = {
      suggestions: Array.from({ length: 50 }, (_, i) => suggestion({ id: 100 + i, nodeId: 1000 + i })),
      total: 51,
    };
    const page1 = {
      suggestions: [suggestion({ id: 150, nodeId: 1050 })],
      total: 51,
    };
    vi.mocked(api.listLocationSuggestions).mockResolvedValue(page0);
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
    const user = await openLocationsTab(queryClient);

    const firstRow = await screen.findByTestId("location-suggestion-row-100");
    const list = firstRow.parentElement;
    expect(list).not.toBeNull();
    expect(list).not.toHaveClass("opacity-70");

    // Pause a background refetch and verify the list stays at full opacity and Next stays enabled.
    let pendingResolve: (() => void) | null = null;
    vi.mocked(api.listLocationSuggestions).mockImplementationOnce(
      () => new Promise((r) => { pendingResolve = () => r(page0); }),
    );
    act(() => {
      void queryClient.invalidateQueries({ queryKey: ["location-suggestions"] });
    });
    await waitFor(() => expect(pendingResolve).not.toBeNull());
    expect(list).not.toHaveClass("opacity-70");
    expect(screen.getByRole("button", { name: "Next page" })).toBeEnabled();
    pendingResolve!();
    pendingResolve = null;

    // Pause a page change and verify the list dims until the next page arrives.
    vi.mocked(api.listLocationSuggestions).mockImplementationOnce(
      () => new Promise((r) => { pendingResolve = () => r(page1); }),
    );
    await user.click(screen.getByRole("button", { name: "Next page" }));
    await waitFor(() => expect(list).toHaveClass("opacity-70"));
    expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();
    pendingResolve!();

    const nextRow = await screen.findByTestId("location-suggestion-row-150");
    expect(nextRow.parentElement).not.toHaveClass("opacity-70");
  });

  it("jumps to a page number and keeps the page in the URL", async () => {
    const mk = (offset: number) => ({
      suggestions: [suggestion({ id: 100 + offset, nodeId: 1000 + offset })],
      total: 230,
    });
    vi.mocked(api.listLocationSuggestions).mockImplementation(async (p) => mk(p?.offset ?? 0));
    const user = await openLocationsTab();
    await screen.findByTestId("location-suggestion-row-100");
    expect(screen.getByText("Page 1 of 5")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Page 3" }));
    await screen.findByTestId("location-suggestion-row-200");
    expect(api.listLocationSuggestions).toHaveBeenLastCalledWith(expect.objectContaining({ offset: 100 }));
    expect(screen.getByRole("button", { name: "Page 3" })).toHaveAttribute("aria-current", "page");
  });

  it("opens the page named by ?page= and clamps it when the total shrinks", async () => {
    vi.mocked(api.listLocationSuggestions).mockImplementation(async (p) =>
      (p?.offset ?? 0) >= 100
        ? { suggestions: [], total: 100 }
        : { suggestions: [suggestion({ id: 500, nodeId: 1500 })], total: 100 },
    );
    const router = renderPage(undefined, "/audit?tab=locations&view=list&page=3");
    await screen.findByTestId("location-suggestion-row-500");
    expect(router.state.location.search).toContain("page=2");
    expect(api.listLocationSuggestions).toHaveBeenCalledWith(expect.objectContaining({ offset: 100 }));
  });
});
