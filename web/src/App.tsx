import { useEffect, useRef, useState } from "react";
import { Navigate, NavLink, Outlet, useLocation, useMatches, useNavigate } from "react-router";
import type { RouteHandle } from "./router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEventStream } from "./hooks/useEventStream";
import { useIsDesktop } from "./hooks/useIsDesktop";
import { useModalFocus } from "./hooks/useModalFocus";
import { useMe, useUnlinkedCount, useConfig, usePeopleNavVisible, useInbox, useRetireCandidates } from "./hooks/queries";
import { api, API_AUTH_ERROR_EVENT, ME_PATH, type ApiAuthErrorDetail } from "./api/client";
import { AuthErrorBanner } from "./components/AuthErrorBanner";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { UserMenu } from "./components/UserMenu";
import BrandMark from "./components/BrandMark";
import MfaChallengeForm from "./components/MfaChallengeForm";
import { clearAssetListQuery, storedAssetsPath } from "./lib/assetView";

// isAuthFailure reports whether a /api/v1/me error means "no signed-in
// session": the server answers an anonymous request in local or both mode
// with 403 "authentication required" (auth.RequireAdmin with a nil
// Principal), and 401 is the generic "session lost". Duck-typed on
// .status rather than instanceof ApiError so a mocked api module in tests
// doesn't have to re-export the class.
function isAuthFailure(error: unknown): boolean {
  const status = (error as { status?: unknown } | null)?.status;
  return status === 401 || status === 403;
}

function NavItem({
  to,
  onClick,
  children,
}: {
  to: string;
  onClick?: React.MouseEventHandler<HTMLAnchorElement>;
  children: React.ReactNode;
}) {
  return (
    <NavLink
      to={to}
      onClick={onClick}
      className={({ isActive }) =>
        `flex items-center justify-between rounded px-3 py-2 text-sm font-medium ${
          isActive ? "bg-neutral-800 text-neutral-100" : "text-neutral-400 hover:bg-neutral-900 hover:text-neutral-200"
        }`
      }
    >
      {children}
    </NavLink>
  );
}

