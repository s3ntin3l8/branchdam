import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { api } from "../api/client";
import AssetPeoplePanel from "./AssetPeoplePanel";

vi.mock("../api/client", () => ({
  api: {
    getAssetPeople: vi.fn(),
    deleteAssetPerson: vi.fn(),
    getAssetFaces: vi.fn(() => Promise.resolve({ faces: [] })),
    faceCropUrl: (id: number) => `/api/v1/faces/appearances/${id}/crop`,
  },
}));

function renderPanel() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}><MemoryRouter><AssetPeoplePanel assetId={7} /></MemoryRouter></QueryClientProvider>);
}

describe("AssetPeoplePanel", () => {
  it("links people to the list filter and removes only the selected person", async () => {
    vi.mocked(api.getAssetPeople).mockResolvedValue({ people: [{ name: "Alice & Bob", source:"immich", createdAt:1 }] });
    vi.mocked(api.deleteAssetPerson).mockResolvedValue({ ok: true });
    renderPanel();
    const chip = await screen.findByRole("link", { name:"Alice & Bob" });
    expect(chip).toHaveAttribute("href", "/assets?person=Alice%20%26%20Bob");
    await userEvent.click(screen.getByRole("button", { name:"Remove Alice & Bob from this asset" }));
    await waitFor(() => expect(api.deleteAssetPerson).toHaveBeenCalledWith(7, "Alice & Bob"));
  });
  it("shows the empty state", async () => {
    vi.mocked(api.getAssetPeople).mockResolvedValue({ people: [] });
    renderPanel();
    expect(await screen.findByText("No recognised people.")).toBeInTheDocument();
  });
  it("hints at face-recognised people and shows the face strip linking to each person", async () => {
    vi.mocked(api.getAssetPeople).mockResolvedValue({
      people: [
        { name: "Anna", source: "faces", createdAt: 1 },
        { name: "Carl", source: "user", createdAt: 1 },
      ],
    });
    vi.mocked(api.getAssetFaces).mockResolvedValue({
      faces: [
        { id: 11, clusterId: 3, name: "Anna", hidden: false, bestFrameMs: 5000, firstMs: 4000, lastMs: 72000, frames: 4, state: "ASSIGNED", assignedBy: "auto", similarity: 0.8, box: [0, 0, 1, 1] },
        { id: 12, clusterId: 5, hidden: false, bestFrameMs: 0, firstMs: 0, lastMs: 0, frames: 1, state: "UNNAMED", similarity: 0, box: [0, 0, 1, 1] },
        { id: 13, clusterId: 3, name: "Anna", hidden: false, bestFrameMs: 0, firstMs: 0, lastMs: 0, frames: 1, state: "REJECTED", similarity: 0, box: [0, 0, 1, 1] },
      ],
    });
    renderPanel();
    const anna = (await screen.findByRole("link", { name: "Anna" })).closest("li")!;
    expect(anna).toHaveTextContent("Recognised");
    expect(screen.getByRole("link", { name: "Carl" }).closest("li")).not.toHaveTextContent("Recognised");

    const strip = await screen.findByRole("list", { name: "Faces in this asset" });
    const face = await screen.findByTestId("asset-face-11");
    expect(face).toHaveTextContent("Anna");
    expect(face).toHaveTextContent("0:04–1:12");
    expect(face.querySelector("a")).toHaveAttribute("href", "/people/3");
    expect(face.querySelector("img")).toHaveAttribute("src", "/api/v1/faces/appearances/11/crop");
    expect(screen.getByTestId("asset-face-12")).toHaveTextContent("Unnamed");
    expect(screen.getByTestId("asset-face-12").querySelector("a")).toHaveAttribute("href", "/people/5");
    // A rejected face is not shown.
    expect(screen.queryByTestId("asset-face-13")).not.toBeInTheDocument();
    expect(strip.children).toHaveLength(2);
  });
});
