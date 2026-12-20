import { useMemo } from "react";
import { Navigate, Outlet, useLocation } from "react-router";
import { DirtyFormContext, useDirtyFormProvider, useDirtyGuard } from "../hooks/useDirtyFormGuard";
import { SettingsLayout } from "../components/settings/SettingsLayout";
import { CATEGORIES, PERSONAL_PAGE_ID } from "../components/settings/settingsPages";
import { useMe, useSettings } from "../hooks/queries";
import Dialog from "../components/Dialog";

// SettingsPage is the layout route of /settings/*: the grouped sidebar, the
// banners every admin page shows, the unsaved-changes guard and an <Outlet />
// for the page itself. Each page fetches the settings it needs; only this
// shell reads them for the banners, and only for an admin.
export default function SettingsPage() {
  const { data: me, isLoading: meLoading } = useMe();
  const isAdmin = me?.isAdmin === true;
  const { data: settings } = useSettings({ enabled: isAdmin });
  const { pathname } = useLocation();
  const { dirtyCount, register } = useDirtyFormProvider();
  const blocker = useDirtyGuard(dirtyCount);
  const dirtyContextValue = useMemo(() => ({ dirtyCount, register }), [dirtyCount, register]);

  // Until /me answers there is no telling which pages to offer.
  const categories = meLoading ? [] : isAdmin ? CATEGORIES : CATEGORIES.filter((c) => c.id === PERSONAL_PAGE_ID);
  const slug = pathname.replace(/\/+$/, "").split("/")[2] ?? "";
  // A non-admin who lands on an admin page (an old link, a typed URL) goes to
  // the one page they can use, before any of that page's settings are fetched.
  const adminOnlyPage = CATEGORIES.some((c) => c.id === slug && c.id !== PERSONAL_PAGE_ID);
  if (!meLoading && !isAdmin && adminOnlyPage) {
    return <Navigate to={`/settings/${PERSONAL_PAGE_ID}`} replace />;
  }

  return (
    <DirtyFormContext.Provider value={dirtyContextValue}>
      <div className="p-6">
        <h1 className="mb-6 text-xl font-semibold text-neutral-100">Settings</h1>

        {isAdmin && settings && (settings.pendingRestart?.length ?? 0) > 0 && (
          <div className="mb-6 rounded-lg border border-amber-800/60 bg-amber-950/30 p-4 text-sm text-amber-300">
            <span className="font-semibold">Restart required</span> to apply: {settings.pendingRestart.join(", ")}
          </div>
        )}

        {isAdmin && settings && !settings.secretsAvailable && (
          <div className="mb-6 rounded-lg border border-red-800/60 bg-red-950/30 p-4 text-sm text-red-300">
            Secret storage is unavailable (<span className="font-mono">BRANCHDAM_SECRET_KEY</span> is not set) -- secret
            fields cannot be changed until it is configured.
          </div>
        )}

        <SettingsLayout categories={categories} fields={isAdmin ? settings?.fields : undefined}>{meLoading ? null : <Outlet />}</SettingsLayout>
      </div>
      {blocker.state === "blocked" && (
        <Dialog
          title="Unsaved Changes"
          onClose={() => blocker.reset()}
          overlayClassName="z-50 bg-black/60"
          panelClassName="w-full max-w-sm rounded-lg border border-neutral-800 bg-neutral-900 p-6 shadow-xl"
          titleClassName="text-lg font-semibold text-neutral-100 mb-2"
        >
          <p className="text-sm text-neutral-400 mb-4">
            You have unsaved settings changes. Leave without saving?
          </p>
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => blocker.reset()}
              className="rounded bg-neutral-800 px-4 py-2 text-sm text-neutral-300 hover:bg-neutral-700"
            >
              Stay
            </button>
            <button
              type="button"
              onClick={() => blocker.proceed()}
              className="rounded bg-red-700 px-4 py-2 text-sm text-white hover:bg-red-600"
            >
              Leave
            </button>
          </div>
        </Dialog>
      )}
    </DirtyFormContext.Provider>
  );
}
