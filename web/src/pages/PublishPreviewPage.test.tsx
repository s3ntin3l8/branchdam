import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import PublishPreviewPage from "./PublishPreviewPage";
import { api, ApiError } from "../api/client";

vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: { me: vi.fn(), listPublishPreviewAssets: vi.fn(), thumbnailUrl: vi.fn(() => "") },
  };
});

function renderPage(search: string, isAdmin = true) {
  vi.mocked(api.me).mockResolvedValue({ authenticated: true, isAdmin } as never);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[`/publish-preview${search}`]}>
        <PublishPreviewPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const asset = { id: 7, fileName: "a.jpg", filePath: "/archive/a.jpg", sizeBytes: 10, thumbState: "UNSUPPORTED" };

beforeEach(() => vi.resetAllMocks());

describe("PublishPreviewPage", () => {
  it("lists the files of the linked set", async () => {
    vi.mocked(api.listPublishPreviewAssets).mockResolvedValue({ assets: [asset as never], total: 1 });
    renderPage("?set=removed&token=t1&photosRule=true");
    expect(await screen.findByRole("link", { name: "a.jpg" })).toHaveAttribute("href", "/assets/7");
    expect(screen.getByRole("heading", { name: "Files that would be removed" })).toBeInTheDocument();
    expect(api.listPublishPreviewAssets).toHaveBeenCalledWith({
      set: "removed",
      token: "t1",
      photosRule: true,
      limit: 50,
      offset: 0,
    });
  });

  it("says so when the preview is out of date", async () => {
    vi.mocked(api.listPublishPreviewAssets).mockRejectedValue(new ApiError(409, "the library changed"));
    renderPage("?set=published&token=t1");
    expect(await screen.findByRole("alert")).toHaveTextContent("This preview is out of date");
    expect(screen.getByRole("link", { name: "Back to publishing" })).toHaveAttribute("href", "/settings/connections");
  });

  it("asks for nothing as a non-admin", async () => {
    renderPage("?set=published&token=t1", false);
    expect(await screen.findByText("Only an admin can see this list.")).toBeInTheDocument();
    expect(api.listPublishPreviewAssets).not.toHaveBeenCalled();
  });
});
