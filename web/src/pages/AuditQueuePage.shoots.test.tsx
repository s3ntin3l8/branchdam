import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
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

function open(path = "/audit?tab=locations") {
  const router = createMemoryRouter(
    [{ path: "/audit", element: <AuditQueuePage /> }, { path: "/assets/:id", element: <div>asset page</div> }],
    { initialEntries: [path] },
  );
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return { user: userEvent.setup(), router };
}

const queue = (suggestions: LocationSuggestion[]) =>
  vi.mocked(api.listLocationSuggestions).mockResolvedValue({ suggestions, total: suggestions.length });

beforeEach(() => {
  vi.mocked(api.listLocationSuggestions).mockReset();
  vi.mocked(api.bulkLocationSuggestions).mockReset().mockResolvedValue({ ok: true, confirmed: 0, rejected: 0, failed: 0 });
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
      suggestions: all.slice(p?.offset ?? 0, (p?.offset ?? 0) + 500), total: 501,
    }));
    const { user } = open();
    await user.click(await screen.findByRole("button", { name: /^Confirm 501 for/ }));
    await waitFor(() => expect(api.bulkLocationSuggestions).toHaveBeenCalledTimes(2));
    expect(vi.mocked(api.bulkLocationSuggestions).mock.calls.map(([b]) => b.ids.length)).toEqual([500, 1]);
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
});
