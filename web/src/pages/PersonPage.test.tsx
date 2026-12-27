import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, Outlet } from "react-router";
import { RouterProvider } from "react-router/dom";
import PersonPage, { APPEARANCES_PAGE_SIZE } from "./PersonPage";
import { api } from "../api/client";
import type { FaceAppearance, FaceCluster } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    listFaceClusters: vi.fn(),
    getFaceCluster: vi.fn(),
    nameFaceCluster: vi.fn(),
    confirmFace: vi.fn(),
    rejectFace: vi.fn(),
    moveFace: vi.fn(),
    reviewFacesBulk: vi.fn(),
    faceCropUrl: (id: number) => `/api/v1/faces/appearances/${id}/crop`,
  },
}));

const ANNA: FaceCluster = { id: 1, name: "Anna", hidden: false, count: 2, review: 1, coverAppearanceId: 11 };
const BEN: FaceCluster = { id: 2, name: "Ben", hidden: false, count: 2, review: 0, coverAppearanceId: 21 };

function appearance(overrides: Partial<FaceAppearance> = {}): FaceAppearance {
  return {
    id: 11,
    assetId: 9,
    assetUuid: "u-9",
    fileName: "A001.MP4",
    bestFrameMs: 5000,
    firstMs: 4000,
    lastMs: 72000,
    frames: 4,
    state: "ASSIGNED",
    assignedBy: "auto",
    similarity: 0.8,
    ...overrides,
  };
}

function renderPerson() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={createMemoryRouter([{ path: "/people/:id", element: <PersonPage /> }], { initialEntries: ["/people/1"] })} />
    </QueryClientProvider>,
  );
  return queryClient;
}

