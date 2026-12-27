import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import AuditQueuePage from "./AuditQueuePage";
import { api } from "../api/client";
import type { LocationSuggestion } from "../api/types";

vi.mock("../components/LocationMap", () => ({
  default: ({ label, contextPoints }: { label: string; contextPoints: unknown[] }) => (
    <div role="region" aria-label={label} data-dots={contextPoints.length} />
  ),
}));
vi.mock("../api/client", () => ({
  api: {
    me: vi.fn().mockResolvedValue({ kind: "user", name: "bob", isAdmin: false }),
    config: vi.fn().mockResolvedValue({ map: { enabled: true, tileUrl: "https://tiles.example/{z}/{x}/{y}.png" } }),
    listAuditQueue: vi.fn().mockResolvedValue({ entries: [], total: 0 }),
    listAssets: vi.fn().mockResolvedValue({ assets: [], total: 0 }),
    listLocationSuggestions: vi.fn(),
    bulkLocationSuggestions: vi.fn(),
    confirmLocationSuggestion: vi.fn(),
    thumbnailUrl: vi.fn((id: number) => `/api/v1/assets/${id}/thumbnail`),
  },
}));

function suggestion(id: number, over: Partial<LocationSuggestion> = {}): LocationSuggestion {
  const node = (n: number) => ({
    id: n, fileName: `IMG_${n}.jpg`, filePath: `/m/IMG_${n}.jpg`, thumbState: "READY" as const,
    capturedAtUnix: 1755432000 + n, captureUtcOffsetMin: 480,
  });
  return {
    id, nodeId: id, node: node(id), lat: 22.28 + id / 1000, lon: 114.16, city: "Hong Kong", country: "China",
    countryCode: "HK", basisNodeId: 900, basisNode: node(900), captureDeltaSeconds: 120, mode: "nearest",
    state: "NEEDS_REVIEW", located: false, evidenceJson: "{}", createdAt: 1, ...over,
  };
}

const client = () => new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });

function open(path = "/audit?tab=locations", queryClient = client()) {
  const router = createMemoryRouter(
    [{ path: "/audit", element: <AuditQueuePage /> }, { path: "/assets/:id", element: <div>asset page</div> }],
    { initialEntries: [path] },
  );
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return { user: userEvent.setup(), router, queryClient };
}

const queue = (suggestions: LocationSuggestion[]) =>
  vi.mocked(api.listLocationSuggestions).mockResolvedValue({ suggestions, total: suggestions.length });

beforeEach(() => {
  vi.mocked(api.listLocationSuggestions).mockReset();
  vi.mocked(api.bulkLocationSuggestions).mockReset().mockImplementation(async ({ ids, action }) => ({
    ok: true, failed: 0, confirmed: action === "confirm" ? ids.length : 0, rejected: action === "reject" ? ids.length : 0,
  }));
});

