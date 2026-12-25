import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes, useNavigate } from "react-router";
import { PublishingCard } from "./PublishingCard";
import { api, ApiError } from "../../api/client";
import type { PublishPreview, PublishStatus } from "../../api/types";

vi.mock("../../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: {
      me: vi.fn(),
      getSettings: vi.fn(),
      getPublishStatus: vi.fn(),
      previewPublish: vi.fn(),
      activatePublishing: vi.fn(),
      applyPublishRules: vi.fn(),
    },
  };
});

const OFF: PublishStatus = {
  enabled: false,
  counts: { pending: 0, published: 0, removing: 0, removed: 0, conflict: 0, failed: 0 },
  pendingWork: 0,
  problems: [],
};

const preview = (toPublish: number, token: string): PublishPreview => ({
  toPublish,
  toUnpublish: 3,
  byReason: {},
  token,
  activation: { rejected: 5, adopted: 0, photosRuleOffered: true },
});

function ListStandIn() {
  const navigate = useNavigate();
  return (
    <button type="button" onClick={() => void navigate(-1)}>
      Browser back
    </button>
  );
}

function renderCard({ isAdmin = true, autoExport = true, status = OFF, state = null as unknown } = {}) {
  vi.mocked(api.me).mockResolvedValue({ authenticated: true, isAdmin } as never);
  vi.mocked(api.getSettings).mockResolvedValue({ fields: [{ key: "immich.autoExport", value: autoExport }] } as never);
  vi.mocked(api.getPublishStatus).mockResolvedValue(status);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[{ pathname: "/settings/connections", state }]}>
        <Routes>
          <Route path="/settings/connections" element={<PublishingCard />} />
          <Route path="/publish-preview" element={<ListStandIn />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return userEvent.setup();
}

async function runPreview(user: ReturnType<typeof userEvent.setup>) {
  const button = await screen.findByRole("button", { name: "Preview" });
  await waitFor(() => expect(button).toBeEnabled());
  await user.click(button);
  await screen.findByRole("button", { name: "Turn on publishing" });
}

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(api.previewPublish).mockResolvedValue(preview(142, "t1"));
  vi.mocked(api.activatePublishing).mockResolvedValue(preview(142, "t1"));
});

describe("PublishingCard before activation", () => {
  it("keeps the rule choice when the browser goes back from a preview list", async () => {
    const user = renderCard();
    await user.click(await screen.findByRole("checkbox", { name: /Photos to Immich/ }));
    await runPreview(user);
    await user.click(screen.getAllByRole("link", { name: "Show these files" })[0]);
    await user.click(screen.getByRole("button", { name: "Browser back" }));
    expect(await screen.findByRole("checkbox", { name: /Photos to Immich/ })).not.toBeChecked();
  });

  it("activates only after a preview and a confirmation", async () => {
    const user = renderCard();
    expect(await screen.findByRole("checkbox", { name: /Photos to Immich/ })).toBeChecked();
    expect(screen.getByText("New videos no longer appear by themselves.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Turn on publishing" })).not.toBeInTheDocument();

    await runPreview(user);
    expect(api.previewPublish).toHaveBeenCalledWith({ activate: { photosRule: true } });
    const hrefs = screen.getAllByRole("link", { name: "Show these files" }).map((a) => a.getAttribute("href"));
    expect(hrefs).toEqual(
      ["published", "removed", "rejected"].map((set) => `/publish-preview?set=${set}&token=t1&photosRule=true`),
    );

    await user.click(screen.getByRole("button", { name: "Turn on publishing" }));
    expect(api.activatePublishing).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(api.activatePublishing).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Turn on publishing" }));
    await user.click(screen.getByRole("button", { name: "Turn on" }));
    await waitFor(() => expect(api.activatePublishing).toHaveBeenCalledWith({ photosRule: true, token: "t1" }));
  });

  it("keeps a declined photos rule on the way back from a preview list", async () => {
    renderCard({ state: { photosRule: false } });
    expect(await screen.findByRole("checkbox", { name: /Photos to Immich/ })).not.toBeChecked();
  });

  it("drops the preview when the photos rule is switched", async () => {
    const user = renderCard();
    await runPreview(user);
    await user.click(screen.getByRole("checkbox", { name: /Photos to Immich/ }));
    expect(screen.queryByRole("button", { name: "Turn on publishing" })).not.toBeInTheDocument();
  });

  it("offers no photos rule without the automatic export", async () => {
    const user = renderCard({ autoExport: false });
    await runPreview(user);
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    expect(api.previewPublish).toHaveBeenCalledWith({ activate: { photosRule: false } });
  });

  it("previews again after a 409 and shows the new numbers", async () => {
    vi.mocked(api.previewPublish).mockResolvedValueOnce(preview(142, "t1")).mockResolvedValueOnce(preview(150, "t2"));
    vi.mocked(api.activatePublishing).mockRejectedValueOnce(new ApiError(409, "changed"));
    const user = renderCard();
    await runPreview(user);
    await user.click(screen.getByRole("button", { name: "Turn on publishing" }));
    await user.click(screen.getByRole("button", { name: "Turn on" }));

    expect(await screen.findByText("150")).toBeInTheDocument();
    expect(screen.getByText(/library changed/)).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Turn on publishing" }));
    await user.click(screen.getByRole("button", { name: "Turn on" }));
    await waitFor(() => expect(api.activatePublishing).toHaveBeenLastCalledWith({ photosRule: true, token: "t2" }));
  });
});

describe("PublishingCard after activation", () => {
  const ON: PublishStatus = {
    enabled: true,
    counts: { pending: 0, published: 12, removing: 0, removed: 1, conflict: 1, failed: 0 },
    pendingWork: 2,
    problems: [{ nodeId: 9, path: "/exports/a.jpg", state: "CONFLICT", error: "the file was changed" }],
  };

  it("shows the counts, links the problem files and applies rules with a preview", async () => {
    vi.mocked(api.previewPublish).mockResolvedValue({ toPublish: 1, toUnpublish: 4, byReason: {}, token: "a1" });
    const user = renderCard({ status: ON });
    expect(await screen.findByRole("link", { name: "/exports/a.jpg" })).toHaveAttribute("href", "/assets/9");
    expect(screen.getByRole("link", { name: "Show conflicts" })).toHaveAttribute("href", "/assets?published=conflict");

    await user.click(screen.getByRole("button", { name: "Apply rules to existing exports" }));
    expect(await screen.findByText("1 file will appear in Immich, 4 will be removed.")).toBeInTheDocument();
    expect(api.previewPublish).toHaveBeenCalledWith({ applyRules: true });
    expect(api.applyPublishRules).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Apply rules" }));
    await waitFor(() => expect(api.applyPublishRules).toHaveBeenCalledWith({ token: "a1" }));
  });
});

describe("PublishingCard for a non-admin", () => {
  it("renders nothing and asks for nothing", async () => {
    renderCard({ isAdmin: false });
    await waitFor(() => expect(api.me).toHaveBeenCalled());
    expect(screen.queryByRole("heading", { name: "Publishing" })).not.toBeInTheDocument();
    expect(api.getPublishStatus).not.toHaveBeenCalled();
  });
});
