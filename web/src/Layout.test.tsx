import { act, render, screen, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { compile } from "tailwindcss";
import { Layout } from "./App";

vi.mock("./hooks/useEventStream", () => ({
  useEventStream: vi.fn(() => ({ disconnected: false })),
}));

vi.mock("./hooks/queries", () => ({
  useMe: vi.fn(),
  useUnlinkedCount: vi.fn(() => ({ data: 0 })),
  useInbox: vi.fn(() => ({ data: { configured: true, items: [{ state: "HELD" }, { state: "FILED" }] } })),
  usePeopleNavVisible: vi.fn(() => false),
  useRetireCandidates: vi.fn(() => ({ data: [{ id: 1 }, { id: 2 }] })),
  useConfig: vi.fn(() => ({ data: { version: "v1.0.0", map: { enabled: true, tileUrl: "https://tile.openstreetmap.org/{z}/{x}/{y}.png", attribution: "© OpenStreetMap contributors" } } })),
}));

vi.mock("./api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./api/client")>();
  return {
    ...actual,
    api: {
      logout: vi.fn().mockResolvedValue(undefined),
      mfaChallenge: vi.fn().mockResolvedValue({ ok: true }),
      setupStatus: vi.fn().mockResolvedValue({ readyForSetup: false, mode: "local" }),
    },
  };
});

import { useMe, useConfig, useUnlinkedCount, usePeopleNavVisible } from "./hooks/queries";
import { useEventStream } from "./hooks/useEventStream";
import { api } from "./api/client";
import { storeAssetListQuery, storedAssetListQuery } from "./lib/assetView";

