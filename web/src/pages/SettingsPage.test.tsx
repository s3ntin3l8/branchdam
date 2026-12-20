import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import SettingsPage, { CATEGORIES, GROUP_TO_CATEGORY } from "./SettingsPage";
import { ThemeProvider } from "../components/theme/ThemeProvider";
import { api, ApiError } from "../api/client";
import type { SettingsField, SettingsResponse } from "../api/types";

vi.mock("../api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api/client")>();
  return {
    ApiError: actual.ApiError,
    api: {
      config: vi.fn(),
      listPathRewrites: vi.fn(),
      getSettings: vi.fn(),
      previewNamingTemplate: vi.fn(),
      putSettings: vi.fn(),
      postRestart: vi.fn(),
      retryFailedThumbnails: vi.fn(),
      getThumbnailStatus: vi.fn().mockResolvedValue({
        thumbnails: { pending: 0, ready: 3, unsupported: 0, failed: 0 },
        previewClips: { pending: 0, ready: 2, unsupported: 0, failed: 0 },
      }),
      listSettingsLUTs: vi.fn().mockResolvedValue({
        luts: [{ profile: "dlog_m", label: "D-Log M", configured: false }],
      }),
      runCaptureTimezoneBackfill: vi.fn(),
      me: vi.fn().mockResolvedValue({ kind: "user", authenticated: true, isAdmin: false }),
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

// getInlinedBuildId returns whatever Vite's `define` substituted for
// __BRANCHDAM_BUILD__ at vitest start -- the same value the Settings
// page will render. Used to construct a forced-mismatch server value
// without hard-coding a string that drifts per commit. `define` does
// textual substitution, so even though the symbol isn't exported as a
// module binding, reading `globalThis.__BRANCHDAM_BUILD__` returns the
// inlined literal.
function getInlinedBuildId(): string {
  const v = (globalThis as { __BRANCHDAM_BUILD__?: unknown }).__BRANCHDAM_BUILD__;
  return typeof v === "string" ? v : "";
}

function field(overrides: Partial<SettingsField>): SettingsField {
  return {
    key: "immich.apiUrl",
    type: "string",
    label: "Immich API URL",
    group: "Immich",
    value: "http://immich:2283",
    source: "override",
    applyMode: "live",
    secret: false,
    editable: true,
    ...overrides,
  };
}

function settingsResponse(overrides: Partial<SettingsResponse> = {}): SettingsResponse {
  return {
    fields: [
      field({}),
      field({
        key: "immich.apiKey",
        label: "Immich API Key",
        value: undefined,
        source: "config",
        secret: true,
        hasValue: true,
      }),
      field({
        key: "workers.hashWorkers",
        type: "int",
        label: "Hash Workers",
        group: "Hashing & indexing",
        value: 4,
        source: "config",
        applyMode: "restart",
        pendingRestart: true,
      }),
      field({
        key: "listenAddr",
        type: "string",
        label: "Listen Address",
        group: "Server",
        value: ":8080",
        source: "config",
        applyMode: "never",
        editable: false,
        readOnlyReason: "A running process cannot change its own listen address.",
      }),
      field({
        key: "authz.groups",
        type: "stringList",
        label: "Admin Groups",
        group: "Authorization",
        value: ["dam-admins"],
        source: "config",
        applyMode: "never",
        editable: false,
        readOnlyReason: "editable only via config.yaml/.env",
      }),
      field({
        key: "pathRewrites",
        type: "pathRewriteList",
        label: "Operator Path Rewrites",
        group: "Path Resolution",
        value: [
          { from: "D:\\Footage", to: "/storage/footage" },
          { from: "/Volumes/NAS", to: "/storage/nas" },
        ],
        source: "config",
        applyMode: "live",
        editable: true,
      }),
    ],
    pendingRestart: [],
    secretsAvailable: true,
    ...overrides,
  };
}

function renderWithClient(ui: React.ReactElement) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createMemoryRouter(
    [{ path: "*", element: ui }],
    { initialEntries: ["/settings"] },
  );
  return render(
    <ThemeProvider>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </ThemeProvider>,
  );
}

describe("SettingsPage", () => {
  it("builds the naming template, preserves raw text, and blocks invalid saves", async () => {
    const saved = "Shots--/{original_name}";
    const good = "Shots--/Cut_{original_name}";
    const bad = "Shots--/Cut_";
    const tokens = [
      { name: "original_name", label: "Original filename", example: "DSC01234.ARW" },
      { name: "yyyy", label: "Year", example: "2025" },
    ];
    const responseFor = (value: string) => settingsResponse({
      fields: [field({
        key: "ingest.namingTemplate",
        label: "Naming Template",
        group: "Naming",
        value,
      })],
    });
    vi.mocked(api.config).mockResolvedValue({ version: "v1" });
    vi.mocked(api.getSettings).mockResolvedValue(responseFor(saved));
    vi.mocked(api.putSettings).mockClear().mockResolvedValue(responseFor(good));
    vi.mocked(api.previewNamingTemplate).mockImplementation(async (template) => {
      if (template === "Shots--/") throw new Error("Preview unavailable");
      return {
        tokens,
        errors: template === bad ? ["The final segment must include {original_name} or {stem}."] : [],
        paths: template === good ? ["Shots--/Cut_DSC01234.ARW"] : ["Shots--/DSC01234.ARW"],
        example: true,
      };
    });

    const user = userEvent.setup();
    renderWithClient(<SettingsPage />);
    const row = within(await screen.findByTestId("field-row-ingest.namingTemplate"));
    const toggle = row.getByRole("button", { name: "Edit as text" });
    const save = row.getByRole("button", { name: "Save" });
    await row.findByText("Shots--/DSC01234.ARW");
    await user.click(toggle);
    expect(row.getByRole("textbox", { name: "Naming Template" })).toHaveValue(saved);
    await user.click(toggle);
    expect(save).toBeDisabled();

    await user.click(row.getByRole("button", { name: "Add Year" }));
    const year = row.getByRole("group", { name: "Year, position 6 of 6" });
    year.focus();
    await user.keyboard("{ArrowLeft}");
    expect(row.getByRole("group", { name: "Year, position 5 of 6" })).toHaveFocus();
    await user.keyboard("{Delete}");
    expect(row.getByRole("group", { name: "Original filename, position 5 of 5" })).toHaveFocus();

    await user.click(row.getByRole("button", { name: "Remove Original filename, position 5 of 5" }));
    expect(await row.findByRole("alert")).toHaveTextContent("Couldn’t load the preview.");
    expect(row.getByRole("button", { name: "Add Original filename" })).toBeEnabled();
    expect(save).toBeDisabled();
    await user.type(row.getByRole("textbox", { name: "Free text" }), "Cut");
    await user.click(row.getByRole("button", { name: "Add text" }));
    await user.click(row.getByRole("button", { name: "Add Underscore" }));
    expect(save).toBeDisabled();
    expect(await row.findByRole("alert")).toHaveTextContent("The final segment must include");
    expect(save).toBeDisabled();
    expect(api.putSettings).not.toHaveBeenCalled();

    const dataTransfer = { setData: vi.fn(), effectAllowed: "", dropEffect: "" };
    const layout = row.getByRole("group", { name: "Path layout" });
    fireEvent.dragStart(row.getByRole("button", { name: "Add Original filename" }), { dataTransfer });
    fireEvent.dragOver(layout, { dataTransfer });
    fireEvent.drop(layout, { dataTransfer });
    await row.findByText("Shots--/Cut_DSC01234.ARW");
    await user.click(toggle);
    expect(row.getByRole("textbox", { name: "Naming Template" })).toHaveValue(good);
    await user.click(toggle);
    await user.click(save);
    await waitFor(() => expect(api.putSettings).toHaveBeenCalledWith({ set: { "ingest.namingTemplate": good } }));
  });

  it("shows the example timelapse frame under its own caption apart from recent assets", async () => {
    const template = "{yyyy}/{mm}/{media_type}/{original_name}";
    const responseFor = (value: string) => settingsResponse({
      fields: [field({
        key: "ingest.namingTemplate",
        label: "Naming Template",
        group: "Naming",
        value,
      })],
    });
    vi.mocked(api.config).mockResolvedValue({ version: "v1" });
    vi.mocked(api.getSettings).mockResolvedValue(responseFor(template));
    vi.mocked(api.previewNamingTemplate).mockResolvedValue({
      tokens: [{ name: "original_name", label: "Original filename", example: "DSC01234.ARW" }],
      errors: [],
      paths: ["2026/08/timelapse/timelapse_PP-101_001_0275/TIMELAPSE_0001.DNG"],
      example: false,
      framePath: "2025/06/timelapse/timelapse_DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG",
    });

    renderWithClient(<SettingsPage />);
    const row = within(await screen.findByTestId("field-row-ingest.namingTemplate"));
    expect(await row.findByText("Recent assets")).toBeInTheDocument();
    const recentList = row.getByTestId("naming-template-paths");
    expect(within(recentList).getByText("2026/08/timelapse/timelapse_PP-101_001_0275/TIMELAPSE_0001.DNG")).toBeInTheDocument();
    expect(within(recentList).queryByText("2025/06/timelapse/timelapse_DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG")).not.toBeInTheDocument();

    expect(row.getByText("Example timelapse frame")).toBeInTheDocument();
    expect(row.getByTestId("naming-template-frame-path")).toHaveTextContent(
      "2025/06/timelapse/timelapse_DJI-Pocket-3_001_0189/TIMELAPSE_0001.JPG",
    );
  });

  // Vite's `define` DOES substitute __BRANCHDAM_BUILD__ in vitest (we
  // verified that explicitly -- it ends up inlined as the git short
  // sha + dirty marker from vite.config.ts's resolveBuildId()), so
  // the line never shows the "unknown" fallback in tests. We assert
  // the inlined value matches what the SPA was actually built with:
  // a non-empty string is what an operator sees in production.
  it("renders the SPA build id line with the inlined build value", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    const buildIdEl = await screen.findByTestId("spa-build-id");
    // Whatever the value is, it must not be the unknown-fallback.
    expect(buildIdEl.textContent).not.toBe("unknown");
    expect(buildIdEl.textContent?.length ?? 0).toBeGreaterThan(0);
  });

  // When the server's embedded bundle is older than the SPA this
  // browser is executing, the Settings page surfaces a "(server embeds
  // <old>)" hint so operators can spot a stale local embed without
  // guessing. Mirrors the stale-bundle failure mode behind #479.
  it("flags a stale server-embedded SPA build", async () => {
    const clientValue = getInlinedBuildId();
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.2.3",
      // Force a mismatch by reporting a build id that is definitely
      // not the inlined value.
      spaBuildId: clientValue ? `${clientValue}-mismatch-test` : "0.26.0",
    });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    expect(await screen.findByTestId("spa-build-mismatch")).toHaveTextContent(
      "server embeds",
    );
  });

  // When the server's reported build id matches the SPA's inlined
  // value, the mismatch hint must NOT render -- otherwise operators
  // see a false-positive stale embed warning.
  it("does not flag a mismatch when server and client build ids agree", async () => {
    const clientValue = getInlinedBuildId();
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.2.3",
      spaBuildId: clientValue || "0.26.0",
    });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    await screen.findByTestId("spa-build-id");
    expect(screen.queryByTestId("spa-build-mismatch")).toBeNull();
  });

  // resolveBuildId() appends `-dirty` whenever the working tree has
  // any uncommitted change, and Vite applies `define` in dev too, so
  // under `make dev-web` / `make dev-all` the client value is e.g.
  // `abc1234-dirty` while the server reports `abc1234` from the last
  // real build. Strip the suffix before comparing so the hint doesn't
  // fire on a healthy dirty dev tree (Hermes round 1 W2).
  it("treats a `-dirty` server id as equivalent to a clean client id", async () => {
    const clientValue = getInlinedBuildId();
    const cleanBase = clientValue.replace(/-dirty$/, "") || "abc1234";
    vi.mocked(api.config).mockResolvedValue({
      version: "v1.2.3",
      spaBuildId: cleanBase, // clean
    });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    await screen.findByTestId("spa-build-id");
    expect(screen.queryByTestId("spa-build-mismatch")).toBeNull();
  });

  it("renders server version and path rewrites table", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    expect(await screen.findByText("v1.2.3")).toBeInTheDocument();
    expect(screen.getByDisplayValue("D:\\Footage")).toBeInTheDocument();
    expect(screen.getByDisplayValue("/storage/footage")).toBeInTheDocument();
    expect(screen.getByDisplayValue("/Volumes/NAS")).toBeInTheDocument();
    expect(screen.getByDisplayValue("/storage/nas")).toBeInTheDocument();
  });

  it("groups fields and shows provenance chips", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    expect(await screen.findByText("Immich")).toBeInTheDocument();
    expect(screen.getByText("Hashing & indexing")).toBeInTheDocument();
    expect(screen.getByText("UI override")).toBeInTheDocument();
    expect(screen.getAllByText("from config.yaml / .env").length).toBeGreaterThan(0);
  });

  it("shows the pending-restart banner listing the affected keys", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse({ pendingRestart: ["workers.hashWorkers"] }));

    renderWithClient(<SettingsPage />);

    expect(await screen.findByText(/Restart required/)).toBeInTheDocument();
    expect(screen.getByText(/workers.hashWorkers/)).toBeInTheDocument();
  });

  it("shows a secrets-unavailable banner when the server has no encryption key", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse({ secretsAvailable: false }));

    renderWithClient(<SettingsPage />);

    expect(await screen.findByText(/Secret storage is unavailable/)).toBeInTheDocument();
    expect(screen.getByText("BRANCHDAM_SECRET_KEY")).toBeInTheDocument();
  });

  it("never renders a secret's value and disables Save until a new one is typed", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    const secretInput = await screen.findByPlaceholderText("Set -- enter a new value to replace");
    expect(secretInput).toHaveValue("");
    expect(screen.queryByText(/immich_api_key_secret_value/i)).not.toBeInTheDocument();
  });

  it("shows a read-only reason and no Save button for a non-editable field", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    expect(await screen.findByText("A running process cannot change its own listen address.")).toBeInTheDocument();
    expect(screen.getByText(":8080")).toBeInTheDocument();
  });

  it("gives a read-only row a plain label and every <label for> a real control", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());

    const { container } = renderWithClient(<SettingsPage />);

    // Non-editable string and stringList fields render a ReadOnlyValue,
    // not a control, so their label must not point at an id.
    for (const key of ["listenAddr", "authz.groups"]) {
      const row = await screen.findByTestId(`field-row-${key}`);
      expect(row.querySelector("label")).toBeNull();
    }
    expect(within(screen.getByTestId("field-row-listenAddr")).getByText("Listen Address").tagName).toBe("SPAN");
    // An editable row keeps its association.
    expect(screen.getByLabelText("Hash Workers")).toHaveValue(4);
    // No <label for> anywhere on the page points at a missing element.
    const labels = Array.from(container.querySelectorAll("label[for]"));
    expect(labels.length).toBeGreaterThan(0);
    for (const label of labels) {
      expect(document.getElementById(label.getAttribute("for")!)).not.toBeNull();
    }
  });

  it("does not claim there are no path rewrites while settings load or after a failed load", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    // Still loading: the fetch never settles.
    vi.mocked(api.getSettings).mockReturnValue(new Promise(() => {}));
    const { unmount } = renderWithClient(<SettingsPage />);
    expect(await screen.findByText("Loading path rewrites…")).toBeInTheDocument();
    expect(screen.queryByText("No operator path rewrites configured.")).not.toBeInTheDocument();
    unmount();

    // Failed load.
    vi.mocked(api.getSettings).mockRejectedValue(new ApiError(500, "boom"));
    renderWithClient(<SettingsPage />);
    expect(await screen.findByText("Failed to load settings.")).toBeInTheDocument();
    expect(screen.getByText("Path rewrites are unavailable because settings failed to load.")).toBeInTheDocument();
    expect(screen.queryByText("No operator path rewrites configured.")).not.toBeInTheDocument();
  });

  it("renders the Appearance category with a theme switcher (no server round-trip)", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    // Sidebar nav entry
    expect(await screen.findByRole("link", { name: "Appearance" })).toBeInTheDocument();
    // Section heading
    expect(screen.getByRole("heading", { name: "Appearance" })).toBeInTheDocument();
    // Theme switcher
    expect(screen.getByRole("radiogroup", { name: /color theme/i })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: /^System theme/i })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: /^Light theme/i })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: /^Dark theme/i })).toBeInTheDocument();
  });

  it("saves a map preset's tile URL and attribution in one PUT", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    const mapResponse = settingsResponse({
      fields: [
        field({
          key: "map.tileUrl",
          label: "Tile URL",
          group: "Map",
          value: "https://tile.openstreetmap.org/{z}/{x}/{y}.png",
          source: "config",
        }),
        field({ key: "map.attribution", label: "Attribution", group: "Map", value: "© OpenStreetMap contributors", source: "config" }),
        field({ key: "map.tileUrlDark", label: "Dark theme tile URL", group: "Map", value: "", source: "config" }),
      ],
    });
    vi.mocked(api.getSettings).mockResolvedValue(mapResponse);
    vi.mocked(api.putSettings).mockClear().mockResolvedValue(mapResponse);

    renderWithClient(<SettingsPage />);

    const picker = await screen.findByRole("combobox", { name: "Map style" });
    expect(picker).toHaveValue("osm");
    expect(screen.getByLabelText("Dark theme tile URL")).toBeInTheDocument();
    await user.selectOptions(picker, "carto-positron");

    await waitFor(() =>
      expect(api.putSettings).toHaveBeenCalledWith({
        set: {
          "map.tileUrl": "https://{s}.basemaps.cartocdn.com/light_all/{z}/{x}/{y}.png",
          "map.attribution": "© OpenStreetMap contributors © CARTO",
        },
      })
    );
  });

  it("saves an edited field via PUT {set} and refetches on success", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValueOnce(settingsResponse());
    vi.mocked(api.putSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    const input = await screen.findByDisplayValue("http://immich:2283");
    await user.clear(input);
    await user.type(input, "http://immich.example:2283");

    const saveButton = await screen.findByRole("button", { name: "Save" });
    await user.click(saveButton);

    await waitFor(() => {
      expect(api.putSettings).toHaveBeenCalledWith({ set: { "immich.apiUrl": "http://immich.example:2283" } });
    });
  });

  it("clears the Save button after a successful save instead of leaving it stuck on", async () => {
    // Regression test: dirty must not be write-only. Before the fix, dirty
    // was only ever set to true on change and never reset on a successful
    // Save, so the button stayed enabled forever and the draft never
    // resynced to the newly-saved server value.
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    const updated = settingsResponse({
      fields: settingsResponse().fields.map((f) =>
        f.key === "immich.apiUrl" ? { ...f, value: "http://immich.example:2283" } : f
      ),
    });
    vi.mocked(api.getSettings).mockResolvedValueOnce(settingsResponse()).mockResolvedValue(updated);
    vi.mocked(api.putSettings).mockResolvedValue(updated);

    renderWithClient(<SettingsPage />);

    const input = await screen.findByDisplayValue("http://immich:2283");
    await user.clear(input);
    await user.type(input, "http://immich.example:2283");
    await user.click(await screen.findByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
    });
    expect(await screen.findByDisplayValue("http://immich.example:2283")).toBeInTheDocument();
  });

  it("restores the Save button on a failed save so the edit can be retried without retyping", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());
    vi.mocked(api.putSettings).mockRejectedValue(new ApiError(422, "field \"immich.apiUrl\": must be a string"));

    renderWithClient(<SettingsPage />);

    const input = await screen.findByDisplayValue("http://immich:2283");
    await user.clear(input);
    await user.type(input, "http://immich.example:2283");
    await user.click(await screen.findByRole("button", { name: "Save" }));

    expect(await screen.findByText(/must be a string/)).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Save" })).toBeInTheDocument();
    expect(screen.getByDisplayValue("http://immich.example:2283")).toBeInTheDocument();
  });

  it("clears a secret's draft after a successful save instead of leaving the plaintext in the input", async () => {
    // A secret field's baseline is always "" (GET never returns the real
    // value), so the generic render-time resync never fires for it -- this
    // pins the explicit clear-on-save-click path added for that case.
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());
    vi.mocked(api.putSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    const secretInput = await screen.findByPlaceholderText("Set -- enter a new value to replace");
    await user.type(secretInput, "new-secret-value");
    await user.click(await screen.findByRole("button", { name: "Save" }));

    await waitFor(() => {
      expect(secretInput).toHaveValue("");
    });
  });

  it("fills a generatable secret field's draft with a fresh value and enables Save", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(
      settingsResponse({
        fields: [
          field({
            key: "immich.apiKey",
            label: "Immich API Key",
            value: undefined,
            source: "config",
            secret: true,
            generatable: true,
            hasValue: true,
          }),
        ],
      })
    );

    renderWithClient(<SettingsPage />);

    const row = await screen.findByTestId("field-row-immich.apiKey");
    const generateButton = within(row).getByRole("button", { name: "Generate" });
    await user.click(generateButton);

    const secretInput = within(row).getByPlaceholderText("Set -- enter a new value to replace");
    // 32 random bytes as base64url with padding stripped is always 43
    // chars -- see SecretField.tsx's generateSecret doc comment.
    expect((secretInput as HTMLInputElement).value).toHaveLength(43);
    expect(within(row).getByRole("button", { name: "Save" })).toBeInTheDocument();
  });

  it("does not show a Generate button for a non-generatable secret field", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    const row = await screen.findByTestId("field-row-immich.apiKey");
    expect(within(row).queryByRole("button", { name: "Generate" })).not.toBeInTheDocument();
  });

  it("disables secret editing when secrets storage is unavailable", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse({ secretsAvailable: false }));

    renderWithClient(<SettingsPage />);

    const secretInput = await screen.findByPlaceholderText("Set -- enter a new value to replace");
    expect(secretInput).toBeDisabled();
  });

  it("reverts an overridden field via PUT {unset}", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValueOnce(settingsResponse());
    vi.mocked(api.putSettings).mockResolvedValue(settingsResponse());

    renderWithClient(<SettingsPage />);

    const revertButton = await screen.findByRole("button", { name: "Revert to config" });
    await user.click(revertButton);

    await waitFor(() => {
      expect(api.putSettings).toHaveBeenCalledWith({ unset: ["immich.apiUrl"] });
    });
  });

  it("shows an admin-required message on a 403 response", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockRejectedValue(new ApiError(403, "admin authorization required"));

    renderWithClient(<SettingsPage />);

    expect(await screen.findByText("Admin access is required to view settings.")).toBeInTheDocument();
  });

  it("shows the thumbnail status card under the Thumbnails settings group", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue({
      ...settingsResponse(),
      fields: [field({ key: "thumbnails.enabled", group: "Thumbnails", label: "Thumbnails Enabled", type: "bool", value: true })],
    });

    renderWithClient(<SettingsPage />);

    expect(await screen.findByText("0 pending · 2 ready · 0 unsupported · 0 failed")).toBeInTheDocument();
  });

  it("queues failed thumbnails from Maintenance and reports the count", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());
    vi.mocked(api.retryFailedThumbnails)
      .mockResolvedValueOnce({ requeued: 2 })
      .mockResolvedValueOnce({ requeued: 0 });

    renderWithClient(<SettingsPage />);

    const retry = await screen.findByRole("button", { name: "Retry failed thumbnails" });
    await user.click(retry);
    expect(await screen.findByText("Queued 2 thumbnails for retry.")).toBeInTheDocument();
    await user.click(retry);
    expect(await screen.findByText("No thumbnails eligible for retry.")).toBeInTheDocument();
    expect(api.retryFailedThumbnails).toHaveBeenCalledTimes(2);
  });

  it("requires a confirm step before firing the restart request", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());
    vi.mocked(api.postRestart).mockClear();
    vi.mocked(api.postRestart).mockResolvedValue({ ok: true });

    renderWithClient(<SettingsPage />);

    await user.click(await screen.findByRole("button", { name: "Restart server" }));
    expect(screen.getByText("Restart now?")).toBeInTheDocument();
    expect(api.postRestart).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByText("Restart now?")).not.toBeInTheDocument();
    expect(api.postRestart).not.toHaveBeenCalled();
  });

  it("fires the restart request and shows a restarting note after confirming", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());
    vi.mocked(api.postRestart).mockClear();
    vi.mocked(api.postRestart).mockResolvedValue({ ok: true });

    renderWithClient(<SettingsPage />);

    await user.click(await screen.findByRole("button", { name: "Restart server" }));
    await user.click(await screen.findByRole("button", { name: "Restart" }));

    await waitFor(() => {
      expect(api.postRestart).toHaveBeenCalledTimes(1);
    });
    expect(await screen.findByText(/Restarting…/)).toBeInTheDocument();
  });

  it("renders safely when pendingRestart is null and authz.groups is empty or null", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue(null as unknown as []);
    const responseWithNulls: SettingsResponse = {
      fields: [
        field({
          key: "authz.groups",
          type: "stringList",
          label: "Admin Groups",
          group: "Authorization",
          value: null as unknown as string[],
          source: "config",
          applyMode: "never",
          editable: false,
          readOnlyReason: "editable only via config.yaml/.env",
        }),
      ],
      pendingRestart: null as unknown as string[],
      secretsAvailable: true,
    };
    vi.mocked(api.getSettings).mockResolvedValue(responseWithNulls);

    renderWithClient(<SettingsPage />);

    expect(await screen.findByText("Admin Groups")).toBeInTheDocument();
    expect(screen.getByText("(empty -- every authenticated user is admin)")).toBeInTheDocument();
    expect(screen.getByText("No operator path rewrites configured.")).toBeInTheDocument();
  });

  it("supports adding, editing, deleting, saving, and reverting path rewrites", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.putSettings).mockResolvedValue({ fields: [], pendingRestart: [], secretsAvailable: true });
    vi.mocked(api.getSettings).mockResolvedValue(
      settingsResponse({
        fields: [
          field({
            key: "pathRewrites",
            type: "pathRewriteList",
            label: "Operator Path Rewrites",
            group: "Path Resolution",
            value: [{ from: "D:\\Footage", to: "/storage/footage" }],
            source: "override",
            applyMode: "live",
            editable: true,
          }),
        ],
      })
    );

    renderWithClient(<SettingsPage />);

    expect(await screen.findByDisplayValue("D:\\Footage")).toBeInTheDocument();
    expect(screen.getByDisplayValue("/storage/footage")).toBeInTheDocument();

    // Add a new rule
    const fromInput = screen.getByPlaceholderText(/Original host prefix/);
    const toInput = screen.getByPlaceholderText(/Target container prefix/);
    const addBtn = screen.getByRole("button", { name: "Add Rule" });

    await user.type(fromInput, "E:\\Raw");
    await user.type(toInput, "/storage/raw");
    await user.click(addBtn);

    expect(screen.getByDisplayValue("E:\\Raw")).toBeInTheDocument();
    expect(screen.getByDisplayValue("/storage/raw")).toBeInTheDocument();

    // Save rewrites
    const saveBtn = screen.getByRole("button", { name: "Save Rewrites" });
    await user.click(saveBtn);

    await waitFor(() => {
      expect(api.putSettings).toHaveBeenCalledWith({
        set: {
          pathRewrites: [
            { from: "D:\\Footage", to: "/storage/footage" },
            { from: "E:\\Raw", to: "/storage/raw" },
          ],
        },
      });
    });

    // Revert to config
    const revertBtn = screen.getByRole("button", { name: "Revert to config" });
    await user.click(revertBtn);

    await waitFor(() => {
      expect(api.putSettings).toHaveBeenCalledWith({
        unset: ["pathRewrites"],
      });
    });
  });

  it("maps every group in GROUP_TO_CATEGORY to an existing category", () => {
    const validCategoryIds = new Set(CATEGORIES.map((c) => c.id));
    for (const [group, catId] of Object.entries(GROUP_TO_CATEGORY)) {
      expect(validCategoryIds.has(catId), `group "${group}" mapped to unknown category "${catId}"`).toBe(true);
    }
  });

  it("edits the smart search model with the curated select and never saves an invalid custom name", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    const response = settingsResponse({
      fields: [
        field({
          key: "smartSearch.model",
          label: "CLIP Model",
          group: "Smart search",
          value: "ViT-B-32__openai",
          source: "config",
        }),
      ],
    });
    vi.mocked(api.getSettings).mockResolvedValue(response);
    vi.mocked(api.putSettings).mockResolvedValue(response);

    renderWithClient(<SettingsPage />);

    const select = await screen.findByLabelText("CLIP Model");
    await user.selectOptions(select, "Custom model name…");
    const custom = screen.getByLabelText("Custom CLIP model name");
    await user.clear(custom);
    expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
    await user.type(custom, "my model");
    expect(custom).toHaveAccessibleDescription(/cannot contain whitespace or slashes/);
    expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
    await user.clear(custom);
    await user.type(custom, "ViT-L-14__openai");
    expect(await screen.findByRole("button", { name: "Save" })).toBeInTheDocument();

    await user.selectOptions(select, "XLM-Roberta-Large-Vit-B-16Plus");
    await user.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(api.putSettings).toHaveBeenCalledWith({ set: { "smartSearch.model": "XLM-Roberta-Large-Vit-B-16Plus" } });
    });
  });

  it("closes the custom model input once a curated name typed into it is saved", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    const modelField = (value: string) =>
      settingsResponse({
        fields: [
          field({
            key: "smartSearch.model",
            label: "CLIP Model",
            group: "Smart search",
            value,
            source: "config",
          }),
        ],
      });
    const curated = "XLM-Roberta-Large-Vit-B-16Plus";
    vi.mocked(api.getSettings).mockResolvedValue(modelField("ViT-B-32__openai"));
    vi.mocked(api.putSettings).mockImplementation(async () => {
      // The refetch after the save sees the stored value too.
      vi.mocked(api.getSettings).mockResolvedValue(modelField(curated));
      return modelField(curated);
    });

    renderWithClient(<SettingsPage />);

    const select = await screen.findByLabelText("CLIP Model");
    await user.selectOptions(select, "Custom model name…");
    const custom = screen.getByLabelText("Custom CLIP model name");
    await user.clear(custom);
    await user.type(custom, curated);
    // Typing through a curated name keeps the custom input open.
    expect(screen.getByLabelText("Custom CLIP model name")).toHaveValue(curated);

    await user.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => {
      expect(api.putSettings).toHaveBeenCalledWith({ set: { "smartSearch.model": curated } });
    });
    // The saved value keys a remount: the curated option shows again.
    await waitFor(() => {
      expect(screen.queryByLabelText("Custom CLIP model name")).not.toBeInTheDocument();
    });
    expect(screen.getByLabelText("CLIP Model")).toHaveValue(curated);
  });

  it("renders fields in the Metadata & lineage group under Workers & Indexing category", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(
      settingsResponse({
        fields: [
          field({
            key: "metadata.autoInherit",
            type: "bool",
            label: "Auto-Inherit Metadata",
            group: "Metadata & lineage",
            value: true,
            source: "config",
            applyMode: "live",
            editable: true,
          }),
        ],
      })
    );

    renderWithClient(<SettingsPage />);

    // Verify Metadata & lineage group and setting label are rendered
    expect(await screen.findByRole("heading", { name: "Metadata & lineage" })).toBeInTheDocument();
    expect(screen.getByText("Auto-Inherit Metadata")).toBeInTheDocument();
  });
});