// Layout wraps every signed-in route (router.tsx; /login and
// /password-reset render outside it). It owns the SSE hook, the auth
// banner, and the nav sidebar.
//
// A signed-out visitor in local or both auth mode (GET /api/v1/setup/status)
// is redirected to /login with the path they asked for in location state,
// and LoginPage returns them there after sign-in. Forward mode has no local
// login page, so it keeps rendering the shell and leaves sign-in to the
// reverse proxy.
//
// When me.mfaRequired is true (half-authed session after a page reload
// during an MFA challenge), the layout renders only the MFA challenge
// form instead of the full nav shell. This closes the reload-during-
// challenge gap identified in PR #459 round-3 suggestion #1: without
// this, a reload strands the SPA half-authenticated because the 403
// from MFAGate on every API call renders a dead shell.
export function Layout() {
  const meQuery = useMe();
  const me = meQuery.data;
  const location = useLocation();
  const matches = useMatches();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const fullWidth = matches.some(
    (match) => (match.handle as RouteHandle | undefined)?.fullWidth === true,
  );

  // Below the md breakpoint the sidebar collapses behind a menu button in
  // a top bar and opens as a modal drawer over the page. It closes on
  // navigation (render-time state adjustment, same pattern as
  // AssetListPage's filter reset), on any nav link click, on Escape and on a
  // click on the backdrop. At md and up it is always shown and navOpen is
  // held false, so narrowing the window again does not reopen the drawer.
  const [navOpen, setNavOpen] = useState(false);
  const [navPath, setNavPath] = useState(location.pathname);
  if (location.pathname !== navPath) {
    setNavPath(location.pathname);
    setNavOpen(false);
  }
  const isDesktop = useIsDesktop();
  if (isDesktop && navOpen) {
    setNavOpen(false);
  }
  const drawerRef = useRef<HTMLDivElement>(null);
  const toggleRef = useRef<HTMLButtonElement>(null);
  useModalFocus(drawerRef, {
    active: navOpen,
    onEscape: () => setNavOpen(false),
    initialFocusSelector: "a[href]",
    returnFocusRef: toggleRef,
  });

  // A failed /me keeps the last good data (TanStack Query retains it), so
  // "signed in" must also check the latest fetch didn't fail on auth.
  const authFailed = meQuery.isError === true && isAuthFailure(meQuery.error);
  const signedIn = !!me?.authenticated && !authFailed;
  // Signed out: the latest /me failed on auth, or (forward mode with no
  // identity headers) answered for an anonymous browser. LoginPage drops
  // the cached /me before navigating back here, so a pre-login 403 can't
  // bounce a freshly signed-in user straight back to /login.
  const signedOut =
    authFailed || (meQuery.isSuccess === true && me?.kind === "user" && !me.authenticated);

  // Only a signed-out visitor needs the auth mode: local and both mode
  // have a /login page to send them to; forward mode leaves sign-in to
  // the reverse proxy, so it keeps rendering the shell as before.
  const setupStatus = useQuery({
    queryKey: ["setup-status"],
    queryFn: api.setupStatus,
    enabled: signedOut,
    retry: false,
  });

  const { disconnected } = useEventStream({ enabled: signedIn && !me?.mfaRequired });
  const { data: unlinkedCount } = useUnlinkedCount({ enabled: signedIn && !me?.mfaRequired });
  const { data: config } = useConfig({ enabled: signedIn && !me?.mfaRequired });
  const { data: inbox } = useInbox({ enabled: signedIn && !me?.mfaRequired && me?.isAdmin === true });
  const heldCount = inbox?.items?.filter((item) => item.state === "HELD").length ?? 0;
  const { data: retire } = useRetireCandidates({ enabled: signedIn && !me?.mfaRequired && me?.isAdmin === true });
  const reviewCount = retire?.length ?? 0;
  const mapEnabled = config?.map?.enabled === true;
  const adminNav = [
    { to: "/processing", label: "Processing", show: me?.isAdmin === true },
    { to: "/storage-health", label: "Storage Health", show: true },
    { to: "/companion", label: "Companion Pairing", show: true },
    { to: "/audit-log", label: "Audit Log", show: me?.isAdmin === true },
    { to: "/users", label: "Users", show: me?.isAdmin === true },
    { to: "/settings", label: "Settings", show: true },
  ].filter((item) => item.show);
  const peopleEnabled = usePeopleNavVisible(signedIn && !me?.mfaRequired);

  // Any 401/403 from another endpoint may mean the session just expired:
  // re-check /me so the redirect below can fire. Skipped for /me's own
  // failure, which would otherwise loop.
  useEffect(() => {
    const onAuthError = (e: Event) => {
      const detail = (e as CustomEvent<ApiAuthErrorDetail>).detail;
      if (!detail || detail.path === ME_PATH) return;
      // cancelRefetch: false joins an in-flight /me instead of restarting
      // it once per failing query on a page full of them.
      void queryClient.invalidateQueries({ queryKey: ["me"] }, { cancelRefetch: false });
    };
    window.addEventListener(API_AUTH_ERROR_EVENT, onAuthError);
    return () => window.removeEventListener(API_AUTH_ERROR_EVENT, onAuthError);
  }, [queryClient]);

  const mfaChallengeMutation = useMutation({
    mutationFn: api.mfaChallenge,
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["me"] });
    },
  });

  const logoutMutation = useMutation({
    mutationFn: api.logout,
    onSuccess: () => {
      clearAssetListQuery();
      void queryClient.invalidateQueries({ queryKey: ["me"] });
    },
  });

  if (signedOut) {
    const mode = setupStatus.data?.mode;
    if (mode === "local" || mode === "both") {
      const from = `${location.pathname}${location.search}${location.hash}`;
      return <Navigate to="/login" replace state={{ from }} />;
    }
    if (setupStatus.isPending) {
      return (
        <div className="flex min-h-screen items-center justify-center bg-neutral-950 text-neutral-400">
          Checking sign-in…
        </div>
      );
    }
    // Forward mode, or the status probe failed: fall through to the shell.
  }

  if (me?.mfaRequired && !authFailed) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-neutral-950">
        <div className="w-full max-w-sm rounded-lg border border-neutral-800 bg-neutral-900 p-6 shadow">
          <div className="mb-4 flex items-center gap-2">
            <BrandMark className="h-5 w-5 text-brand" />
            <span className="text-lg font-semibold">
              <span className="font-normal">branch</span>DAM
            </span>
          </div>
          <MfaChallengeForm
            onSubmit={(code) => mfaChallengeMutation.mutate({ code })}
            pending={mfaChallengeMutation.isPending}
            error={mfaChallengeMutation.error?.message}
          />
          <button
            type="button"
            onClick={() => logoutMutation.mutate()}
            disabled={logoutMutation.isPending}
            className="mt-4 w-full text-xs text-neutral-500 hover:text-neutral-300 disabled:opacity-50"
          >
            {logoutMutation.isPending ? "Signing out…" : "Sign out"}
          </button>
        </div>
      </div>
    );
  }

  const onAssetList = location.pathname === "/assets" || location.pathname === "/";
  const assetsHref = onAssetList ? `/assets${location.search}` : storedAssetsPath();

  return (
    <div className="flex h-screen flex-col md:flex-row">
      <AuthErrorBanner />
      <header className="flex shrink-0 items-center justify-between border-b border-neutral-800 px-4 py-2 md:hidden">
        <div className="flex items-center gap-2" inert={navOpen}>
          <BrandMark className="h-5 w-5 text-brand" />
          <span className="text-lg font-semibold">
            <span className="font-normal">branch</span>DAM
          </span>
        </div>
        <button
          ref={toggleRef}
          type="button"
          onClick={() => setNavOpen((open) => !open)}
          aria-controls="app-nav"
          aria-expanded={navOpen}
          aria-label={navOpen ? "Close navigation" : "Open navigation"}
          className="rounded p-2 text-neutral-300 hover:bg-neutral-800"
        >
          <svg aria-hidden="true" viewBox="0 0 20 20" className="h-5 w-5" fill="none" stroke="currentColor" strokeWidth="1.5">
            {navOpen ? <path d="M5 5l10 10M15 5L5 15" strokeLinecap="round" /> : <path d="M3 6h14M3 10h14M3 14h14" strokeLinecap="round" />}
          </svg>
        </button>
      </header>
      {navOpen && (
        <div className="fixed inset-0 z-30 bg-black/60 md:hidden" aria-hidden="true" onClick={() => setNavOpen(false)} />
      )}
      {/* A plain sidebar at md and up; a modal dialog while open below it.
          The click handler closes the drawer as soon as a link is followed,
          also when the path stays the same or a page blocks the navigation
          with its own prompt, which would be inert behind the drawer. */}
      <div
        ref={drawerRef}
        id="app-nav"
        role={navOpen ? "dialog" : undefined}
        aria-modal={navOpen ? true : undefined}
        aria-label={navOpen ? "Navigation" : undefined}
        tabIndex={navOpen ? -1 : undefined}
        onClick={(e) => {
          if (e.button !== 0 || e.metaKey || e.altKey || e.ctrlKey || e.shiftKey) return;
          if ((e.target as Element).closest("a")) setNavOpen(false);
        }}
        className={`${
          navOpen ? "fixed inset-y-0 left-0 z-40 block overflow-y-auto shadow-xl" : "hidden"
        } w-56 shrink-0 border-r border-neutral-800 bg-neutral-950 p-4 md:relative md:z-auto md:block md:shadow-none`}
      >
        <nav aria-label="Main">
          <div className="mb-6 hidden items-center gap-2 md:flex">
            <BrandMark className="h-5 w-5 text-brand" />
            <span className="text-lg font-semibold">
              <span className="font-normal">branch</span>DAM
            </span>
          </div>
          <div className="space-y-1">
            <NavItem
              to={assetsHref}
              onClick={(e) => {
                if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.altKey || e.ctrlKey || e.shiftKey) {
                  return;
                }
                e.preventDefault();
                void navigate(onAssetList ? `/assets${location.search}` : storedAssetsPath());
              }}
            >
              <span>Assets</span>
              {unlinkedCount && unlinkedCount > 0 ? (
                <span className="rounded bg-amber-900 px-1.5 py-0.5 text-xs text-amber-200" title={`${unlinkedCount} unlinked nodes`}>
                  {unlinkedCount}
                </span>
              ) : null}
            </NavItem>
            <NavItem to="/collections">Collections</NavItem>
            <NavItem to="/audit">Audit Queue</NavItem>
            {me?.isAdmin === true && (
              <NavItem to="/inbox">
                <span>Inbox</span>
                {heldCount > 0 && (
                  <span className="rounded bg-amber-900 px-1.5 py-0.5 text-xs text-amber-200" title={`${heldCount} files need a decision`}>
                    {heldCount}
                  </span>
                )}
              </NavItem>
            )}
            {me?.isAdmin === true && (
              <NavItem to="/review">
                <span>Review</span>
                {reviewCount > 0 && (
                  <span className="rounded bg-amber-900 px-1.5 py-0.5 text-xs text-amber-200" title={`${reviewCount} files to review`}>
                    {reviewCount}
                  </span>
                )}
              </NavItem>
            )}
            {mapEnabled && <NavItem to="/map">Map</NavItem>}
            {peopleEnabled && <NavItem to="/people">People</NavItem>}
            <NavItem to="/ingest">Ingest</NavItem>
            <NavItem to="/jobs">Ingest Jobs</NavItem>
          </div>
          {/* Settings, Storage Health and Companion Pairing are open to every
              signed-in user, so the group always has an entry; the heading
              still follows the entry count to stay correct if that changes. */}
          {adminNav.length > 0 && (
            <div className="mt-4 space-y-1 border-t border-neutral-800 pt-4" role="group" aria-labelledby="app-nav-admin">
              <h2 id="app-nav-admin" className="px-3 pb-1 text-xs font-semibold uppercase tracking-wide text-neutral-500">
                Administration
              </h2>
              {adminNav.map((item) => (
                <NavItem key={item.to} to={item.to}>
                  {item.label}
                </NavItem>
              ))}
            </div>
          )}
          {disconnected && (
            <div
              role="status"
              aria-live="polite"
              className="mt-4 flex items-center gap-2 rounded border border-amber-800/60 bg-amber-950/60 px-2.5 py-1.5 text-xs text-amber-300"
            >
              <span className="h-2 w-2 shrink-0 rounded-full bg-amber-400 animate-pulse" />
              <span>Reconnecting…</span>
            </div>
          )}
          {me && me.kind === "user" && me.name && (
            <div className="absolute bottom-4 left-4 right-4">
              <UserMenu me={me} />
            </div>
          )}
        </nav>
        {/* aria-modal hides the menu button from screen readers, so the
            drawer needs a close control of its own. Visible only when
            focused. */}
        {navOpen && (
          <button
            type="button"
            onClick={() => setNavOpen(false)}
            className="sr-only rounded bg-neutral-800 text-xs text-neutral-100 focus:not-sr-only focus:absolute focus:right-2 focus:top-2 focus:px-3 focus:py-1"
          >
            Close menu
          </button>
        )}
      </div>
      <main className="min-w-0 flex-1 overflow-auto" inert={navOpen}>
        <ErrorBoundary resetKey={`${location.pathname}${location.search}`}>
          {fullWidth ? (
            <Outlet />
          ) : (
            <div data-testid="page-width-cap" className="mx-auto grid min-h-full w-full max-w-screen-2xl grid-cols-1">
              <Outlet />
            </div>
          )}
        </ErrorBoundary>
      </main>
    </div>
  );
}
