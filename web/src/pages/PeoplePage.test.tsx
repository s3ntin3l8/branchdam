import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import PeoplePage from "./PeoplePage";
import PersonPage from "./PersonPage";
import { api } from "../api/client";
import type { FaceCluster, FaceClusterQuery } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    listFaceClusters: vi.fn(),
    listFaceSamePerson: vi.fn(),
    getFaceCluster: vi.fn(),
    nameFaceCluster: vi.fn(),
    mergeFaceCluster: vi.fn(),
    hideFaceCluster: vi.fn(),
    unhideFaceCluster: vi.fn(),
    forgetFaceCluster: vi.fn(),
    faceCropUrl: (id: number) => `/api/v1/faces/appearances/${id}/crop`,
  },
}));

const ANNA: FaceCluster = { id: 1, name: "Anna", hidden: false, count: 4, review: 1, coverAppearanceId: 11 };
const BEN: FaceCluster = { id: 2, name: "Ben", hidden: false, count: 2, review: 0, coverAppearanceId: 21 };
const STRANGER: FaceCluster = { id: 3, hidden: false, count: 3, review: 0, coverAppearanceId: 31 };
const HIDDEN: FaceCluster = { id: 5, hidden: true, count: 2, review: 0, coverAppearanceId: 51 };

function renderPeople(entry = "/people") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const router = createMemoryRouter(
    [
      { path: "/people", element: <PeoplePage /> },
      { path: "/people/:id", element: <PersonPage /> },
    ],
    { initialEntries: [entry] },
  );
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return router;
}