function renderLayout(meData: ReturnType<typeof useMe>["data"]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  (useMe as ReturnType<typeof vi.fn>).mockReturnValue({ data: meData });

  const router = createMemoryRouter(
    [
      {
        path: "/",
        element: <Layout />,
        children: [
          { index: true, element: <div>child content</div> },
        ],
      },
    ],
    { initialEntries: ["/"] },
  );

  return render(
    <QueryClientProvider client={qc}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe("Layout MFA challenge gate", () => {
  it("renders MFA challenge form when me.mfaRequired is true", () => {
    renderLayout({
      kind: "user",
      authenticated: true,
      isAdmin: false,
      isLocal: true,
      localUserId: 1,
      mfaRequired: true,
      mfaVerified: false,
    });

    expect(screen.getByText(/two-factor authentication/i)).toBeInTheDocument();
    expect(screen.getByPlaceholderText("123456")).toBeInTheDocument();
  });

  it("does NOT render child content when mfaRequired is true", () => {
    renderLayout({
      kind: "user",
      authenticated: true,
      isAdmin: false,
      isLocal: true,
      localUserId: 1,
      mfaRequired: true,
      mfaVerified: false,
    });

    expect(screen.queryByText("child content")).not.toBeInTheDocument();
  });

  it("gates useUnlinkedCount and useConfig on signedIn && !mfaRequired", () => {
    const unauth = renderLayout({
      kind: "user",
      authenticated: false,
      isAdmin: false,
    });
    expect(useUnlinkedCount).toHaveBeenLastCalledWith({ enabled: false });
    expect(useConfig).toHaveBeenLastCalledWith({ enabled: false });
    unauth.unmount();

    const mfaPending = renderLayout({
      kind: "user",
      authenticated: true,
      isAdmin: false,
      isLocal: true,
      localUserId: 1,
      mfaRequired: true,
      mfaVerified: false,
    });
    expect(useUnlinkedCount).toHaveBeenLastCalledWith({ enabled: false });
    expect(useConfig).toHaveBeenLastCalledWith({ enabled: false });
    mfaPending.unmount();

    renderLayout({
      kind: "user",
      authenticated: true,
      isAdmin: false,
      mfaRequired: false,
    });
    expect(useUnlinkedCount).toHaveBeenLastCalledWith({ enabled: true });
    expect(useConfig).toHaveBeenLastCalledWith({ enabled: true });
  });

  it("renders nav shell and child content when mfaRequired is false", () => {
    renderLayout({
      kind: "user",
      authenticated: true,
      isAdmin: false,
      isLocal: true,
      localUserId: 1,
      mfaRequired: false,
      mfaVerified: true,
    });

    expect(screen.queryByText(/two-factor authentication/i)).not.toBeInTheDocument();
    expect(screen.getByText("child content")).toBeInTheDocument();
  });

  it("renders nav shell when me has no MFA fields (non-local user)", () => {
    renderLayout({
      kind: "user",
      authenticated: true,
      isAdmin: true,
    });

    expect(screen.queryByText(/two-factor authentication/i)).not.toBeInTheDocument();
    expect(screen.getByText("child content")).toBeInTheDocument();
  });

  it("shows sign-out button on challenge view", () => {
    renderLayout({
      kind: "user",
      authenticated: true,
      isAdmin: false,
      isLocal: true,
      localUserId: 1,
      mfaRequired: true,
      mfaVerified: false,
    });

    expect(screen.getByRole("button", { name: /sign out/i })).toBeInTheDocument();
  });

  it("clears stored asset list query when signing out from challenge view", async () => {
    window.sessionStorage.clear();
    storeAssetListQuery("mediaType=video");
    const user = (await import("@testing-library/user-event")).default.setup();

    renderLayout({
      kind: "user",
      authenticated: true,
      isAdmin: false,
      isLocal: true,
      localUserId: 1,
      mfaRequired: true,
      mfaVerified: false,
    });

    await user.click(screen.getByRole("button", { name: /sign out/i }));
    await vi.waitFor(() => {
      expect(api.logout).toHaveBeenCalled();
      expect(storedAssetListQuery()).toBe("");
    });
  });
});

describe("Layout live-update stream gate", () => {
  it("opens the stream for a signed-in session", () => {
    renderLayout({ kind: "user", authenticated: true, isAdmin: true });
    expect(useEventStream).toHaveBeenLastCalledWith({ enabled: true });
  });

  it("keeps it closed while an MFA challenge is pending", () => {
    renderLayout({
      kind: "user",
      authenticated: true,
      isAdmin: false,
      isLocal: true,
      localUserId: 1,
      mfaRequired: true,
      mfaVerified: false,
    });
    expect(useEventStream).toHaveBeenLastCalledWith({ enabled: false });
  });

  it("keeps it closed for an anonymous session", () => {
    renderLayout({ kind: "user", authenticated: false, isAdmin: false });
    expect(useEventStream).toHaveBeenLastCalledWith({ enabled: false });
  });
});

describe("Layout collapsible navigation", () => {
  // Phone width unless a test says otherwise.
  let desktop = false;
  const listeners = new Set<() => void>();

  beforeEach(() => {
    desktop = false;
    listeners.clear();
    vi.stubGlobal("matchMedia", (query: string) => ({
      get matches() {
        return query === "(min-width: 48rem)" && desktop;
      },
      addEventListener: (_: string, fn: () => void) => listeners.add(fn),
      removeEventListener: (_: string, fn: () => void) => listeners.delete(fn),
    }));
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  function renderAt(path: string) {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    (useMe as ReturnType<typeof vi.fn>).mockReturnValue({
      data: { kind: "user", authenticated: true, isAdmin: true },
    });
    const router = createMemoryRouter(
      [
        {
          path: "/",
          element: <Layout />,
          children: [
            { index: true, element: <div>home content</div> },
            { path: "audit", element: <div>audit content</div> },
            { path: "assets", element: <div>assets content</div> },
          ],
        },
      ],
      { initialEntries: [path] },
    );
    return render(
      <QueryClientProvider client={qc}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  }

  it("toggles the sidebar drawer from the menu button", async () => {
    const user = (await import("@testing-library/user-event")).default.setup();
    renderAt("/");

    const toggle = screen.getByRole("button", { name: "Open navigation" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(toggle).toHaveAttribute("aria-controls", "app-nav");
    const drawer = document.getElementById("app-nav");
    expect(drawer).toHaveClass("hidden", "md:block");

    await user.click(toggle);
    expect(screen.getByRole("button", { name: "Close navigation" })).toHaveAttribute("aria-expanded", "true");
    expect(drawer).toHaveClass("fixed");

    await user.keyboard("{Escape}");
    expect(screen.getByRole("button", { name: "Open navigation" })).toHaveAttribute("aria-expanded", "false");
  });

  it("closes the drawer after navigating", async () => {
    const user = (await import("@testing-library/user-event")).default.setup();
    renderAt("/");

    await user.click(screen.getByRole("button", { name: "Open navigation" }));
    await user.click(screen.getByRole("link", { name: "Audit Queue" }));

    expect(await screen.findByText("audit content")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Open navigation" })).toHaveAttribute("aria-expanded", "false");
  });

  describe("drawer focus", () => {
    async function openDrawer(path = "/") {
      const user = (await import("@testing-library/user-event")).default.setup();
      renderAt(path);
      await user.click(screen.getByRole("button", { name: "Open navigation" }));
      return user;
    }

    it("opens as a modal dialog with focus on the first nav link", async () => {
      await openDrawer();

      const drawer = screen.getByRole("dialog", { name: "Navigation" });
      expect(drawer).toHaveAttribute("aria-modal", "true");
      expect(screen.getByRole("link", { name: "Assets" })).toHaveFocus();
      expect(screen.getByRole("main")).toHaveAttribute("inert");
      expect(screen.getByRole("button", { name: "Close navigation" })).not.toHaveAttribute("inert");
    });

    it("keeps Tab and Shift+Tab inside the drawer", async () => {
      const user = await openDrawer();
      const first = screen.getByRole("link", { name: "Assets" });
      const last = screen.getByRole("button", { name: "Close menu" });

      await user.tab({ shift: true });
      expect(last).toHaveFocus();
      await user.tab();
      expect(first).toHaveFocus();
    });

    it("returns focus to the menu button on Escape", async () => {
      const user = await openDrawer();

      await user.keyboard("{Escape}");

      expect(screen.getByRole("button", { name: "Open navigation" })).toHaveFocus();
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(screen.getByRole("main")).not.toHaveAttribute("inert");
    });

    it("returns focus to the menu button from the close control and the backdrop", async () => {
      const user = await openDrawer();
      await user.click(screen.getByRole("button", { name: "Close menu" }));
      expect(screen.getByRole("button", { name: "Open navigation" })).toHaveFocus();

      await user.click(screen.getByRole("button", { name: "Open navigation" }));
      await user.click(document.querySelector("div[aria-hidden='true'].fixed") as HTMLElement);
      expect(screen.getByRole("button", { name: "Open navigation" })).toHaveFocus();
    });

    it("closes and returns focus on navigation, including to the current page", async () => {
      const user = await openDrawer("/assets");
      await user.click(screen.getByRole("link", { name: "Assets" }));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Open navigation" })).toHaveFocus();

      await user.click(screen.getByRole("button", { name: "Open navigation" }));
      await user.click(screen.getByRole("link", { name: "Audit Queue" }));
      expect(await screen.findByText("audit content")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Open navigation" })).toHaveFocus();
    });

    it("leaves the desktop layout without inert or a dialog role", async () => {
      desktop = true;
      // jsdom ignores md:hidden, so the menu button is still clickable here.
      await openDrawer();

      expect(document.getElementById("app-nav")).not.toHaveClass("fixed");
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(document.querySelector("[inert]")).toBeNull();
    });

    it("closes the drawer for good when the viewport widens past the breakpoint", async () => {
      await openDrawer();
      const resize = (wide: boolean) =>
        act(() => {
          desktop = wide;
          listeners.forEach((fn) => fn());
        });

      resize(true);
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(document.querySelector("[inert]")).toBeNull();

      resize(false);
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Open navigation" })).toHaveAttribute("aria-expanded", "false");
    });
  });
});

describe("Layout map navigation entry", () => {
  it("shows Map nav link when map.enabled is true and hides it when false", () => {
    (useConfig as ReturnType<typeof vi.fn>).mockReturnValue({
      data: {
        version: "v1.0.0",
        map: {
          enabled: true,
          tileUrl: "https://tile.openstreetmap.org/{z}/{x}/{y}.png",
          attribution: "© OpenStreetMap contributors",
        },
      },
    });
    const first = renderLayout({ kind: "user", authenticated: true, isAdmin: false });
    expect(screen.getByRole("link", { name: "Map" })).toBeInTheDocument();
    first.unmount();

    (useConfig as ReturnType<typeof vi.fn>).mockReturnValue({
      data: {
        version: "v1.0.0",
        map: {
          enabled: false,
          tileUrl: "https://tile.openstreetmap.org/{z}/{x}/{y}.png",
          attribution: "© OpenStreetMap contributors",
        },
      },
    });
    renderLayout({ kind: "user", authenticated: true, isAdmin: false });
    expect(screen.queryByRole("link", { name: "Map" })).not.toBeInTheDocument();
  });
});

describe("Layout administration navigation group", () => {
  const working = ["Assets", "Collections", "Audit Queue", "Map", "People", "Ingest", "Ingest Jobs"];
  const names = (el: HTMLElement) => within(el).getAllByRole("link").map((a) => a.textContent?.replace(/\d+$/, ""));

  beforeEach(() => {
    // Earlier describes leave map.enabled=false / people hidden behind mockReturnValue,
    // which vi.clearAllMocks() does not reset; pin both on so every working entry renders.
    (useConfig as ReturnType<typeof vi.fn>).mockReturnValue({
      data: { version: "v1.0.0", map: { enabled: true, tileUrl: "https://tile.openstreetmap.org/{z}/{x}/{y}.png", attribution: "© OpenStreetMap contributors" } },
    });
    (usePeopleNavVisible as ReturnType<typeof vi.fn>).mockReturnValue(true);
  });

  it("links the inbox with its held count for admins only", () => {
    const admin = renderLayout({ kind: "user", authenticated: true, isAdmin: true });
    expect(screen.getByRole("link", { name: /^Inbox\s*1$/ })).toHaveAttribute("href", "/inbox");
    expect(screen.getByRole("link", { name: /^Review\s*2$/ })).toHaveAttribute("href", "/review");
    admin.unmount();
    renderLayout({ kind: "user", authenticated: true, isAdmin: false });
    expect(screen.queryByRole("link", { name: /Inbox/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Review/ })).not.toBeInTheDocument();
  });

  it("lists every admin page under the Administration heading for an admin", () => {
    renderLayout({ kind: "user", authenticated: true, isAdmin: true });
    const nav = screen.getByRole("navigation", { name: "Main" });
    const group = within(nav).getByRole("group", { name: "Administration" });
    expect(names(group)).toEqual([
      "Processing",
      "Storage Health",
      "Companion Pairing",
      "Audit Log",
      "Users",
      "Settings",
    ]);
    for (const name of working) {
      expect(within(group).queryByRole("link", { name })).not.toBeInTheDocument();
      expect(within(nav).getByRole("link", { name })).toBeInTheDocument();
    }
    expect(within(nav).getByRole("link", { name: "Users" })).toHaveAttribute("href", "/users");
  });

  it("keeps the same entries for a non-admin, minus the admin-only ones", () => {
    renderLayout({ kind: "user", authenticated: true, isAdmin: false });
    const nav = screen.getByRole("navigation", { name: "Main" });
    const group = within(nav).getByRole("group", { name: "Administration" });
    expect(names(group)).toEqual(["Storage Health", "Companion Pairing", "Settings"]);
    for (const name of ["Processing", "Audit Log", "Users"]) {
      expect(within(nav).queryByRole("link", { name })).not.toBeInTheDocument();
    }
    for (const name of working) {
      expect(within(group).queryByRole("link", { name })).not.toBeInTheDocument();
      expect(within(nav).getByRole("link", { name })).toBeInTheDocument();
    }
  });
});

describe("Layout people navigation entry", () => {
  it("shows the People link only when face recognition is on or face data exists", () => {
    const visible = usePeopleNavVisible as ReturnType<typeof vi.fn>;
    visible.mockReturnValue(true);
    const first = renderLayout({ kind: "user", authenticated: true, isAdmin: false });
    expect(screen.getByRole("link", { name: "People" })).toHaveAttribute("href", "/people");
    first.unmount();

    visible.mockReturnValue(false);
    renderLayout({ kind: "user", authenticated: true, isAdmin: false });
    expect(screen.queryByRole("link", { name: "People" })).not.toBeInTheDocument();
  });
});

describe("Layout page width cap", () => {
  function renderWithHandle(path: string, handle?: { fullWidth?: boolean }) {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    (useMe as ReturnType<typeof vi.fn>).mockReturnValue({
      data: { kind: "user", authenticated: true, isAdmin: true },
    });
    const router = createMemoryRouter(
      [
        {
          path: "/",
          element: <Layout />,
          children: [
            { path: path.slice(1), element: <div>page body</div>, handle },
          ],
        },
      ],
      { initialEntries: [path] },
    );
    return render(
      <QueryClientProvider client={qc}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  }

  it("caps and centres page content at 1536 px (max-w-screen-2xl) by default", () => {
    renderWithHandle("/jobs");
    const cap = screen.getByTestId("page-width-cap");
    expect(cap).toHaveClass("mx-auto", "grid", "min-h-full", "w-full", "max-w-screen-2xl", "grid-cols-1");
    expect(cap).toContainElement(screen.getByText("page body"));
  });

  it("compiles max-w-screen-2xl to 96rem (1536 px) in the app stylesheet", async () => {
    const stylesDir = join(dirname(fileURLToPath(import.meta.url)), "styles");
    const entryCss = readFileSync(join(stylesDir, "index.css"), "utf8");
    const twDir = dirname(fileURLToPath(import.meta.resolve("tailwindcss/package.json")));
    const compiler = await compile(entryCss, {
      base: stylesDir,
      loadStylesheet: async (id, base) => {
        const path = id === "tailwindcss" ? join(twDir, "index.css") : resolve(base, id);
        return { path, base: dirname(path), content: readFileSync(path, "utf8") };
      },
    });
    const compiled = compiler.build(["max-w-screen-2xl"]);
    expect(compiled).toMatch(/--breakpoint-2xl:\s*96rem\s*;/);
    expect(compiled).toMatch(/\.max-w-screen-2xl\s*\{[^}]*max-width:\s*var\(--breakpoint-2xl\)/);
  });

  it("omits the width cap when the matched route sets handle.fullWidth", () => {
    renderWithHandle("/assets", { fullWidth: true });
    expect(screen.queryByTestId("page-width-cap")).not.toBeInTheDocument();
    expect(screen.getByText("page body")).toBeInTheDocument();
  });
});

describe("Layout page error boundary", () => {
  let broken = true;
  function Flaky() {
    if (broken) throw new Error("chunk failed to load");
    return <div>recovered content</div>;
  }

  function renderBroken() {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    (useMe as ReturnType<typeof vi.fn>).mockReturnValue({
      data: { kind: "user", authenticated: true, isAdmin: true },
    });
    const router = createMemoryRouter(
      [
        {
          path: "/",
          element: <Layout />,
          children: [
            { index: true, element: <Flaky /> },
            { path: "assets", element: <Flaky /> },
            { path: "audit", element: <div>audit content</div> },
          ],
        },
      ],
      { initialEntries: ["/"] },
    );
    render(
      <QueryClientProvider client={qc}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
  }

  beforeEach(() => {
    broken = true;
    // React and the boundary both log the caught error.
    vi.spyOn(console, "error").mockImplementation(() => {});
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("clears the error card when a sidebar link changes the route", async () => {
    const user = (await import("@testing-library/user-event")).default.setup();
    renderBroken();
    expect(screen.getByText("Something went wrong")).toBeInTheDocument();
    expect(screen.getByText("chunk failed to load")).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: "Audit Queue" }));

    expect(await screen.findByText("audit content")).toBeInTheDocument();
    expect(screen.queryByText("Something went wrong")).not.toBeInTheDocument();
  });

  it("keeps the error card when the route navigated to throws", async () => {
    const user = (await import("@testing-library/user-event")).default.setup();
    broken = false;
    renderBroken();
    await user.click(screen.getByRole("link", { name: "Audit Queue" }));
    expect(await screen.findByText("audit content")).toBeInTheDocument();

    broken = true;
    await user.click(screen.getByRole("link", { name: /^Assets/ }));

    expect(await screen.findByText("Something went wrong")).toBeInTheDocument();
  });

  it("still clears the error with Try Again on the same route", async () => {
    const user = (await import("@testing-library/user-event")).default.setup();
    renderBroken();
    broken = false;

    await user.click(screen.getByRole("button", { name: "Try Again" }));

    expect(screen.getByText("recovered content")).toBeInTheDocument();
    expect(screen.queryByText("Something went wrong")).not.toBeInTheDocument();
  });
});
