import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import SamePersonPage from "./SamePersonPage";
import { api, ApiError } from "../api/client";
import type { FaceCluster, FaceSamePersonPair } from "../api/types";

vi.mock("../api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../api/client")>()),
  api: {
    listFaceSamePerson: vi.fn(),
    mergeFaceCluster: vi.fn(),
    dismissFaceSamePerson: vi.fn(),
    faceCropUrl: (id: number) => `/api/v1/faces/appearances/${id}/crop`,
  },
}));

const group = (id: number, count: number, extra: Partial<FaceCluster> = {}): FaceCluster => ({
  id,
  hidden: false,
  count,
  review: 0,
  coverAppearanceId: id * 10,
  ...extra,
});
const A: FaceSamePersonPair = { first: group(3, 2), second: group(4, 5, { hidden: true }), similarity: 0.724 };
const B: FaceSamePersonPair = { first: group(6, 3), second: group(7, 2), similarity: 0.61 };
const C: FaceSamePersonPair = { first: group(8, 2), second: group(9, 2), similarity: 0.55 };

let pairs: FaceSamePersonPair[];
const drop = (id: number) => {
  pairs = pairs.filter((p) => p.first.id !== id && p.second.id !== id);
};

function renderPage(entry = "/people/same") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const router = createMemoryRouter([{ path: "/people/same", element: <SamePersonPage /> }], { initialEntries: [entry] });
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return Object.assign(router, { queryClient });
}

const button = (verb: string, a: number, b: number) =>
  screen.getByRole("button", { name: `${verb}: Unnamed group ${a} and Unnamed group ${b}` });

describe("SamePersonPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    pairs = [A, B, C];
    vi.mocked(api.listFaceSamePerson).mockImplementation(async (limit = 50, offset = 0) => ({
      pairs: pairs.slice(offset, offset + limit),
      total: pairs.length,
    }));
    vi.mocked(api.mergeFaceCluster).mockImplementation(async (id, into) => {
      drop(id);
      return { id: into };
    });
    vi.mocked(api.dismissFaceSamePerson).mockImplementation(async (id) => {
      drop(id);
      return { ok: true };
    });
  });

  it("shows both groups of a pair with their similarity and links", async () => {
    renderPage();
    const row = await screen.findByTestId("same-person-3-4");
    expect(row).toHaveTextContent("72% similar");
    expect(row).toHaveTextContent("2 faces");
    expect(row).toHaveTextContent("5 faces · Hidden");
    expect(within(row).getByRole("link", { name: /^Unnamed group 3/ })).toHaveAttribute("href", "/people/3");
    expect(within(row).getByRole("link", { name: /^Unnamed group 4/ })).toHaveAttribute("href", "/people/4");
    expect(row.querySelector("img")).toHaveAttribute("src", "/api/v1/faces/appearances/30/crop");
  });

  it("merges the smaller group into the larger one, fetches again and focuses the next row", async () => {
    renderPage();
    await screen.findByTestId("same-person-3-4");
    await userEvent.click(button("Same person", 3, 4));
    await waitFor(() => expect(screen.queryByTestId("same-person-3-4")).not.toBeInTheDocument());
    expect(api.mergeFaceCluster).toHaveBeenCalledWith(3, 4);
    expect(api.dismissFaceSamePerson).not.toHaveBeenCalled();
    expect(api.listFaceSamePerson).toHaveBeenCalledTimes(2);
    await waitFor(() => expect(screen.getByTestId("same-person-6-7")).toHaveFocus());
  });

  it("dismisses a pair, fetches again and focuses the next row", async () => {
    renderPage();
    await screen.findByTestId("same-person-6-7");
    await userEvent.click(button("Not the same", 6, 7));
    await waitFor(() => expect(screen.queryByTestId("same-person-6-7")).not.toBeInTheDocument());
    expect(api.dismissFaceSamePerson).toHaveBeenCalledWith(6, 7);
    expect(api.mergeFaceCluster).not.toHaveBeenCalled();
    expect(api.listFaceSamePerson).toHaveBeenCalledTimes(2);
    await waitFor(() => expect(screen.getByTestId("same-person-8-9")).toHaveFocus());
  });

  it("shows a server error in its row and lets the row be answered again", async () => {
    vi.mocked(api.mergeFaceCluster).mockRejectedValueOnce(new ApiError(404, "person not found"));
    renderPage();
    const row = await screen.findByTestId("same-person-3-4");
    await userEvent.click(button("Same person", 3, 4));
    expect(await within(row).findByRole("alert")).toHaveTextContent("Could not merge: person not found");
    expect(screen.getAllByRole("alert")).toHaveLength(1);
    expect(button("Same person", 3, 4)).toBeEnabled();
    await userEvent.click(button("Not the same", 3, 4));
    await waitFor(() => expect(screen.queryByTestId("same-person-3-4")).not.toBeInTheDocument());
    expect(api.dismissFaceSamePerson).toHaveBeenCalledWith(3, 4);
  });

  it("does not move the focus when a row whose answer failed leaves the list later", async () => {
    vi.mocked(api.mergeFaceCluster).mockRejectedValueOnce(new ApiError(404, "person not found"));
    const queryClient = renderPage().queryClient;
    const row = await screen.findByTestId("same-person-3-4");
    await userEvent.click(button("Same person", 3, 4));
    await within(row).findByRole("alert");
    (document.activeElement as HTMLElement).blur();
    drop(3);
    await act(() => queryClient.invalidateQueries());
    await waitFor(() => expect(row).not.toBeInTheDocument());
    expect(document.body).toHaveFocus();
  });

  it("says that no groups look alike when there are no pairs", async () => {
    pairs = [];
    renderPage();
    expect(await screen.findByText("No groups look alike.")).toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Pagination" })).not.toBeInTheDocument();
  });

  it("moves to the new last page when the last one is emptied", async () => {
    pairs = Array.from({ length: 51 }, (_, i) => ({
      first: group(100 + 2 * i, 2),
      second: group(101 + 2 * i, 2),
      similarity: 0.6,
    }));
    const router = renderPage("/people/same?page=2");
    await screen.findByTestId("same-person-200-201");
    await userEvent.click(button("Not the same", 200, 201));
    await screen.findByTestId("same-person-100-101");
    expect(router.state.location.search).toBe("");
    expect(api.listFaceSamePerson).toHaveBeenCalledWith(50, 50);
    await waitFor(() => expect(screen.getByTestId("same-person-198-199")).toHaveFocus());
  });
});
