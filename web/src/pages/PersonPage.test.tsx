import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import PersonPage from "./PersonPage";
import { api } from "../api/client";
import type { FaceAppearance, FaceCluster } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    listFaceClusters: vi.fn(),
    getFaceCluster: vi.fn(),
    nameFaceCluster: vi.fn(),
    rejectFace: vi.fn(),
    moveFace: vi.fn(),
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
}

describe("PersonPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.listFaceClusters).mockResolvedValue({ clusters: [ANNA, BEN] });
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
    await userEvent.click(within(clip).getByRole("button", { name: "Not Anna in A001.MP4" }));
    await waitFor(() => expect(api.rejectFace).toHaveBeenCalledWith(11));
    await waitFor(() => expect(vi.mocked(api.getFaceCluster).mock.calls.length).toBeGreaterThan(1));
  });

  it("moves a face to another named person", async () => {
    vi.mocked(api.moveFace).mockResolvedValue({ ok: true });
    renderPerson();
    const clip = await screen.findByTestId("appearance-12");
    await userEvent.click(within(clip).getByRole("button", { name: "Move the face in DSC01401.RAF to…" }));
    const dialog = await screen.findByRole("dialog");
    // The current person is not offered.
    expect(within(dialog).queryByRole("option", { name: "Anna" })).not.toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "Move" }));
    await waitFor(() => expect(api.moveFace).toHaveBeenCalledWith(12, 2));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });
});
