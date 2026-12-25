import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import { settingsRoute } from "../router";
import { ThemeProvider } from "../components/theme/ThemeProvider";
import { api } from "../api/client";
import { field, settingsResponse } from "../test/SettingsPage.testUtils";

vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: {
      config: vi.fn(),
      getSettings: vi.fn(),
      immichPeopleStatus: vi.fn().mockResolvedValue({ configured: false, running: false, lastStartedAt: 0, lastFinishedAt: 0, lastError: "", imported: 0, unmatched: 0 }),
      previewNamingTemplate: vi.fn(),
      putSettings: vi.fn(),
      postRestart: vi.fn(),
      retryFailedThumbnails: vi.fn(),
      getThumbnailStatus: vi.fn().mockResolvedValue({
        thumbnails: { pending: 0, ready: 3, unsupported: 0, failed: 0 },
        previewClips: { pending: 0, ready: 2, unsupported: 0, failed: 0 },
        previewClipsEnabled: true,
      }),
      listSettingsLUTs: vi.fn().mockResolvedValue({
        luts: [{ profile: "dlog_m", label: "D-Log M", configured: false }],
      }),
      runCaptureTimezoneBackfill: vi.fn(),
      me: vi.fn().mockResolvedValue({ kind: "user", authenticated: true, isAdmin: true }),
      revertAssistantTags: vi.fn(),
      listPlaces: vi.fn().mockResolvedValue({ places: [] }),
      getCameras: vi.fn().mockResolvedValue({ cameras: [] }),
      listLocations: vi.fn().mockResolvedValue({ countries: [], cities: [], places: [] }),
      createPlace: vi.fn(),
      updatePlace: vi.fn(),
      deletePlace: vi.fn(),
      listTagRules: vi.fn().mockResolvedValue({ rules: [] }),
      listStorageLocations: vi.fn().mockResolvedValue({ locations: [] }),
      getRepathStatus: vi.fn().mockResolvedValue({ running: false, total: 0, moved: 0, skipped: 0, skippedItems: [] }),
    },
  };
});

describe("SettingsPage: filter box", () => {
  const admin = { kind: "user" as const, authenticated: true, isAdmin: true };

  function renderRoutes(path: string) {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const router = createMemoryRouter([settingsRoute], { initialEntries: [path] });
    render(
      <ThemeProvider>
        <QueryClientProvider client={queryClient}>
          <RouterProvider router={router} />
        </QueryClientProvider>
      </ThemeProvider>,
    );
    return router;
  }

  beforeEach(() => {
    vi.mocked(api.me).mockResolvedValue(admin);
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.getSettings).mockReset().mockResolvedValue(
      settingsResponse({
        fields: [
          field({ key: "logLevel", label: "Log Level", group: "Server", doc: "One of debug/info/warn/error." }),
          field({ key: "listenAddr", label: "Listen Address", group: "Server" }),
        ],
      }),
    );
  });

  it("finds Log Level, navigates to its page and focuses the input", async () => {
    const router = renderRoutes("/settings/appearance");
    const box = await screen.findByRole("searchbox", { name: "Filter settings" });
    await waitFor(() => expect(api.getSettings).toHaveBeenCalled());
    await userEvent.type(box, "log level");
    const hit = await screen.findByRole("button", { name: "Log Level — Server" });
    await userEvent.click(hit);
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/server"));
    const row = await screen.findByTestId("field-row-logLevel");
    await waitFor(() => expect(row.contains(document.activeElement)).toBe(true));
    expect(box).toHaveValue("");
  });

  it("matches page titles, key and doc, and Esc clears the filter", async () => {
    renderRoutes("/settings/appearance");
    const box = await screen.findByRole("searchbox", { name: "Filter settings" });
    await waitFor(() => expect(api.getSettings).toHaveBeenCalled());
    await userEvent.type(box, "tag rules");
    expect(await screen.findByRole("button", { name: "Tag rules" })).toBeInTheDocument();
    await userEvent.clear(box);
    await userEvent.type(box, "DEBUG/info");
    expect(await screen.findByRole("button", { name: "Log Level — Server" })).toBeInTheDocument();
    await userEvent.clear(box);
    await userEvent.type(box, "zzzz");
    expect(screen.getByText("No settings match")).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    expect(box).toHaveValue("");
    expect(screen.queryByText("No settings match")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Server" })).toBeInTheDocument();
  });

  it("never lists an admin page for a non-admin", async () => {
    vi.mocked(api.me).mockResolvedValue({ ...admin, isAdmin: false });
    renderRoutes("/settings/appearance");
    const box = await screen.findByRole("searchbox", { name: "Filter settings" });
    await userEvent.type(box, "server");
    expect(screen.getByText("No settings match")).toBeInTheDocument();
    await userEvent.clear(box);
    await userEvent.type(box, "appearance");
    expect(screen.getByRole("button", { name: "Appearance" })).toBeInTheDocument();
  });
});
