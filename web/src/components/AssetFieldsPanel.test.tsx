import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import AssetFieldsPanel from "./AssetFieldsPanel";
import { api } from "../api/client";
import type { AssetField } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    getAssetFields: vi.fn(),
    putAssetField: vi.fn(),
  },
}));

function renderPanel() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <AssetFieldsPanel assetId={7} />
    </QueryClientProvider>,
  );
}

const fields: AssetField[] = [
  {
    field: "rating",
    effective: { value: "4", source: "user", userId: 3, updatedAt: 2 },
    sources: [
      { value: "4", source: "user", userId: 3, updatedAt: 2 },
      { value: "2", source: "embedded", updatedAt: 1 },
    ],
  },
  { field: "label", effective: null, sources: [] },
  { field: "title", effective: null, sources: [] },
  {
    field: "caption",
    effective: { value: "Harbour at dawn", source: "embedded", updatedAt: 1 },
    sources: [{ value: "Harbour at dawn", source: "embedded", updatedAt: 1 }],
  },
  { field: "creator", effective: null, sources: [] },
  { field: "copyright", effective: null, sources: [] },
];

describe("AssetFieldsPanel", () => {
  it("shows each value's source and reverts a user value to the file's", async () => {
    vi.mocked(api.getAssetFields).mockResolvedValue({ fields });
    vi.mocked(api.putAssetField).mockResolvedValue(fields[0]);
    renderPanel();

    expect(await screen.findByText("★★★★ (4)")).toBeInTheDocument();
    expect(screen.getByText("edited")).toBeInTheDocument();
    expect(screen.getByText("Harbour at dawn")).toBeInTheDocument();
    expect(screen.getByText("from file")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Revert to file value: rating" }));
    expect(api.putAssetField).toHaveBeenCalledWith(7, "rating", "");
  });

  it("edits a caption", async () => {
    vi.mocked(api.getAssetFields).mockResolvedValue({ fields });
    vi.mocked(api.putAssetField).mockResolvedValue(fields[3]);
    renderPanel();

    await userEvent.click(await screen.findByRole("button", { name: "Edit caption" }));
    const box = screen.getByLabelText("Caption");
    await userEvent.clear(box);
    await userEvent.type(box, "Fishing boats");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(api.putAssetField).toHaveBeenCalledWith(7, "caption", "Fishing boats");
  });

  it("saving an untouched editor clears the override instead of pinning the file's value", async () => {
    // A file rating of -1 (rejected) is shown but is not a value a person
    // may set; an Edit then Save must not send it back.
    const rejected: AssetField[] = fields.map((f) =>
      f.field === "rating"
        ? {
            field: "rating",
            effective: { value: "-1", source: "embedded", updatedAt: 1 },
            sources: [{ value: "-1", source: "embedded", updatedAt: 1 }],
          }
        : f,
    );
    vi.mocked(api.getAssetFields).mockResolvedValue({ fields: rejected });
    vi.mocked(api.putAssetField).mockResolvedValue(rejected[0]);
    renderPanel();

    expect(await screen.findByText("Rejected")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Edit rating" }));
    expect(screen.getByLabelText("Rating")).toHaveValue("");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(api.putAssetField).toHaveBeenLastCalledWith(7, "rating", "");
  });

  it("sets pick with one click of the three-way control and clears the user choice", async () => {
    const pick: AssetField = {
      field: "pick",
      effective: { value: "none", source: "user", userId: 3, updatedAt: 2 },
      sources: [
        { value: "none", source: "user", userId: 3, updatedAt: 2 },
        { value: "reject", source: "catalog", updatedAt: 1 },
      ],
    };
    vi.mocked(api.getAssetFields).mockResolvedValue({ fields: [pick] });
    vi.mocked(api.putAssetField).mockResolvedValue(pick);
    renderPanel();

    expect(await screen.findByRole("button", { name: "None" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(screen.getByRole("button", { name: "Pick" }));
    expect(api.putAssetField).toHaveBeenLastCalledWith(7, "pick", "pick");
    await userEvent.click(screen.getByRole("button", { name: "Revert pick / reject" }));
    expect(api.putAssetField).toHaveBeenLastCalledWith(7, "pick", "");
  });

  it("stores nothing when None is clicked on an asset with no flag at all", async () => {
    vi.mocked(api.getAssetFields).mockResolvedValue({ fields: [{ field: "pick", effective: null, sources: [] }] });
    vi.mocked(api.putAssetField).mockClear();
    renderPanel();

    await userEvent.click(await screen.findByRole("button", { name: "None" }));
    expect(api.putAssetField).not.toHaveBeenCalled();
  });
});
