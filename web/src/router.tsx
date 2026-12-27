import { Suspense, lazy } from "react";
import { Navigate, createBrowserRouter, useLocation, type RouteObject } from "react-router";
import { Layout } from "./App";
import NotFoundPage from "./pages/NotFoundPage";
import { LEGACY_HASH_TO_PAGE, PERSONAL_PAGE_ID } from "./components/settings/settingsPages";

const AssetListPage = lazy(() => import("./pages/AssetListPage"));
const AssetDetailPage = lazy(() => import("./pages/AssetDetailPage"));
const PublishPreviewPage = lazy(() => import("./pages/PublishPreviewPage"));
const AuditQueuePage = lazy(() => import("./pages/AuditQueuePage"));
const MapPage = lazy(() => import("./pages/MapPage"));
const PeoplePage = lazy(() => import("./pages/PeoplePage"));
const CollectionsPage = lazy(() => import("./pages/CollectionsPage"));
const SamePersonPage = lazy(() => import("./pages/SamePersonPage"));
const PersonPage = lazy(() => import("./pages/PersonPage"));
const IngestPage = lazy(() => import("./pages/IngestPage"));
const IngestJobsPage = lazy(() => import("./pages/IngestJobsPage"));
const SettingsPage = lazy(() => import("./pages/SettingsPage"));
// One lazy chunk per Settings page; the keys are the CATEGORIES ids in
// components/settings/settingsPages.ts (router.test.tsx checks they match).
const settingsPageComponents: Record<string, React.LazyExoticComponent<React.ComponentType>> = {
  appearance: lazy(() => import("./pages/settings/AppearancePage")),
  ingest: lazy(() => import("./pages/settings/IngestPage")),
  cameras: lazy(() => import("./pages/settings/CamerasPage")),
  metadata: lazy(() => import("./pages/settings/MetadataPage")),
  places: lazy(() => import("./pages/settings/PlacesPage")),
  "tag-rules": lazy(() => import("./pages/settings/TagRulesPage")),
  intelligence: lazy(() => import("./pages/settings/IntelligencePage")),
  faces: lazy(() => import("./pages/settings/FacesPage")),
  "smart-search": lazy(() => import("./pages/settings/SmartSearchPage")),
  transcription: lazy(() => import("./pages/settings/TranscriptionPage")),
  ocr: lazy(() => import("./pages/settings/OcrPage")),
  llm: lazy(() => import("./pages/settings/LlmPage")),
  "asset-list": lazy(() => import("./pages/settings/AssetListPage")),
  map: lazy(() => import("./pages/settings/MapPage")),
  server: lazy(() => import("./pages/settings/ServerPage")),
  access: lazy(() => import("./pages/settings/AccessPage")),
  connections: lazy(() => import("./pages/settings/ConnectionsPage")),
  processing: lazy(() => import("./pages/settings/ProcessingPage")),
  retention: lazy(() => import("./pages/settings/RetentionPage")),
};

const settingsFallback = <div className="p-6 text-neutral-400">Loading settings…</div>;