describe("PeoplePage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.listFaceSamePerson).mockResolvedValue({ pairs: [], total: 0 });
    vi.mocked(api.listFaceClusters).mockImplementation(async (q: FaceClusterQuery = {}) => {
      if (q.includeHidden) return { clusters: [ANNA, BEN, STRANGER, HIDDEN], belowMinAppearances: 0, smallSeenOnce: 0, total: 4 };
      if (q.named === "yes") return { clusters: [ANNA, BEN], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 };
      return { clusters: [ANNA, BEN, STRANGER], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 };
    });
  });

  it("shows a grid of people with cover crop, name or Unnamed, count and review badge", async () => {
    renderPeople();
    const anna = await screen.findByTestId("person-1");
    expect(anna).toHaveTextContent("Anna");
    expect(anna).toHaveTextContent("4 faces");
    expect(anna).toHaveTextContent("1 to review");
    expect(anna.querySelector("img")).toHaveAttribute("src", "/api/v1/faces/appearances/11/crop");
    expect(within(anna).getByRole("link", { name: "Open Anna, 1 to review" })).toHaveAttribute("href", "/people/1");
    const stranger = screen.getByTestId("person-3");
    expect(stranger).toHaveTextContent("Unnamed");
    expect(stranger).not.toHaveTextContent("to review");
    // Named first, in the server's order.
    const cards = screen.getAllByTestId(/^person-/).map((el) => el.dataset.testid);
    expect(cards).toEqual(["person-1", "person-2", "person-3"]);
  });

  it("shows hidden people only with Show hidden", async () => {
    renderPeople();
    await screen.findByTestId("person-1");
    expect(screen.queryByTestId("person-5")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("checkbox", { name: "Show hidden" }));
    const hidden = await screen.findByTestId("person-5");
    expect(hidden).toHaveTextContent("Hidden");
    expect(api.listFaceClusters).toHaveBeenCalledWith(expect.objectContaining({ includeHidden: true }));
    await userEvent.click(within(hidden).getByRole("button", { name: "Unhide Unnamed" }));
    await waitFor(() => expect(api.unhideFaceCluster).toHaveBeenCalledWith(5));
  });

  it("says how many people seen once are hidden when no one is listed, and shows them on request", async () => {
    const ONCE: FaceCluster = { id: 7, hidden: false, count: 1, review: 0, coverAppearanceId: 71 };
    vi.mocked(api.listFaceClusters).mockImplementation(async (q: FaceClusterQuery = {}) => {
      if (q.named === "yes") return { clusters: [], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 };
      if (q.minAppearances === 1) return { clusters: [ONCE], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 };
      return { clusters: [], belowMinAppearances: 1, smallSeenOnce: 0, total: 0 };
    });
    renderPeople();
    expect(await screen.findByText(/1 person seen only once isn't listed/)).toBeInTheDocument();
    expect(screen.queryByText(/No people yet/)).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Show them" }));
    expect(await screen.findByTestId("person-7")).toHaveTextContent("Unnamed");
    expect(screen.getByRole("checkbox", { name: "Show people seen once" })).toBeChecked();
    // The hidden people follow the same threshold, so a hidden person seen once can be unhidden.
    await userEvent.click(screen.getByRole("checkbox", { name: "Show hidden" }));
    await waitFor(() =>
      expect(api.listFaceClusters).toHaveBeenCalledWith(expect.objectContaining({ includeHidden: true, minAppearances: 1 })),
    );
  });

  it("offers Show people seen once with a count alongside listed people", async () => {
    vi.mocked(api.listFaceClusters).mockImplementation(async (q: FaceClusterQuery = {}) => {
      if (q.named === "yes") return { clusters: [ANNA, BEN], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 };
      return { clusters: [ANNA, BEN, STRANGER], belowMinAppearances: 3, smallSeenOnce: 0, total: 3 };
    });
    renderPeople();
    await screen.findByTestId("person-1");
    await userEvent.click(screen.getByRole("checkbox", { name: "Show people seen once (3)" }));
    expect(api.listFaceClusters).toHaveBeenCalledWith(expect.objectContaining({ minAppearances: 1 }));
  });

  it("counts a hidden person seen once under Show hidden, so they can be shown and unhidden", async () => {
    const HIDDEN_ONCE: FaceCluster = { id: 8, hidden: true, count: 1, review: 0, coverAppearanceId: 81 };
    vi.mocked(api.listFaceClusters).mockImplementation(async (q: FaceClusterQuery = {}) => {
      if (q.named === "yes") return { clusters: [], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 };
      if (q.includeHidden) return q.minAppearances === 1 ? { clusters: [HIDDEN_ONCE], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 } : { clusters: [], belowMinAppearances: 1, smallSeenOnce: 0, total: 0 };
      return { clusters: [], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 };
    });
    renderPeople();
    expect(await screen.findByText(/No people yet/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("checkbox", { name: "Show hidden" }));
    await userEvent.click(await screen.findByRole("checkbox", { name: "Show people seen once (1)" }));
    const person = await screen.findByTestId("person-8");
    await userEvent.click(within(person).getByRole("button", { name: "Unhide Unnamed" }));
    await waitFor(() => expect(api.unhideFaceCluster).toHaveBeenCalledWith(8));
  });

  it("keeps the no-people message when nothing is hidden", async () => {
    vi.mocked(api.listFaceClusters).mockResolvedValue({ clusters: [], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 });
    renderPeople();
    expect(await screen.findByText(/No people yet/)).toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: /Show people seen once/ })).not.toBeInTheDocument();
  });

  it("leaves small background faces out of people seen once until asked for", async () => {
    const SMALL: FaceCluster = { id: 9, hidden: false, count: 1, review: 0, coverAppearanceId: 91 };
    vi.mocked(api.listFaceClusters).mockImplementation(async (q: FaceClusterQuery = {}) => {
      if (q.named === "yes") return { clusters: [ANNA], belowMinAppearances: 0, smallSeenOnce: 0, total: 1 };
      if (q.minAppearances !== 1) return { clusters: [ANNA], belowMinAppearances: 3, smallSeenOnce: 0, total: 1 };
      if (q.hideSmall) return { clusters: [ANNA, STRANGER], belowMinAppearances: 0, smallSeenOnce: 2, total: 2 };
      return { clusters: [ANNA, STRANGER, SMALL], belowMinAppearances: 0, smallSeenOnce: 2, total: 3 };
    });
    const router = renderPeople();
    await screen.findByTestId("person-1");
    expect(screen.queryByRole("checkbox", { name: /Include small background faces/ })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("checkbox", { name: "Show people seen once (3)" }));
    const include = await screen.findByRole("checkbox", { name: "Include small background faces (2)" });
    expect(api.listFaceClusters).toHaveBeenCalledWith(expect.objectContaining({ minAppearances: 1, hideSmall: true }));
    expect(screen.queryByTestId("person-9")).not.toBeInTheDocument();
    await userEvent.click(include);
    expect(await screen.findByTestId("person-9")).toBeInTheDocument();
    const last = vi.mocked(api.listFaceClusters).mock.calls.map(([q]) => q ?? {}).filter((q) => q.named !== "yes").pop();
    expect(last).toMatchObject({ minAppearances: 1 });
    expect(last).not.toHaveProperty("hideSmall");
    expect(router.state.location.search).toBe("?seenOnce=1&small=1");
  });

  it("offers the small background faces when everyone seen once is small", async () => {
    const SMALL: FaceCluster = { id: 9, hidden: false, count: 1, review: 0, coverAppearanceId: 91 };
    vi.mocked(api.listFaceClusters).mockImplementation(async (q: FaceClusterQuery = {}) => {
      if (q.named === "yes") return { clusters: [], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 };
      if (q.hideSmall) return { clusters: [], belowMinAppearances: 0, smallSeenOnce: 2, total: 0 };
      return { clusters: [SMALL], belowMinAppearances: 0, smallSeenOnce: 2, total: 1 };
    });
    const router = renderPeople("/people?seenOnce=1&page=2");
    expect(await screen.findByText(/2 people seen once are only small background faces/)).toBeInTheDocument();
    expect(screen.queryByText(/No people yet/)).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Include them" }));
    expect(await screen.findByTestId("person-9")).toBeInTheDocument();
    expect(router.state.location.search).toBe("?seenOnce=1&small=1");
  });

  it("renames inline on Enter", async () => {
    vi.mocked(api.nameFaceCluster).mockResolvedValue({ id: 3 });
    const router = renderPeople();
    const stranger = await screen.findByTestId("person-3");
    await userEvent.click(within(stranger).getByRole("button", { name: "Unnamed" }));
    await userEvent.type(within(stranger).getByRole("textbox", { name: "Name for Unnamed" }), "Carla{Enter}");
    await waitFor(() => expect(api.nameFaceCluster).toHaveBeenCalledWith(3, "Carla"));
    // Same id back: a plain rename stays on the page.
    expect(router.state.location.pathname).toBe("/people");
  });

  it("navigates to the surviving person when a rename merges, with a toast", async () => {
    vi.mocked(api.nameFaceCluster).mockResolvedValue({ id: 1 });
    vi.mocked(api.getFaceCluster).mockResolvedValue({ cluster: { ...ANNA, count: 7 }, appearances: [] });
    const router = renderPeople();
    const stranger = await screen.findByTestId("person-3");
    await userEvent.click(within(stranger).getByRole("button", { name: "Unnamed" }));
    await userEvent.type(within(stranger).getByRole("textbox", { name: "Name for Unnamed" }), "Anna{Enter}");
    await waitFor(() => expect(router.state.location.pathname).toBe("/people/1"));
    expect(await screen.findByRole("status")).toHaveTextContent("Merged into Anna");
    expect(api.getFaceCluster).toHaveBeenCalledWith(1, expect.any(Number), 0);
  });

  it("says a hidden person's new faces are hidden too, with an Unhide button", async () => {
    vi.mocked(api.hideFaceCluster).mockResolvedValue({ ok: true, collected: 0 });
    vi.mocked(api.unhideFaceCluster).mockResolvedValue({ ok: true });
    renderPeople();
    const ben = await screen.findByTestId("person-2");
    await userEvent.click(within(ben).getByRole("button", { name: "Hide Ben" }));
    await waitFor(() => expect(api.hideFaceCluster).toHaveBeenCalledWith(2));
    const status = await screen.findByRole("status");
    expect(status).toHaveTextContent("Hidden. New faces of this person will be hidden too.");
    expect(status).not.toHaveTextContent("seen once");
    await userEvent.click(within(status).getByRole("button", { name: "Unhide" }));
    await waitFor(() => expect(api.unhideFaceCluster).toHaveBeenCalledWith(2));
    await waitFor(() => expect(screen.queryByRole("status")).not.toBeInTheDocument());
  });

  it.each([
    ["Hide Ben", "Could not hide: boom", () => vi.mocked(api.hideFaceCluster).mockRejectedValue(new Error("boom")), "person-2"],
    ["Unhide Unnamed", "Could not unhide: boom", () => vi.mocked(api.unhideFaceCluster).mockRejectedValue(new Error("boom")), "person-5"],
  ])("says so when %s on a card fails", async (name, message, fail, card) => {
    fail();
    renderPeople("/people?hidden=1");
    await userEvent.click(within(await screen.findByTestId(card)).getByRole("button", { name }));
    expect(await screen.findByText(message)).toBeInTheDocument();
  });

  it.each([
    [1, "1 similar face seen once was hidden as well."],
    [3, "3 similar faces seen once were hidden as well."],
  ])("says how many faces seen once were hidden as well (%i)", async (collected, text) => {
    vi.mocked(api.hideFaceCluster).mockResolvedValue({ ok: true, collected });
    // The card leaves the list before the response arrives.
    let hidden = false;
    vi.mocked(api.listFaceClusters).mockImplementation(async () => ({
      clusters: hidden ? [ANNA] : [ANNA, BEN],
      belowMinAppearances: 0,
      smallSeenOnce: 0,
      total: hidden ? 1 : 2,
    }));
    renderPeople();
    const ben = await screen.findByTestId("person-2");
    hidden = true;
    await userEvent.click(within(ben).getByRole("button", { name: "Hide Ben" }));
    expect(await screen.findByRole("status")).toHaveTextContent(
      `Hidden. New faces of this person will be hidden too. ${text}`,
    );
  });

  it("merges into a named person picked from the list", async () => {
    vi.mocked(api.mergeFaceCluster).mockResolvedValue({ id: 2 });
    renderPeople();
    const stranger = await screen.findByTestId("person-3");
    await userEvent.click(within(stranger).getByRole("button", { name: "Merge into… (Unnamed)" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.selectOptions(within(dialog).getByRole("combobox", { name: "Person" }), "Ben");
    await userEvent.click(within(dialog).getByRole("button", { name: "Merge" }));
    await waitFor(() => expect(api.mergeFaceCluster).toHaveBeenCalledWith(3, 2));
    expect(await screen.findByRole("status")).toHaveTextContent("Merged into Ben");
  });

  it("asks before forgetting a person, stating their face data is deleted", async () => {
    vi.mocked(api.forgetFaceCluster).mockResolvedValue({ ok: true });
    renderPeople();
    const anna = await screen.findByTestId("person-1");
    await userEvent.click(within(anna).getByRole("button", { name: "Forget Anna" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent(/Delete all face data of Anna/);
    expect(api.forgetFaceCluster).not.toHaveBeenCalled();
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.forgetFaceCluster).not.toHaveBeenCalled();

    await userEvent.click(within(anna).getByRole("button", { name: "Forget Anna" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent(
      "If they appear in new footage, they show up again as a new person. To stop seeing them, use Hide instead.",
    );
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Forget" }));
    await waitFor(() => expect(api.forgetFaceCluster).toHaveBeenCalledWith(1));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  // total people, 100 to a page, served by offset.
  function servePages(total: () => number) {
    vi.mocked(api.listFaceClusters).mockImplementation(async (q: FaceClusterQuery = {}) => {
      const offset = q.offset ?? 0;
      const n = Math.max(0, Math.min(q.limit ?? 100, total() - offset));
      const clusters = Array.from({ length: n }, (_, i) => ({ ...STRANGER, id: 1000 + offset + i }));
      return { clusters: q.named === "yes" ? [] : clusters, belowMinAppearances: 2, smallSeenOnce: 0, total: total() };
    });
  }

  it("asks for the page in the URL and links the other pages", async () => {
    servePages(() => 250);
    const router = renderPeople("/people?page=2");
    await screen.findByTestId("person-1100");
    expect(api.listFaceClusters).toHaveBeenCalledWith({ limit: 100, offset: 100 });
    expect(screen.getByRole("button", { name: "Page 3" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Page 1" }));
    await screen.findByTestId("person-1000");
    expect(router.state.location.search).toBe("");
  });

  it.each(["Show hidden", "Show people seen once"])(
    "restores both checkboxes from the URL, and changing %s returns to page 1",
    async (name) => {
      servePages(() => 250);
      const router = renderPeople("/people?page=2&hidden=1&seenOnce=1");
      await screen.findByTestId("person-1100");
      expect(screen.getByRole("checkbox", { name: "Show hidden" })).toBeChecked();
      expect(screen.getByRole("checkbox", { name: "Show people seen once" })).toBeChecked();
      expect(api.listFaceClusters).toHaveBeenCalledWith({ includeHidden: true, minAppearances: 1, hideSmall: true, limit: 100, offset: 100 });
      await userEvent.click(screen.getByRole("checkbox", { name }));
      await screen.findByTestId("person-1000");
      expect(new URLSearchParams(router.state.location.search).has("page")).toBe(false);
    },
  );

  it("moves to the new last page when the last page is emptied", async () => {
    let total = 201;
    servePages(() => total);
    vi.mocked(api.hideFaceCluster).mockImplementation(async () => {
      total = 200;
      return { ok: true, collected: 0 };
    });
    const router = renderPeople("/people?page=3");
    const last = await screen.findByTestId("person-1200");
    await userEvent.click(within(last).getByRole("button", { name: "Hide Unnamed" }));
    await screen.findByTestId("person-1100");
    expect(router.state.location.search).toBe("?page=2");
  });

  it("links to the probably-same pairs when there is one", async () => {
    vi.mocked(api.listFaceSamePerson).mockResolvedValue({ pairs: [], total: 1 });
    renderPeople();
    expect(await screen.findByRole("link", { name: "Same person? (1)" })).toHaveAttribute("href", "/people/same");
  });

  it("has no link without a pair", async () => {
    renderPeople();
    await screen.findByTestId("person-1");
    await waitFor(() => expect(api.listFaceSamePerson).toHaveBeenCalled());
    expect(screen.queryByRole("link", { name: /Same person/ })).not.toBeInTheDocument();
  });

  it("still lists people, without a link, when the pair count fails", async () => {
    vi.mocked(api.listFaceSamePerson).mockRejectedValue(new Error("boom"));
    renderPeople();
    await screen.findByTestId("person-1");
    await waitFor(() => expect(api.listFaceSamePerson).toHaveBeenCalled());
    expect(screen.queryByRole("link", { name: /Same person/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});
