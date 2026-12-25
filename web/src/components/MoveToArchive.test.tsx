import { render, screen, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AssetPublishPanel from "./AssetPublishPanel";
import { api, ApiError } from "../api/client";

vi.mock("../api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../api/client")>()),
  api: {
    me: vi.fn(),
    getAssetPublish: vi.fn(),
    getPublishStatus: vi.fn(),
    moveToArchive: vi.fn(),
    listAssets: vi.fn(),
  },
}));

const STATE = {
  nodeId: 1,
  state: "not_published" as const,
  reason: "not_selected" as const,
  rules: [],
  choice: "" as const,
  pinned: false,
  awaitingExport: false,
  outdated: false,
};

function renderPanel() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <AssetPublishPanel assetId={1} publishState={undefined} />
      </MemoryRouter>
    </QueryClientProvider>
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(api.me).mockResolvedValue({ authenticated: true, isAdmin: true } as never);
  vi.mocked(api.getPublishStatus).mockResolvedValue({ enabled: true } as never);
  vi.mocked(api.getAssetPublish).mockResolvedValue({ ...STATE, move: "available", moveFinal: true });
  vi.mocked(api.moveToArchive).mockResolvedValue({ nodeId: 9 });
});

const open = async () => {
  const user = userEvent.setup();
  renderPanel();
  await user.click(await screen.findByRole("button", { name: "Move to archive" }));
  return { user, dialog: within(screen.getByRole("dialog", { name: "Move to archive" })) };
};

describe("Move to archive", () => {
  it("is offered only for an unmanaged export", async () => {
    vi.mocked(api.getAssetPublish).mockResolvedValue(STATE);
    renderPanel();
    await screen.findByRole("button", { name: "Publish" });
    expect(screen.queryByRole("button", { name: "Move to archive" })).not.toBeInTheDocument();
  });

  it("does nothing without the confirmation", async () => {
    const { user, dialog } = await open();
    await user.click(dialog.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(api.moveToArchive).not.toHaveBeenCalled();
  });

  it("files a final after confirming", async () => {
    const { user, dialog } = await open();
    vi.mocked(api.getAssetPublish).mockResolvedValue({ ...STATE, move: "pending" });
    await user.click(dialog.getByRole("button", { name: "Move" }));
    expect(api.moveToArchive).toHaveBeenCalledWith(1, { as: "final" });
    expect(await screen.findByRole("link", { name: "Open the archive copy" })).toHaveAttribute("href", "/assets/9");
  });

  it("needs an original for an edit, and shows a refusal", async () => {
    vi.mocked(api.listAssets).mockResolvedValue({
      assets: [{ id: 5, fileName: "IMG_1.jpg", filePath: "/a/IMG_1.jpg" }],
      total: 1,
    } as never);
    vi.mocked(api.moveToArchive).mockRejectedValue(new ApiError(409, "the archive already holds this file"));
    const { user, dialog } = await open();
    await user.click(dialog.getByRole("radio", { name: "Edit of an original" }));
    expect(dialog.getByRole("button", { name: "Move" })).toBeDisabled();
    await user.click(dialog.getByRole("button", { name: "Choose original" }));
    await user.click(await screen.findByText("IMG_1.jpg"));
    await user.click(dialog.getByRole("button", { name: "Move" }));
    expect(api.moveToArchive).toHaveBeenCalledWith(1, { as: "edit", originalId: 5 });
    expect(await dialog.findByRole("alert")).toHaveTextContent("Could not move the file");
  });

  it("offers only an edit for a still", async () => {
    vi.mocked(api.getAssetPublish).mockResolvedValue({ ...STATE, move: "available" });
    const { dialog } = await open();
    expect(dialog.queryByRole("radio", { name: /Final/ })).not.toBeInTheDocument();
    expect(dialog.getByRole("radio", { name: "Edit of an original" })).toBeChecked();
    expect(dialog.getByRole("button", { name: "Move" })).toBeDisabled();
  });

  it("is disabled while publishing is off", async () => {
    vi.mocked(api.getPublishStatus).mockResolvedValue({ enabled: false } as never);
    renderPanel();
    expect(await screen.findByText(/Turn publishing on to move/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Move to archive" })).toBeDisabled();
  });
});