// /settings has no page of its own: an old /settings#<section> link goes to
// the page that now holds the section, anything else to Appearance.
function SettingsIndexRedirect() {
  const { hash } = useLocation();
  const page = LEGACY_HASH_TO_PAGE[hash.replace(/^#/, "")] ?? PERSONAL_PAGE_ID;
  return <Navigate to={`/settings/${page}`} replace />;
}

const settingsChildren: RouteObject[] = [
  { index: true, element: <SettingsIndexRedirect /> },
  ...Object.entries(settingsPageComponents).map(([path, Page]): RouteObject => ({
    path,
    element: <Suspense fallback={settingsFallback}><Page /></Suspense>,
  })),
  { path: "*", element: <NotFoundPage /> },
];

// Exported so the Settings tests can mount just this subtree.
export const settingsRoute: RouteObject = {
  path: "settings",
  element: <Suspense fallback={settingsFallback}><SettingsPage /></Suspense>,
  children: settingsChildren,
};

const StorageHealthPage = lazy(() => import("./pages/StorageHealthPage"));
const CompanionPairingsPage = lazy(() => import("./pages/CompanionPairingsPage"));
const ProcessingPage = lazy(() => import("./pages/ProcessingPage"));
const AuditLogPage = lazy(() => import("./pages/AuditLogPage"));
const InboxPage = lazy(() => import("./pages/InboxPage"));
const ReviewPage = lazy(() => import("./pages/ReviewPage"));
const UsersPage = lazy(() => import("./pages/UsersPage"));
const LoginPage = lazy(() => import("./pages/LoginPage"));
const MfaSetupPage = lazy(() => import("./pages/MfaSetupPage"));
const PasswordResetPage = lazy(() => import("./pages/PasswordResetPage"));

// Minimal error element for the data router's errorElement. The full
// ErrorBoundary requires children, which the router's errorElement slot
// doesn't provide -- this is the boundary that catches uncaught render
// errors from the matched route element and from loader calls.
function RouterErrorElement() {
  return (
    <div className="p-6 m-4 rounded-lg border border-red-800 bg-neutral-900 text-neutral-200 max-w-xl">
      <h2 className="text-lg font-semibold text-red-400 mb-2">Something went wrong</h2>
      <p className="text-sm text-neutral-400 mb-4">An unexpected error occurred loading this page.</p>
      <button
        type="button"
        onClick={() => window.location.reload()}
        className="rounded border border-neutral-700 bg-neutral-800 px-3.5 py-1.5 text-xs font-medium text-neutral-300 hover:bg-neutral-700"
      >
        Reload Page
      </button>
    </div>
  );
}

const loadingFallback = <div className="p-6 text-neutral-400">Loading…</div>;

// routeConfig is exported (separately from the createBrowserRouter call
// below) so router.test.tsx can assert on route placement and mount the
// real tree in a memory router.
//
// /login and /password-reset are top-level routes OUTSIDE the Layout
// shell: a signed-out visitor sees a standalone card, with no sidebar,
// /me probe or SSE stream. Every other route is a Layout child, and
// Layout redirects a signed-out visitor to /login in local/both auth mode
// (see Layout's doc comment). /account and /mfa/setup stay inside the
// shell -- they are for a signed-in user managing their own second
// factor and tokens.
export interface RouteHandle {
  fullWidth?: boolean;
}

export const routeConfig: RouteObject[] = [
  {
    path: "/login",
    element: <Suspense fallback={loadingFallback}><LoginPage /></Suspense>,
    errorElement: <RouterErrorElement />,
  },
  {
    path: "/password-reset",
    element: <Suspense fallback={loadingFallback}><PasswordResetPage /></Suspense>,
    errorElement: <RouterErrorElement />,
  },
  {
    path: "/",
    element: <Layout />,
    errorElement: <RouterErrorElement />,
    children: [
      { index: true, element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading assets…</div>}><AssetListPage /></Suspense>, handle: { fullWidth: true } satisfies RouteHandle },
      { path: "assets", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading assets…</div>}><AssetListPage /></Suspense>, handle: { fullWidth: true } satisfies RouteHandle },
      { path: "publish-preview", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading files…</div>}><PublishPreviewPage /></Suspense> },
      { path: "assets/:id", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading asset…</div>}><AssetDetailPage /></Suspense> },
      { path: "audit", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading audit queue…</div>}><AuditQueuePage /></Suspense> },
      { path: "inbox", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading inbox…</div>}><InboxPage /></Suspense> },
      { path: "review", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading review list…</div>}><ReviewPage /></Suspense> },
      { path: "collections", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading collections…</div>}><CollectionsPage /></Suspense> },
      { path: "people", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading people…</div>}><PeoplePage /></Suspense> },
      { path: "people/same", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading pairs…</div>}><SamePersonPage /></Suspense> },
      { path: "people/:id", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading person…</div>}><PersonPage /></Suspense> },
      { path: "map", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading map…</div>}><MapPage /></Suspense>, handle: { fullWidth: true } satisfies RouteHandle },
      { path: "ingest", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading ingest…</div>}><IngestPage /></Suspense> },
      { path: "jobs", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading jobs…</div>}><IngestJobsPage /></Suspense> },
      { path: "processing", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading processing status…</div>}><ProcessingPage /></Suspense> },
      { path: "storage-health", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading storage health…</div>}><StorageHealthPage /></Suspense> },
      settingsRoute,
      { path: "companion", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading pairings…</div>}><CompanionPairingsPage /></Suspense> },
      { path: "audit-log", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading audit log…</div>}><AuditLogPage /></Suspense> },
      { path: "users", element: <Suspense fallback={<div className="p-6 text-neutral-400">Loading users…</div>}><UsersPage /></Suspense> },
      // The data router's own route-level lazy loading: no module-level
      // React.lazy component, and the route renders once the chunk is in.
      { path: "account", lazy: () => import("./pages/AccountPage").then((m) => ({ Component: m.default })) },
      { path: "mfa/setup", element: <Suspense fallback={loadingFallback}><MfaSetupPage /></Suspense> },
      { path: "*", element: <NotFoundPage /> },
    ],
  },
];

// Data router (createBrowserRouter + RouterProvider) is required for
// useBlocker in useDirtyFormGuard -- the declarative <BrowserRouter> only
// exposes the context useBlocker needs in dev/test, and throws in
// production builds. Errors there crash /settings on mount.
export const router = createBrowserRouter(routeConfig);