describe("SettingsPage: list editing, saved state and links", () => {
  const proxies = () =>
    settingsResponse({
      fields: [
        field({
          key: "http.trustedProxies",
          type: "stringList",
          label: "Trusted Proxies",
          group: "HTTP",
          value: ["10.0.0.1"],
          source: "config",
          applyMode: "restart",
          editable: true,
        }),
      ],
    });

  it("edits a stringList setting and saves it as an array", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(proxies());
    vi.mocked(api.putSettings).mockResolvedValue(proxies());
    renderWithClient(<SettingsPage />);

    const input = await screen.findByLabelText("Trusted Proxies");
    await user.type(input, "192.168.1.0/24{Enter}");
    // A duplicate is refused.
    await user.type(input, "10.0.0.1");
    expect(screen.getByText("Already in the list.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add" })).toBeDisabled();
    await user.clear(input);
    await user.click(screen.getByRole("button", { name: "Remove 10.0.0.1" }));
    await user.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(api.putSettings).toHaveBeenCalled());
    expect(vi.mocked(api.putSettings).mock.calls[0][0]).toEqual({ set: { "http.trustedProxies": ["192.168.1.0/24"] } });
    expect(await screen.findByRole("status")).toHaveTextContent("Saved");
  });

  it("shows a failed save next to the field that failed", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(proxies());
    vi.mocked(api.putSettings).mockRejectedValue(new ApiError(422, "entry 0 is not an IP or CIDR"));
    renderWithClient(<SettingsPage />);

    await user.type(await screen.findByLabelText("Trusted Proxies"), "nope{Enter}");
    await user.click(screen.getByRole("button", { name: "Save" }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("entry 0 is not an IP or CIDR");
    // Inline, inside the Trusted Proxies row -- not a banner at the top.
    expect(alert.closest("div")?.textContent).toContain("Trusted Proxies");
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("links to Companion Pairing with a router link, not a full page load", async () => {
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const router = createMemoryRouter(
      [
        { path: "/settings", element: <SettingsPage /> },
        { path: "/companion", element: <div>companion page</div> },
      ],
      { initialEntries: ["/settings"] },
    );
    render(
      <ThemeProvider>
        <QueryClientProvider client={queryClient}>
          <RouterProvider router={router} />
        </QueryClientProvider>
      </ThemeProvider>,
    );

    await userEvent.click(await screen.findByRole("link", { name: "Open Companion Pairing" }));
    expect(await screen.findByText("companion page")).toBeInTheDocument();
  });

  it("edits and saves camera clock offsets", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue({
      ...settingsResponse(),
      fields: [
        ...settingsResponse().fields,
        {
          key: "cameraClockOffsets",
          type: "cameraClockOffsetList",
          label: "Camera Clock Offsets",
          group: "Cameras & time",
          value: [],
          source: "config",
          applyMode: "live",
          secret: false,
          editable: true,
        },
      ],
    });
    vi.mocked(api.putSettings).mockResolvedValue({
      ...settingsResponse(),
      fields: [],
    });
    renderWithClient(<SettingsPage />);

    const camInput = await screen.findByLabelText("New camera serial or model");
    const offInput = screen.getByLabelText("New camera offset in seconds");
    await user.type(camInput, "X100V");
    await user.clear(offInput);
    await user.type(offInput, "7200");
    await user.click(screen.getByRole("button", { name: "Add Offset" }));
    await user.click(screen.getByRole("button", { name: "Save Offsets" }));

    await waitFor(() => expect(api.putSettings).toHaveBeenCalled());
    expect(vi.mocked(api.putSettings).mock.calls[0][0]).toEqual({
      set: { cameraClockOffsets: [{ camera: "X100V", offsetSeconds: 7200 }] },
    });
  });

  it("allows clearing and typing a negative offset into an existing cameraClockOffsets row", async () => {
    const user = userEvent.setup();
    vi.mocked(api.getSettings).mockResolvedValue({
      ...settingsResponse(),
      fields: [
        ...settingsResponse().fields,
        {
          key: "cameraClockOffsets",
          type: "cameraClockOffsetList",
          label: "Camera Clock Offsets",
          group: "Cameras & time",
          value: [{ camera: "X100V", offsetSeconds: 3600 }],
          source: "override",
          applyMode: "live",
          secret: false,
          editable: true,
        },
      ],
    });
    vi.mocked(api.putSettings).mockResolvedValue({
      ...settingsResponse(),
      fields: [],
    });
    renderWithClient(<SettingsPage />);

    const offInput = await screen.findByLabelText("Offset 1 seconds");
    expect((offInput as HTMLInputElement).value).toBe("3600");

    await user.clear(offInput);
    expect((offInput as HTMLInputElement).value).toBe("");
    expect(screen.queryByRole("button", { name: "Save Offsets" })).not.toBeInTheDocument();

    await user.type(offInput, "-3600");
    expect((offInput as HTMLInputElement).value).toBe("-3600");

    await user.click(screen.getByRole("button", { name: "Save Offsets" }));
    await waitFor(() => expect(api.putSettings).toHaveBeenCalled());
    expect(vi.mocked(api.putSettings).mock.calls[0][0]).toEqual({
      set: { cameraClockOffsets: [{ camera: "X100V", offsetSeconds: -3600 }] },
    });
  });
  it("edits and saves camera time zones", async () => {
    const user = userEvent.setup();
    vi.mocked(api.getSettings).mockResolvedValue({
      ...settingsResponse(),
      fields: [
        ...settingsResponse().fields,
        {
          key: "cameraTimezones",
          type: "cameraTimezoneList",
          label: "Camera Time Zones",
          group: "Cameras & time",
          value: [],
          source: "config",
          applyMode: "live",
          secret: false,
          editable: true,
        },
      ],
    });
    vi.mocked(api.putSettings).mockResolvedValue({ ...settingsResponse(), fields: [] });
    renderWithClient(<SettingsPage />);

    await user.type(await screen.findByLabelText("New camera serial or model for time zone"), "EOS 600D");
    await user.type(screen.getByLabelText("New camera time zone"), "Europe/Berlin");
    await user.click(screen.getByRole("button", { name: "Add Time Zone" }));
    await user.click(screen.getByRole("button", { name: "Save Time Zones" }));

    await waitFor(() => expect(api.putSettings).toHaveBeenCalled());
    expect(vi.mocked(api.putSettings).mock.calls[0][0]).toEqual({
      set: { cameraTimezones: [{ camera: "EOS 600D", timezone: "Europe/Berlin" }] },
    });
  });

  it("starts the capture-time zone backfill and links to the jobs list", async () => {
    const user = userEvent.setup();
    vi.mocked(api.runCaptureTimezoneBackfill).mockResolvedValue({ jobId: 17 });
    renderWithClient(<SettingsPage />);

    await user.click(await screen.findByRole("button", { name: "Run capture-time backfill" }));
    expect(await screen.findByText(/Started job #17/)).toBeInTheDocument();
    expect(api.runCaptureTimezoneBackfill).toHaveBeenCalledTimes(1);
  });

  it("keeps the unsaved-changes guard after editing a field and re-rendering", async () => {
    const user = userEvent.setup();
    vi.mocked(api.config).mockResolvedValue({ version: "v1.2.3" });
    vi.mocked(api.listPathRewrites).mockResolvedValue([]);
    vi.mocked(api.getSettings).mockResolvedValue(settingsResponse());
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const router = createMemoryRouter(
      [
        { path: "/settings", element: <SettingsPage /> },
        { path: "/other", element: <div>other page</div> },
      ],
      { initialEntries: ["/settings"] },
    );
    render(
      <ThemeProvider>
        <QueryClientProvider client={queryClient}>
          <RouterProvider router={router} />
        </QueryClientProvider>
      </ThemeProvider>,
    );

    const input = await screen.findByDisplayValue("http://immich:2283");
    await user.type(input, "x");
    await router.navigate("/other");
    expect(await screen.findByText(/You have unsaved settings changes/)).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/settings");
  });
});