describe("PersonPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.listFaceClusters).mockResolvedValue({ clusters: [ANNA, BEN], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 });
    vi.mocked(api.getFaceCluster).mockResolvedValue({
      cluster: ANNA,
      appearances: [
        appearance(),
        appearance({ id: 12, assetId: 10, fileName: "DSC01401.RAF", firstMs: 0, lastMs: 0, bestFrameMs: 0, frames: 1, state: "NEEDS_REVIEW", assignedBy: undefined, similarity: 0.52 }),
      ],
    });
  });

  it("lists the appearances as crops with file name and time range, linking to the asset", async () => {
    renderPerson();
    expect(await screen.findByRole("heading", { name: "Anna" })).toBeInTheDocument();
    const clip = await screen.findByTestId("appearance-11");
    expect(within(clip).getByRole("link", { name: "A001.MP4" })).toHaveAttribute("href", "/assets/9");
    expect(clip).toHaveTextContent("0:04–1:12");
    expect(clip.querySelector("img")).toHaveAttribute("src", "/api/v1/faces/appearances/11/crop");
    expect(screen.getByTestId("appearance-12")).toHaveTextContent("Proposed (52%)");
  });

  it("rejects a face as not this person", async () => {
    vi.mocked(api.rejectFace).mockResolvedValue({ ok: true });
    renderPerson();
    const clip = await screen.findByTestId("appearance-11");
    await userEvent.click(within(clip).getByRole("button", { name: "Not this person (A001.MP4)" }));
    await waitFor(() => expect(api.rejectFace).toHaveBeenCalledWith(11));
    await waitFor(() => expect(vi.mocked(api.getFaceCluster).mock.calls.length).toBeGreaterThan(1));
  });

  it("moves a face to another named person", async () => {
    vi.mocked(api.moveFace).mockResolvedValue({ ok: true });
    renderPerson();
    const clip = await screen.findByTestId("appearance-12");
    await userEvent.click(within(clip).getByRole("button", { name: "Move to… (DSC01401.RAF)" }));
    const dialog = await screen.findByRole("dialog");
    // The current person is not offered.
    expect(within(dialog).queryByRole("option", { name: "Anna" })).not.toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "Move" }));
    await waitFor(() => expect(api.moveFace).toHaveBeenCalledWith(12, 2));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("offers the named people once they load, even if the dialog opened first", async () => {
    let resolveNamed: (v: { clusters: FaceCluster[]; belowMinAppearances: number; smallSeenOnce: number; total: number }) => void = () => {};
    vi.mocked(api.listFaceClusters).mockReturnValue(new Promise((r) => (resolveNamed = r)));
    vi.mocked(api.moveFace).mockResolvedValue({ ok: true });
    renderPerson();
    const clip = await screen.findByTestId("appearance-12");
    await userEvent.click(within(clip).getByRole("button", { name: "Move to… (DSC01401.RAF)" }));
    const dialog = await screen.findByRole("dialog");
    resolveNamed({ clusters: [ANNA, BEN], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 });
    const move = await within(dialog).findByRole("button", { name: "Move" });
    await waitFor(() => expect(move).toBeEnabled());
    await userEvent.click(move);
    await waitFor(() => expect(api.moveFace).toHaveBeenCalledWith(12, 2));
  });

  it("pages through a person with more faces than one request returns", async () => {
    const many = Array.from({ length: APPEARANCES_PAGE_SIZE }, (_, i) => appearance({ id: 1000 + i, fileName: `C${i}.MP4` }));
    vi.mocked(api.getFaceCluster).mockImplementation((_id, _limit, offset = 0) =>
      Promise.resolve({
        cluster: { ...ANNA, count: APPEARANCES_PAGE_SIZE + 1, review: 0 },
        appearances: offset === 0 ? many : [appearance({ id: 5000, fileName: "LAST.MP4" })],
      }),
    );
    renderPerson();
    expect(await screen.findByText(`Showing 1–${APPEARANCES_PAGE_SIZE} of ${APPEARANCES_PAGE_SIZE + 1}`)).toBeInTheDocument();
    expect(api.getFaceCluster).toHaveBeenCalledWith(1, APPEARANCES_PAGE_SIZE, 0);
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(await screen.findByTestId("appearance-5000")).toBeInTheDocument();
    expect(api.getFaceCluster).toHaveBeenCalledWith(1, APPEARANCES_PAGE_SIZE, APPEARANCES_PAGE_SIZE);
    expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();
  });
  it("offers Next from the real total, not from a full page", async () => {
    const many = Array.from({ length: APPEARANCES_PAGE_SIZE }, (_, i) => appearance({ id: 1000 + i, fileName: `C${i}.MP4` }));
    vi.mocked(api.getFaceCluster).mockResolvedValue({ cluster: { ...ANNA, count: APPEARANCES_PAGE_SIZE, review: 0 }, appearances: many });
    renderPerson();
    expect(await screen.findByTestId("appearance-1000")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Next page" })).not.toBeInTheDocument();
    expect(screen.queryByText(/Showing/)).not.toBeInTheDocument();
  });

  it("offers Next when one face more than a page exists", async () => {
    const many = Array.from({ length: APPEARANCES_PAGE_SIZE }, (_, i) => appearance({ id: 1000 + i, fileName: `C${i}.MP4` }));
    vi.mocked(api.getFaceCluster).mockResolvedValue({ cluster: { ...ANNA, count: APPEARANCES_PAGE_SIZE + 1, review: 0 }, appearances: many });
    renderPerson();
    expect(await screen.findByRole("button", { name: "Next page" })).toBeEnabled();
  });

  it("says the page is empty, not the person, when the last face on a later page goes", async () => {
    const many = Array.from({ length: APPEARANCES_PAGE_SIZE }, (_, i) => appearance({ id: 1000 + i, fileName: `C${i}.MP4` }));
    let rejected = false;
    vi.mocked(api.rejectFace).mockImplementation(() => {
      rejected = true;
      return Promise.resolve({ ok: true });
    });
    vi.mocked(api.getFaceCluster).mockImplementation((_id, _limit, offset = 0) =>
      Promise.resolve({
        cluster: { ...ANNA, count: rejected ? APPEARANCES_PAGE_SIZE : APPEARANCES_PAGE_SIZE + 1, review: 0 },
        appearances: offset === 0 ? many : rejected ? [] : [appearance({ id: 5000, fileName: "LAST.MP4" })],
      }),
    );
    renderPerson();
    await userEvent.click(await screen.findByRole("button", { name: "Next page" }));
    const last = await screen.findByTestId("appearance-5000");
    await userEvent.click(within(last).getByRole("button", { name: "Not this person (LAST.MP4)" }));
    expect(await screen.findByText(/No faces on this page/)).toBeInTheDocument();
    expect(screen.queryByText("No faces left for this person.")).not.toBeInTheDocument();
    expect(screen.queryByText(/Showing/)).not.toBeInTheDocument();
    expect(screen.getByText(`${APPEARANCES_PAGE_SIZE} faces in all`)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();
    await waitFor(() => expect(screen.getByRole("button", { name: "Previous page" })).toBeEnabled());
  });

  it("does not move a face into someone else when the picked person drops out of the list", async () => {
    const CARL: FaceCluster = { id: 3, name: "Carl", hidden: false, count: 1, review: 0, coverAppearanceId: 31 };
    let people = [ANNA, BEN, CARL];
    vi.mocked(api.listFaceClusters).mockImplementation(() => Promise.resolve({ clusters: people, belowMinAppearances: 0, smallSeenOnce: 0, total: 0 }));
    const queryClient = renderPerson();
    const clip = await screen.findByTestId("appearance-12");
    await userEvent.click(within(clip).getByRole("button", { name: "Move to… (DSC01401.RAF)" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.selectOptions(within(dialog).getByRole("combobox"), "Carl");
    // Carl is merged away elsewhere and the named list refetches.
    people = [ANNA, BEN];
    await queryClient.invalidateQueries();
    await waitFor(() => expect(within(dialog).queryByRole("option", { name: "Carl" })).not.toBeInTheDocument());
    expect(within(dialog).getByRole("button", { name: "Move" })).toBeDisabled();
    expect(api.moveFace).not.toHaveBeenCalled();
  });

  it("does not retarget the preselected person when they drop out of the list", async () => {
    let people = [ANNA, BEN, { id: 3, name: "Carl", hidden: false, count: 1, review: 0 } as FaceCluster];
    vi.mocked(api.listFaceClusters).mockImplementation(() => Promise.resolve({ clusters: people, belowMinAppearances: 0, smallSeenOnce: 0, total: 0 }));
    const queryClient = renderPerson();
    const clip = await screen.findByTestId("appearance-12");
    await userEvent.click(within(clip).getByRole("button", { name: "Move to… (DSC01401.RAF)" }));
    const dialog = await screen.findByRole("dialog");
    // Anna is excluded (current person), so Ben is preselected without a pick.
    await waitFor(() => expect(within(dialog).getByRole("combobox")).toHaveValue("2"));
    people = [ANNA, { id: 3, name: "Carl", hidden: false, count: 1, review: 0 } as FaceCluster];
    await queryClient.invalidateQueries();
    await waitFor(() => expect(within(dialog).queryByRole("option", { name: "Ben" })).not.toBeInTheDocument());
    expect(within(dialog).getByRole("button", { name: "Move" })).toBeDisabled();
    expect(api.moveFace).not.toHaveBeenCalled();
  });

  it("confirms a proposed face and hides Confirm on assigned faces", async () => {
    vi.mocked(api.confirmFace).mockResolvedValue({ ok: true });
    renderPerson();
    const assigned = await screen.findByTestId("appearance-11");
    expect(within(assigned).queryByRole("button", { name: /^Confirm/ })).not.toBeInTheDocument();

    const proposed = screen.getByTestId("appearance-12");
    await userEvent.click(within(proposed).getByRole("button", { name: "Confirm (DSC01401.RAF)" }));
    await waitFor(() => expect(api.confirmFace).toHaveBeenCalledWith(12));
    await waitFor(() => expect(vi.mocked(api.getFaceCluster).mock.calls.length).toBeGreaterThan(1));
  });

  it("disables Confirm while pending and shows confirm errors on the card", async () => {
    let rejectConfirm: (e: Error) => void = () => {};
    vi.mocked(api.confirmFace).mockReturnValue(new Promise((_, rej) => (rejectConfirm = rej)));
    renderPerson();
    const proposed = await screen.findByTestId("appearance-12");
    const btn = within(proposed).getByRole("button", { name: "Confirm (DSC01401.RAF)" });
    await userEvent.click(btn);
    expect(btn).toBeDisabled();
    rejectConfirm(new Error("confirm failed"));
    expect(await within(proposed).findByRole("alert")).toHaveTextContent("confirm failed");
    expect(btn).toBeEnabled();
  });

  it("confirms all proposed faces on the current page and shows the toast with skipped count", async () => {
    vi.mocked(api.getFaceCluster).mockResolvedValue({
      cluster: { ...ANNA, review: 2 },
      appearances: [
        appearance({ id: 12, assetId: 10, fileName: "DSC01401.RAF", state: "NEEDS_REVIEW", assignedBy: undefined, similarity: 0.55 }),
        appearance({ id: 13, assetId: 11, fileName: "DSC01402.RAF", state: "NEEDS_REVIEW", assignedBy: undefined, similarity: 0.52 }),
        appearance({ id: 11, assetId: 9, fileName: "A001.MP4", state: "ASSIGNED" }),
      ],
    });
    vi.mocked(api.reviewFacesBulk).mockResolvedValue({ done: 1, skipped: [13] });
    renderPerson();
    const bulkBtn = await screen.findByRole("button", { name: "Confirm all proposed (2)" });
    await userEvent.click(bulkBtn);
    await waitFor(() => expect(api.reviewFacesBulk).toHaveBeenCalledWith([12, 13], "confirm"));
    expect(await screen.findByText("1 confirmed, 1 skipped (no longer awaiting review)")).toBeInTheDocument();
  });

  it("omits the skipped wording in the toast when nothing was skipped", async () => {
    vi.mocked(api.reviewFacesBulk).mockResolvedValue({ done: 1, skipped: [] });
    renderPerson();
    await userEvent.click(await screen.findByRole("button", { name: "Confirm all proposed (1)" }));
    await waitFor(() => expect(api.reviewFacesBulk).toHaveBeenCalledWith([12], "confirm"));
    expect(await screen.findByText("1 confirmed")).toBeInTheDocument();
    expect(screen.queryByText(/skipped/)).not.toBeInTheDocument();
  });

  it("hides Confirm all when cluster.review is 0", async () => {
    vi.mocked(api.getFaceCluster).mockResolvedValue({
      cluster: { ...ANNA, review: 0 },
      appearances: [appearance()],
    });
    renderPerson();
    await screen.findByRole("heading", { name: "Anna" });
    expect(screen.queryByRole("button", { name: /Confirm all proposed/ })).not.toBeInTheDocument();
  });

  it("hides Confirm all when the current page has no proposed faces", async () => {
    vi.mocked(api.getFaceCluster).mockResolvedValue({
      cluster: { ...ANNA, review: 5 },
      appearances: [appearance()],
    });
    renderPerson();
    await screen.findByRole("heading", { name: "Anna" });
    expect(screen.queryByRole("button", { name: /Confirm all proposed/ })).not.toBeInTheDocument();
  });

  it("disables Confirm all while pending and shows bulk errors in the header", async () => {
    let rejectBulk: (e: Error) => void = () => {};
    vi.mocked(api.reviewFacesBulk).mockReturnValue(new Promise((_, rej) => (rejectBulk = rej)));
    renderPerson();
    const btn = await screen.findByRole("button", { name: "Confirm all proposed (1)" });
    await userEvent.click(btn);
    expect(btn).toBeDisabled();
    rejectBulk(new Error("bulk failed"));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not confirm proposed faces");
    expect(btn).toBeEnabled();
  });

  it("does not dim or disable paging on a background refetch, but dims while a page change loads", async () => {
    const many = Array.from({ length: APPEARANCES_PAGE_SIZE }, (_, i) => appearance({ id: 1000 + i, fileName: `C${i}.MP4` }));
    const page0 = { cluster: { ...ANNA, count: APPEARANCES_PAGE_SIZE + 1, review: 0 }, appearances: many };
    const page1 = {
      cluster: { ...ANNA, count: APPEARANCES_PAGE_SIZE + 1, review: 0 },
      appearances: [appearance({ id: 5000, fileName: "LAST.MP4" })],
    };
    let pendingResolve: (() => void) | null = null;
    vi.mocked(api.getFaceCluster).mockResolvedValue(page0);

    const queryClient = renderPerson();
    const firstItem = await screen.findByTestId("appearance-1000");
    const list = firstItem.closest("ul");
    expect(list).not.toBeNull();
    expect(list).not.toHaveClass("opacity-70");
    expect(screen.getByRole("button", { name: "Next page" })).toBeEnabled();

    // Pause the background refetch and verify no dimming, no loading screen, and Next stays enabled.
    vi.mocked(api.getFaceCluster).mockImplementationOnce(
      () => new Promise((r) => { pendingResolve = () => r(page0); }),
    );
    void queryClient.invalidateQueries({ queryKey: ["face-cluster"] });
    await waitFor(() => expect(pendingResolve).not.toBeNull());
    expect(screen.queryByText("Loading person…")).not.toBeInTheDocument();
    expect(list).not.toHaveClass("opacity-70");
    expect(screen.getByRole("button", { name: "Next page" })).toBeEnabled();
    pendingResolve!();
    pendingResolve = null;

    // Pause the page change and verify the list dims and Previous is disabled until page 1 arrives.
    vi.mocked(api.getFaceCluster).mockImplementationOnce(
      () => new Promise((r) => { pendingResolve = () => r(page1); }),
    );
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    await waitFor(() => expect(list).toHaveClass("opacity-70"));
    expect(screen.getByRole("button", { name: "Previous page" })).toBeDisabled();
    pendingResolve!();

    const lastItem = await screen.findByTestId("appearance-5000");
    expect(lastItem.closest("ul")).not.toHaveClass("opacity-70");
    expect(screen.getByRole("button", { name: "Previous page" })).toBeEnabled();
  });
});

// Two pages of faces for Anna, told apart by their ids.
function twoPages(cluster: FaceCluster = ANNA) {
  return (id: number, _limit?: number, offset = 0) =>
    Promise.resolve({
      cluster: { ...(id === BEN.id ? BEN : cluster), count: APPEARANCES_PAGE_SIZE + 1, review: 0 },
      appearances: [appearance({ id: id * 1000 + offset, assetId: id * 1000 + offset, fileName: `P${id}-${offset}.MP4` })],
    });
}

function renderApp(url = "/people/1") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const router = createMemoryRouter(
    [
      {
        path: "/",
        // Like Layout, <main> is what scrolls and it outlives the routes.
        element: (
          <main>
            <Outlet />
          </main>
        ),
        children: [
          { path: "people/:id", element: <PersonPage /> },
          { path: "assets/:id", element: <p>asset page</p> },
        ],
      },
    ],
    { initialEntries: [url] },
  );
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return { router, queryClient };
}

const FIRST = "appearance-1000";
const SECOND = `appearance-${1000 + APPEARANCES_PAGE_SIZE}`;
const main = () => screen.getByRole("main");
function scrollTo(top: number) {
  main().scrollTop = top;
  fireEvent.scroll(main());
}

describe("PersonPage paging and history", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.sessionStorage.clear();
    vi.mocked(api.listFaceClusters).mockResolvedValue({ clusters: [ANNA, BEN], belowMinAppearances: 0, smallSeenOnce: 0, total: 0 });
    vi.mocked(api.getFaceCluster).mockImplementation(twoPages());
  });

  it("returns to the second page on Back from an asset", async () => {
    const { router } = renderApp();
    await userEvent.click(await screen.findByRole("button", { name: "Next page" }));
    const face = await screen.findByTestId(SECOND);
    expect(router.state.location.search).toBe("?page=2");
    await userEvent.click(within(face).getByRole("link", { name: `P1-${APPEARANCES_PAGE_SIZE}.MP4` }));
    expect(screen.getByText("asset page")).toBeInTheDocument();
    await act(() => router.navigate(-1));
    expect(await screen.findByTestId(SECOND)).toBeInTheDocument();
    expect(screen.queryByTestId(FIRST)).not.toBeInTheDocument();
  });

  it("requests the second page's offset when opened with ?page=2", async () => {
    renderApp("/people/1?page=2");
    expect(await screen.findByTestId(SECOND)).toBeInTheDocument();
    expect(api.getFaceCluster).toHaveBeenCalledWith(1, APPEARANCES_PAGE_SIZE, APPEARANCES_PAGE_SIZE);
    expect(api.getFaceCluster).not.toHaveBeenCalledWith(1, APPEARANCES_PAGE_SIZE, 0);
  });

  it("offers Previous from a page past the end", async () => {
    vi.mocked(api.getFaceCluster).mockImplementation((_id, _limit, offset = 0) =>
      Promise.resolve({ cluster: ANNA, appearances: offset === 0 ? [appearance()] : [] }),
    );
    renderApp("/people/1?page=2");
    expect(await screen.findByText(/No faces on this page/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Previous page" }));
    expect(await screen.findByTestId("appearance-11")).toBeInTheDocument();
  });

  it("lands on the first page of the surviving person after a merge", async () => {
    vi.mocked(api.nameFaceCluster).mockResolvedValue({ ...BEN });
    const { router } = renderApp("/people/1?page=2");
    await screen.findByTestId(SECOND);
    await userEvent.click(screen.getByRole("button", { name: "Rename" }));
    const input = screen.getByRole("textbox", { name: "Name for Anna" });
    await userEvent.clear(input);
    await userEvent.type(input, "Ben{Enter}");
    expect(await screen.findByTestId("appearance-2000")).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/people/2");
    expect(router.state.location.search).toBe("");
    expect(api.getFaceCluster).not.toHaveBeenCalledWith(2, APPEARANCES_PAGE_SIZE, APPEARANCES_PAGE_SIZE);
  });

  it("starts Next and Previous at the top, and restores the place on Back and Forward", async () => {
    const { router, queryClient } = renderApp();
    await screen.findByTestId(FIRST);
    scrollTo(640);
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    await screen.findByTestId(SECOND);
    expect(main().scrollTop).toBe(0);
    scrollTo(300);
    await userEvent.click(screen.getByRole("button", { name: "Previous page" }));
    await screen.findByTestId(FIRST);
    expect(main().scrollTop).toBe(0);

    await act(() => router.navigate(-1));
    await screen.findByTestId(SECOND);
    expect(main().scrollTop).toBe(300);
    await act(() => router.navigate(-1));
    await screen.findByTestId(FIRST);
    expect(main().scrollTop).toBe(640);
    await act(() => router.navigate(1));
    await screen.findByTestId(SECOND);
    expect(main().scrollTop).toBe(300);

    // Back from an asset, with the faces no longer cached.
    await act(() => router.navigate("/assets/9"));
    main().scrollTop = 0;
    queryClient.removeQueries({ queryKey: ["face-cluster"] });
    let arrive = () => {};
    vi.mocked(api.getFaceCluster).mockImplementation(
      (id, limit, offset) => new Promise((resolve) => (arrive = () => resolve(twoPages()(id, limit, offset)))),
    );
    await act(() => router.navigate(-1));
    expect(screen.getByText("Loading person…")).toBeInTheDocument();
    expect(main().scrollTop).toBe(0);
    await act(async () => arrive());
    await screen.findByTestId(SECOND);
    await waitFor(() => expect(main().scrollTop).toBe(300));
  });
});
