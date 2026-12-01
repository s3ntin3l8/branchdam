import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import AssetTagsPanel from "./AssetTagsPanel";
import { api } from "../api/client";

vi.mock("../api/client", () => ({
  api: {
    listAssetTags: vi.fn(),
    listAssetAnnotations: vi.fn(),
    addAssetTag: vi.fn(),
    deleteAssetTag: vi.fn(),
    putAssetDescription: vi.fn(),
  },
}));

function renderPanel() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <MemoryRouter>
      <QueryClientProvider client={queryClient}>
        <AssetTagsPanel assetId={7} />
      </QueryClientProvider>
    </MemoryRouter>,
  );
}

describe("AssetTagsPanel", () => {
  it("shows an AI badge and lets a user add and remove a tag", async () => {
    vi.mocked(api.listAssetTags).mockResolvedValue({
      tags: [
        { id: 1, nodeId: 7, tag: "night", source: "assistant", createdByUserId: 2, createdAt: 1 },
        { id: 2, nodeId: 7, tag: "kept", source: "user", createdByUserId: 3, createdAt: 2 },
      ],
    });
    vi.mocked(api.listAssetAnnotations).mockResolvedValue({
      annotations: [
        {
          id: 4,
          nodeId: 7,
          kind: "description",
          text: "a dark pier",
          source: "assistant",
          createdByUserId: 2,
          createdAt: 1,
          updatedAt: 1,
        },
        {
          id: 5,
          nodeId: 7,
          kind: "description",
          text: "my note",
          source: "user",
          createdByUserId: 3,
          createdAt: 2,
          updatedAt: 2,
        },
      ],
    });
    vi.mocked(api.addAssetTag).mockResolvedValue({
      id: 3, nodeId: 7, tag: "dawn", source: "user", createdByUserId: 3, createdAt: 3,
    });
    vi.mocked(api.deleteAssetTag).mockResolvedValue({ ok: true });

    renderPanel();
    expect(await screen.findByText("night")).toBeInTheDocument();
    expect(screen.getByText("a dark pier")).toBeInTheDocument();
    expect(screen.getByText("my note")).toBeInTheDocument();
    expect(screen.getAllByText("AI")).toHaveLength(2);

    await userEvent.type(screen.getByLabelText("Add tag"), "dawn");
    await userEvent.click(screen.getByRole("button", { name: "Add tag" }));
    expect(api.addAssetTag).toHaveBeenCalledWith(7, "dawn");

    await userEvent.click(screen.getByRole("button", { name: "Remove tag kept" }));
    expect(api.deleteAssetTag).toHaveBeenCalledWith(7, "kept");
  });

  it("edits the user's own description", async () => {
    vi.mocked(api.listAssetTags).mockResolvedValue({ tags: [] });
    vi.mocked(api.listAssetAnnotations).mockResolvedValue({
      annotations: [
        { id: 5, nodeId: 7, kind: "description", text: "my note", source: "user", createdByUserId: 3, createdAt: 2, updatedAt: 2 },
      ],
    });
    vi.mocked(api.putAssetDescription).mockResolvedValue({
      id: 5, nodeId: 7, kind: "description", text: "my pier", source: "user", createdByUserId: 3, createdAt: 2, updatedAt: 3,
    });

    renderPanel();
    await userEvent.click(await screen.findByRole("button", { name: "Edit your description" }));
    const box = screen.getByLabelText("Your description");
    expect(box).toHaveValue("my note");
    await userEvent.clear(box);
    await userEvent.type(box, "my pier");
    await userEvent.click(screen.getByRole("button", { name: "Save description" }));
    expect(api.putAssetDescription).toHaveBeenCalledWith(7, "my pier");
  });

  it("shows where projected tags came from", async () => {
    vi.mocked(api.listAssetTags).mockResolvedValue({
      tags: [
        { id: 1, nodeId: 7, tag: "lisbon", source: "embedded", createdByUserId: 1, createdAt: 1 },
        { id: 2, nodeId: 7, tag: "beach", source: "lineage", createdByUserId: 1, createdAt: 1, sourceNodeId: 3 },
        { id: 3, nodeId: 7, tag: "dog", source: "auto", createdByUserId: 1, createdAt: 1, confidence: 0.823, model: "clip" },
      ],
    });
    vi.mocked(api.listAssetAnnotations).mockResolvedValue({ annotations: [] });

    renderPanel();
    expect(await screen.findByText("from file")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "from #3" })).toHaveAttribute("href", "/assets/3");
    expect(screen.getByText("auto 0.82")).toHaveAttribute("title", "Machine tag (clip)");
    expect(screen.queryByText("AI")).not.toBeInTheDocument();
  });
});
