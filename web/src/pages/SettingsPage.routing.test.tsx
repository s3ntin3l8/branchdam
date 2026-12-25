import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import { settingsRoute } from "../router";
import { CATEGORIES, GROUP_TO_CATEGORY } from "../components/settings/settingsPages";
import { ThemeProvider } from "../components/theme/ThemeProvider";
import { api } from "../api/client";
import type { SettingsField } from "../api/types";
import { field, settingsResponse } from "../test/SettingsPage.testUtils";

vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: {
      config: vi.fn(),
      getSettings: vi.fn(),
      getPublishStatus: vi.fn().mockResolvedValue({ enabled: false, counts: { pending: 0, published: 0, removing: 0, removed: 0, conflict: 0, failed: 0 }, pendingWork: 0, problems: [] }),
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

describe("SettingsPage: grouped pages and routing", () => {
  const admin = { kind: "user" as const, authenticated: true, isAdmin: true };

  function renderRoutes(path: string) {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const router = createMemoryRouter(
      [settingsRoute, { path: "/other", element: <div>other page</div> }],
      { initialEntries: [path] },
    );
    const view = render(
      <ThemeProvider>
        <QueryClientProvider client={queryClient}>
          <RouterProvider router={router} />
        </QueryClientProvider>
      </ThemeProvider>,
    );
    return { router, ...view };
  }

  beforeEach(() => {
    vi.mocked(api.me).mockResolvedValue(admin);
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.getSettings).mockReset().mockResolvedValue(settingsResponse());
  });

  it.each([
    ["server", "server"],
    ["workers", "cameras"],
    ["integrations", "connections"],
    ["security", "access"],
    ["places", "places"],
    ["tag-rules", "tag-rules"],
    ["maintenance", "ingest"],
    ["appearance", "appearance"],
  ])("redirects the old /settings#%s link to /settings/%s", async (hash, slug) => {
    const { router } = renderRoutes(`/settings#${hash}`);
    await waitFor(() => expect(router.state.location.pathname).toBe(`/settings/${slug}`));
    expect(await screen.findByRole("heading", { level: 2, name: CATEGORIES.find((c) => c.id === slug)!.label })).toBeInTheDocument();
  });

  it("redirects /settings to /settings/appearance", async () => {
    const { router } = renderRoutes("/settings");
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/appearance"));
    expect(await screen.findByRole("radiogroup", { name: /color theme/i })).toBeInTheDocument();
  });

  it("renders the not-found page for an unknown slug", async () => {
    renderRoutes("/settings/nope");
    expect(await screen.findByRole("heading", { name: "Page not found" })).toBeInTheDocument();
  });

  it("shows the five sidebar groups in order and marks the active page", async () => {
    renderRoutes("/settings/server");
    const nav = await screen.findByRole("navigation", { name: "Settings" });
    await waitFor(() =>
      expect(within(nav).getAllByRole("heading").map((h) => h.textContent)).toEqual([
        "Personal",
        "Library",
        "Intelligence",
        "Display defaults",
        "System",
      ]),
    );
    expect(within(nav).getByRole("link", { name: "Server" })).toHaveAttribute("aria-current", "page");
    expect(within(nav).getByRole("link", { name: "Appearance" })).not.toHaveAttribute("aria-current");
  });

  it("shows the banners on every admin page", async () => {
    vi.mocked(api.getSettings).mockResolvedValue(
      settingsResponse({ pendingRestart: ["workers.hashWorkers"], secretsAvailable: false }),
    );
    const { router } = renderRoutes("/settings/appearance");
    expect(await screen.findByText(/Restart required/)).toBeInTheDocument();
    for (const slug of ["places", "access"]) {
      await router.navigate(`/settings/${slug}`);
      expect(await screen.findByText(/Restart required/)).toBeInTheDocument();
      expect(screen.getByText(/Secret storage is unavailable/)).toBeInTheDocument();
    }
  });

  it("shows a non-admin only the Personal group and never fetches settings", async () => {
    vi.mocked(api.me).mockResolvedValue({ ...admin, isAdmin: false });
    renderRoutes("/settings/appearance");
    const nav = await screen.findByRole("navigation", { name: "Settings" });
    expect(within(nav).getAllByRole("heading").map((h) => h.textContent)).toEqual(["Personal"]);
    expect(within(nav).getAllByRole("link").map((a) => a.textContent)).toEqual(["Appearance"]);
    expect(await screen.findByRole("radiogroup", { name: /color theme/i })).toBeInTheDocument();
    expect(api.getSettings).not.toHaveBeenCalled();
    expect(screen.queryByText(/Admin access is required/)).not.toBeInTheDocument();
  });

  it.each(["server", "connections", "tag-rules"])("sends a non-admin from /settings/%s to Appearance", async (slug) => {
    vi.mocked(api.me).mockResolvedValue({ ...admin, isAdmin: false });
    const { router } = renderRoutes(`/settings/${slug}`);
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/appearance"));
    expect(await screen.findByRole("radiogroup", { name: /color theme/i })).toBeInTheDocument();
    expect(api.getSettings).not.toHaveBeenCalled();
    expect(screen.queryByText(/Admin access is required/)).not.toBeInTheDocument();
  });

  it("asks before leaving a settings page with unsaved changes for another one", async () => {
    const user = userEvent.setup();
    const { router } = renderRoutes("/settings/connections");
    await user.type(await screen.findByDisplayValue("http://immich:2283"), "x");

    const nav = screen.getByRole("navigation", { name: "Settings" });
    await user.click(within(nav).getByRole("link", { name: "Server" }));
    expect(await screen.findByText(/You have unsaved settings changes/)).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/settings/connections");

    await user.click(screen.getByRole("button", { name: "Stay" }));
    expect(router.state.location.pathname).toBe("/settings/connections");

    await user.click(within(nav).getByRole("link", { name: "Server" }));
    await user.click(await screen.findByRole("button", { name: "Leave" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/server"));

    // The abandoned edit no longer counts as unsaved.
    await user.click(within(nav).getByRole("link", { name: "Access & security" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/access"));
    expect(screen.queryByText(/You have unsaved settings changes/)).not.toBeInTheDocument();
  });

  it.each([
    {
      editor: "camera clock offsets",
      key: "cameraClockOffsets",
      type: "cameraClockOffsetList" as const,
      label: "Camera Clock Offsets",
      fill: async (user: ReturnType<typeof userEvent.setup>) => {
        await user.type(await screen.findByLabelText("New camera serial or model"), "X100V");
        await user.click(screen.getByRole("button", { name: "Add Offset" }));
      },
    },
    {
      editor: "camera time zones",
      key: "cameraTimezones",
      type: "cameraTimezoneList" as const,
      label: "Camera Time Zones",
      fill: async (user: ReturnType<typeof userEvent.setup>) => {
        await user.type(await screen.findByLabelText("New camera serial or model for time zone"), "EOS 600D");
        await user.type(screen.getByLabelText("New camera time zone"), "Europe/Berlin");
        await user.click(screen.getByRole("button", { name: "Add Time Zone" }));
      },
    },
  ])("clears the $editor editor's unsaved mark once you leave its page", async ({ key, type, label, fill }) => {
    const user = userEvent.setup();
    vi.mocked(api.getSettings).mockResolvedValue({
      ...settingsResponse(),
      fields: [
        ...settingsResponse().fields,
        {
          key,
          type,
          label,
          group: "Cameras & time",
          value: [],
          source: "config",
          applyMode: "live",
          secret: false,
          editable: true,
        },
      ],
    });
    const { router } = renderRoutes("/settings/cameras");
    await fill(user);

    const nav = screen.getByRole("navigation", { name: "Settings" });
    await user.click(within(nav).getByRole("link", { name: "Server" }));
    await user.click(await screen.findByRole("button", { name: "Leave" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/server"));

    // Unmounting the editor drops its dirty mark, so the next move is not blocked.
    await user.click(within(nav).getByRole("link", { name: "Access & security" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/access"));
    expect(screen.queryByText(/You have unsaved settings changes/)).not.toBeInTheDocument();
  });

  it("renders every settings field exactly once across all pages", async () => {
    const make = (key: string, group: string, extra: Partial<SettingsField> = {}) =>
      field({ key, group, label: `Label ${key}`, type: "string", value: "x", editable: false, ...extra });
    // MapSettings renders only the Map keys it knows, so the Map group uses a real one.
    const keyFor = (group: string) => (group === "Map" ? "map.tileUrlDark" : `test.${group}`);
    const grouped = Object.keys(GROUP_TO_CATEGORY).map((g) => make(keyFor(g), g));
    const fields: SettingsField[] = [
      ...grouped,
      make("test.mystery", "A group nobody mapped"),
      make("pathRewrites", "Path Resolution", { type: "pathRewriteList", value: [], editable: true }),
      make("cameraClockOffsets", "Cameras & time", { type: "cameraClockOffsetList", value: [], editable: true }),
      make("cameraNames", "Cameras & time", { type: "cameraNameList", value: [], editable: true }),
      make("cameraTimezones", "Cameras & time", { type: "cameraTimezoneList", value: [], editable: true }),
      make("metadata.defaultTimezone", "Cameras & time"),
    ];
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse({ fields }));
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});

    const { router } = renderRoutes("/settings/appearance");
    const fieldCounts = new Map<string, number>();
    const headingCounts = new Map<string, number>();
    const dedicated: Record<string, RegExp> = {
      pathRewrites: /path rewrites/i,
      cameraClockOffsets: /^Camera Clock Offsets/,
      cameraNames: /^Camera names/,
      cameraTimezones: /^Camera Time Zones/,
    };
    const pageOf = new Map<string, string>();
    for (const cat of CATEGORIES) {
      await router.navigate(`/settings/${cat.id}`);
      await screen.findByRole("heading", { level: 2, name: cat.label });
      await waitFor(() => expect(screen.queryByText("Loading settings…")).not.toBeInTheDocument());
      for (const row of Array.from(document.querySelectorAll('[data-testid^="field-row-"]'))) {
        const key = row.getAttribute("data-testid")!.slice("field-row-".length);
        fieldCounts.set(key, (fieldCounts.get(key) ?? 0) + 1);
        pageOf.set(key, cat.id);
      }
      for (const [key, name] of Object.entries(dedicated)) {
        const n = screen.queryAllByRole("heading", { level: 3, name }).length;
        headingCounts.set(key, (headingCounts.get(key) ?? 0) + n);
        if (n > 0) pageOf.set(key, cat.id);
      }
    }
    for (const f of fields) {
      const count = f.key in dedicated ? headingCounts.get(f.key) : fieldCounts.get(f.key);
      expect(count, `field ${f.key} rendered ${count ?? 0} times`).toBe(1);
    }
    // Each registry group lands on the page GROUP_TO_CATEGORY names; an
    // unmapped group falls back to the Server page.
    for (const [group, page] of Object.entries(GROUP_TO_CATEGORY)) {
      expect(pageOf.get(keyFor(group)), group).toBe(page);
    }
    expect(pageOf.get("test.mystery")).toBe("server");
    expect(pageOf.get("pathRewrites")).toBe("connections");
    expect(pageOf.get("cameraClockOffsets")).toBe("cameras");
    expect(pageOf.get("cameraNames")).toBe("cameras");
    expect(pageOf.get("cameraTimezones")).toBe("cameras");
    expect(pageOf.get("metadata.defaultTimezone")).toBe("cameras");
    expect(warn).toHaveBeenCalledWith(expect.stringContaining("A group nobody mapped"));
    warn.mockRestore();
  });
});