describe("AuditQueuePage locations by shoot", () => {
  it("shows a card per day and place with its map, and confirms the whole shoot", async () => {
    queue([suggestion(1), suggestion(2), suggestion(3, { city: "Lisbon", countryCode: "PT" })]);
    const { user } = open();
    const cards = await screen.findAllByTestId("location-shoot");
    expect(cards).toHaveLength(2);
    expect(within(cards[0]).getByRole("heading", { name: "Hong Kong, China" })).toBeInTheDocument();
    expect(within(cards[0]).getByText(/2 files/)).toBeInTheDocument();
    expect(await within(cards[0]).findByRole("region", { name: /Suggested locations/ })).toHaveAttribute("data-dots", "1");

    await user.click(within(cards[0]).getByRole("button", { name: /^Confirm 2 for/ }));
    expect(api.bulkLocationSuggestions).toHaveBeenCalledWith({ ids: [1, 2], action: "confirm" });
    // The card leaves, and the result is announced and takes the focus.
    const status = await screen.findByText(/2 files confirmed for .*Hong Kong, China/);
    expect(status).toHaveFocus();
    expect(screen.getAllByTestId("location-shoot")).toHaveLength(1);
  });

  it("leaves out files a person deselected, and rejects only after asking", async () => {
    queue([suggestion(1), suggestion(2), suggestion(3)]);
    const { user } = open();
    await user.click(await screen.findByRole("button", { name: /^Choose files/ }));
    await user.click(screen.getByRole("checkbox", { name: "Include IMG_2.jpg" }));
    await user.click(screen.getByRole("button", { name: /^Reject 2 of 3 for/ }));
    expect(api.bulkLocationSuggestions).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Reject Suggestions" }));
    expect(api.bulkLocationSuggestions).toHaveBeenCalledWith({ ids: [1, 3], action: "reject" });
  });

  it("disables the decisions when no file is left", async () => {
    queue([suggestion(1)]);
    const { user } = open();
    await user.click(await screen.findByRole("button", { name: /^Choose files/ }));
    await user.click(screen.getByRole("checkbox", { name: "Include IMG_1.jpg" }));
    expect(screen.getByRole("button", { name: /^Confirm 0 of 1/ })).toBeDisabled();
    expect(screen.getByRole("button", { name: /^Reject 0 of 1/ })).toBeDisabled();
  });

  it("loads every page of the queue and decides a large shoot in batches", async () => {
    const all = Array.from({ length: 501 }, (_, i) => suggestion(i + 1));
    vi.mocked(api.listLocationSuggestions).mockImplementation(async (p) => ({
      suggestions: all.slice(p?.offset ?? 0, (p?.offset ?? 0) + (p?.limit ?? 50)), total: 501,
    }));
    const { user } = open();
    await user.click(await screen.findByRole("button", { name: /^Confirm 501 for/ }));
    await waitFor(() => expect(api.bulkLocationSuggestions).toHaveBeenCalledTimes(11));
    expect(vi.mocked(api.bulkLocationSuggestions).mock.calls.map(([b]) => b.ids.length)).toEqual([...Array(10).fill(50), 1]);
  });

  it("says when files could not be decided, and flags a wide gap", async () => {
    queue([suggestion(1, { captureDeltaSeconds: 1500 })]);
    vi.mocked(api.bulkLocationSuggestions).mockResolvedValue({ ok: false, confirmed: 0, rejected: 0, failed: 1 });
    const { user } = open();
    expect(await screen.findByText(/at most 25 min apart/)).toHaveClass("text-amber-300");
    await user.click(screen.getByRole("button", { name: /^Confirm 1 for/ }));
    expect(await screen.findByText(/1 file could not be decided/)).toBeInTheDocument();
  });

  it("leaves already located files to the list", async () => {
    queue([suggestion(1), suggestion(2, { located: true })]);
    open();
    expect(await screen.findByRole("button", { name: /^Confirm 1 for/ })).toBeInTheDocument();
    expect(screen.getByText(/1 file already has a location/)).toBeInTheDocument();
  });

  it("does not call the queue empty when only located files are left", async () => {
    queue([suggestion(1, { located: true })]);
    open();
    expect(await screen.findByText("No shoots to review.")).toBeInTheDocument();
    expect(screen.getByText(/1 file already has a location/)).toBeInTheDocument();
  });

  it("switches to the list and back", async () => {
    queue([suggestion(1)]);
    const { user, router } = open();
    await user.click(await screen.findByRole("button", { name: "One by one" }));
    expect(await screen.findByTestId("location-suggestion-row-1")).toBeInTheDocument();
    expect(router.state.location.search).toBe("?tab=locations&view=list");
    await user.click(screen.getByRole("button", { name: "By shoot" }));
    expect(await screen.findByTestId("location-shoot")).toBeInTheDocument();
    expect(router.state.location.search).toBe("?tab=locations");
  });

  it("shows an empty state and a load failure", async () => {
    queue([]);
    open();
    expect(await screen.findByText("No location suggestions awaiting review.")).toBeInTheDocument();
    vi.mocked(api.listLocationSuggestions).mockRejectedValue(new Error("down"));
    open();
    expect(await screen.findByText("Failed to load location suggestions.")).toBeInTheDocument();
  });

  it("keeps the shoot as it was opened when the queue changes, until refreshed", async () => {
    queue([suggestion(1), suggestion(2)]);
    const { user, queryClient } = open();
    await user.click(await screen.findByRole("button", { name: /^Choose files/ }));
    await user.click(screen.getByRole("checkbox", { name: "Include IMG_2.jpg" }));
    await user.click(screen.getByRole("button", { name: /^Reject 1 of 2 for/ }));

    // File 2 gets another proposal (77) and a third file joins the day.
    const replaced = { ...suggestion(77), nodeId: 2, node: suggestion(2).node };
    queue([suggestion(1), replaced, suggestion(3)]);
    await act(() => queryClient.invalidateQueries());
    expect(await screen.findByText("The queue has changed.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Reject Suggestions" }));
    expect(api.bulkLocationSuggestions).toHaveBeenCalledWith({ ids: [1], action: "reject" });
    await screen.findByText(/1 file rejected/);

    // The refresh brings the new files in; the one left out stays left out.
    queue([replaced, suggestion(3)]);
    await user.click(screen.getByRole("button", { name: "Refresh" }));
    await user.click(await screen.findByRole("button", { name: /^Confirm 1 of 2 for/ }));
    expect(api.bulkLocationSuggestions).toHaveBeenLastCalledWith({ ids: [3], action: "confirm" });
  });

  it("remembers left-out files after a look at an asset", async () => {
    queue([suggestion(1), suggestion(2)]);
    const { user, router } = open();
    await user.click(await screen.findByRole("button", { name: /^Choose files/ }));
    await user.click(screen.getByRole("checkbox", { name: "Include IMG_2.jpg" }));
    await user.click(screen.getAllByRole("link", { name: "IMG_1.jpg" })[0]);
    expect(await screen.findByText("asset page")).toBeInTheDocument();
    await act(() => router.navigate(-1));
    expect(await screen.findByRole("button", { name: /^Confirm 1 of 2 for/ })).toBeInTheDocument();
  });

  it("keeps the shoots when a refresh fails", async () => {
    queue([suggestion(1)]);
    const { user } = open();
    await screen.findByTestId("location-shoot");
    vi.mocked(api.listLocationSuggestions).mockRejectedValue(new Error("down"));
    await user.click(screen.getByRole("button", { name: "Refresh" }));
    expect(await screen.findByText("Failed to refresh the location suggestions.")).toBeInTheDocument();
    expect(screen.getByTestId("location-shoot")).toBeInTheDocument();
  });

  it("drops the batches decided before an error", async () => {
    queue(Array.from({ length: 60 }, (_, i) => suggestion(i + 1)));
    vi.mocked(api.bulkLocationSuggestions)
      .mockResolvedValueOnce({ ok: true, confirmed: 50, rejected: 0, failed: 0 })
      .mockRejectedValueOnce(new Error("timeout"));
    const { user } = open();
    await user.click(await screen.findByRole("button", { name: /^Confirm 60 for/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("timeout");
    expect(screen.getByRole("button", { name: /^Confirm 10 for/ })).toBeEnabled();
  });

  it("says that confirming a frame set locates every frame", async () => {
    queue([suggestion(1, { frameSet: { kind: "timelapse", frameCount: 800, foldedCount: 799 } })]);
    open();
    expect(await screen.findByText(/timelapse · 800 frames.*locates every frame/)).toBeInTheDocument();
  });

  it("opens by shoot after sorting the edges", async () => {
    queue([suggestion(1)]);
    const { user } = open("/audit?sort=delta");
    await user.click(await screen.findByRole("tab", { name: "Locations" }));
    expect(await screen.findByTestId("location-shoot")).toBeInTheDocument();
  });

  it("stays locked while a save goes on, also after leaving and coming back", async () => {
    queue([suggestion(1), suggestion(2)]);
    let finish = () => {};
    vi.mocked(api.bulkLocationSuggestions).mockImplementation(() => new Promise((resolve) => {
      finish = () => resolve({ ok: true, confirmed: 1, rejected: 0, failed: 0 });
    }));
    const { user, router } = open();
    await user.click(await screen.findByRole("button", { name: /^Choose files/ }));
    await user.click(screen.getByRole("checkbox", { name: "Include IMG_2.jpg" }));
    await user.click(screen.getByRole("button", { name: /^Confirm 1 of 2 for/ }));
    expect(await screen.findByText("Saving…")).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Include IMG_1.jpg" })).toBeDisabled();

    await act(() => router.navigate("/assets/1"));
    await act(() => router.navigate(-1));
    expect(await screen.findByText("Saving…")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Reject 1 of 2 for/ })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Refresh" })).toBeDisabled();
    await act(async () => finish());
    expect(await screen.findByText(/1 file confirmed for/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Confirm 0 of 1 for/ })).toBeDisabled();
  });

  it("offers a retry when the first load fails", async () => {
    vi.mocked(api.listLocationSuggestions).mockRejectedValue(new Error("down"));
    const { user } = open();
    await screen.findByText("Failed to load location suggestions.");
    queue([suggestion(1)]);
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByTestId("location-shoot")).toBeInTheDocument();
  });

  it("drops a file that was decided in the list", async () => {
    queue([suggestion(1), suggestion(2)]);
    vi.mocked(api.confirmLocationSuggestion).mockResolvedValue({ ok: true });
    const { user } = open();
    await screen.findByRole("button", { name: /^Confirm 2 for/ });
    await user.click(screen.getByRole("button", { name: "One by one" }));
    await user.click(within(await screen.findByTestId("location-suggestion-row-1")).getByRole("button", { name: "Confirm" }));
    await user.click(screen.getByRole("button", { name: "By shoot" }));
    expect(await screen.findByRole("button", { name: /^Confirm 1 for/ })).toBeInTheDocument();
  });

  it("notices a replaced suggestion although the count is the same", async () => {
    queue([suggestion(1)]);
    const { queryClient } = open();
    await screen.findByTestId("location-shoot");
    expect(screen.queryByText("The queue has changed.")).not.toBeInTheDocument();
    queue([suggestion(9)]);
    await act(() => queryClient.invalidateQueries());
    expect(await screen.findByText("The queue has changed.")).toBeInTheDocument();
  });

  it("loads again when the queue shifts between two pages", async () => {
    let all = Array.from({ length: 520 }, (_, i) => suggestion(i + 1));
    let calls = 0;
    vi.mocked(api.listLocationSuggestions).mockImplementation(async (p) => {
      const { offset = 0, limit = 50 } = p ?? {};
      const page = { suggestions: all.slice(offset, offset + limit), total: all.length };
      // Twenty files are decided elsewhere after the first page.
      if (limit === 500 && ++calls === 1) all = all.slice(20);
      return page;
    });
    open();
    expect(await screen.findByRole("button", { name: /^Confirm 500 for/ })).toBeInTheDocument();
  });
});
