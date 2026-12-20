import { Fragment, useMemo } from "react";
import { Link } from "react-router";
import { ApiError } from "../api/client";
import type { SettingsField } from "../api/types";
import { DirtyFormContext, useDirtyFormProvider, useDirtyGuard } from "../hooks/useDirtyFormGuard";
import { CameraNamesSettings } from "../components/settings/CameraNamesSettings";
import { RestartServerCard } from "../components/RestartServerButton";
import { SettingsLayout } from "../components/settings/SettingsLayout";
import type { SettingsCategory } from "../components/settings/SettingsLayout";
import { AppearanceSettings } from "../components/settings/AppearanceSettings";
import { MapSettings } from "../components/settings/MapSettings";
import { PlacesSettings } from "../components/settings/PlacesSettings";
import { TagRulesSettings } from "../components/settings/TagRulesSettings";
import FaceStatusCard from "../components/settings/FaceStatusCard";
import SmartSearchStatusCard from "../components/settings/SmartSearchStatusCard";
import TranscribeStatusCard from "../components/settings/TranscribeStatusCard";
import LLMStatusCard from "../components/settings/LLMStatusCard";
import OcrStatusCard from "../components/settings/OcrStatusCard";
import ThumbnailStatusCard from "../components/settings/ThumbnailStatusCard";
import ThumbnailLutsCard from "../components/settings/ThumbnailLutsCard";
import RepathCard from "../components/settings/RepathCard";
import UploadRefileCard from "../components/settings/UploadRefileCard";
import { SettingsFieldEditor } from "../components/settings/SettingsFieldEditor";
import type { SaveCallbacks } from "../components/settings/SettingsFieldEditor";
import { SettingsGroupCard } from "../components/settings/SettingsGroupCard";
import { PathRewritesEditor } from "../components/settings/PathRewritesEditor";
import { CameraClockOffsetsEditor } from "../components/settings/CameraClockOffsetsEditor";
import { CameraTimezonesEditor } from "../components/settings/CameraTimezonesEditor";
import { CaptureTimezoneBackfillCard } from "../components/settings/CaptureTimezoneBackfillCard";
import { ThumbnailRetryCard } from "../components/settings/ThumbnailRetryCard";
import { useConfig, usePutSettings, useSettings } from "../hooks/queries";
import Dialog from "../components/Dialog";
import AssistantTagRevert from "../components/AssistantTagRevert";

// eslint-disable-next-line react-refresh/only-export-components
export const CATEGORIES: SettingsCategory[] = [
  { id: "server", label: "Server & Storage" },
  { id: "workers", label: "Workers & Indexing" },
  { id: "integrations", label: "Integrations" },
  { id: "security", label: "Security & Access" },
  { id: "places", label: "Places" },
  { id: "tag-rules", label: "Tag rules" },
  { id: "maintenance", label: "Maintenance" },
  { id: "appearance", label: "Appearance" },
];

// Maps each settings group name to its parent category id.
// eslint-disable-next-line react-refresh/only-export-components
export const GROUP_TO_CATEGORY: Record<string, string> = {
  Server: "server",
  HTTP: "server",
  "Hashing & indexing": "workers",
  Thumbnails: "workers",
  "Cameras & time": "workers",
  "Metadata & lineage": "workers",
  Immich: "integrations",
  "Path Resolution": "integrations",
  Agent: "security",
  Authorization: "security",
  Pruning: "maintenance",
  "Trash & Retention": "maintenance",
  Naming: "maintenance",
  Map: "appearance",
  "Asset list": "appearance",
  Faces: "integrations",
  "Smart search": "integrations",
  Transcription: "integrations",
  LLM: "integrations",
  OCR: "integrations",
};

export default function SettingsPage() {
  const { data: config, isLoading: configLoading } = useConfig();
  const { data: settings, isLoading: settingsLoading, error: settingsError } = useSettings();
  const putSettings = usePutSettings();
  const { dirtyCount, register } = useDirtyFormProvider();
  const blocker = useDirtyGuard(dirtyCount);
  const dirtyContextValue = useMemo(() => ({ dirtyCount, register }), [dirtyCount, register]);
  // __BRANCHDAM_BUILD__ is inlined by Vite's `define` at build time
  // (see vite.config.ts) and typed via vite-env.d.ts. Always present
  // at runtime in the SPA; the empty-string fallback covers vitest's
  // default env, where Vite's define doesn't substitute the global.
  const clientBuildId: string =
    typeof __BRANCHDAM_BUILD__ === "string" ? __BRANCHDAM_BUILD__ : "";

  // resolveBuildId() appends `-dirty` whenever the working tree has
  // any uncommitted change, and Vite applies `define` in dev as well
  // as build -- so under `make dev-web` / `make dev-all` the client
  // value carries `-dirty` even on a perfectly healthy setup, while
  // the server's BUILD_ID only gets `-dirty` after a real `npm run
  // build`. Strip the suffix before comparing so the mismatch hint
  // doesn't fire on a dirty dev tree.
  const normalizeBuildId = (id: string): string => id.replace(/-dirty$/, "");

  const pathRewritesField = useMemo(() => {
    return settings?.fields.find((f) => f.key === "pathRewrites");
  }, [settings]);

  const cameraClockOffsetsField = useMemo(() => {
    return settings?.fields.find((f) => f.key === "cameraClockOffsets");
  }, [settings]);

  const cameraNamesField = useMemo(() => {
    return settings?.fields.find((f) => f.key === "cameraNames");
  }, [settings]);

  const cameraTimezonesField = useMemo(() => {
    return settings?.fields.find((f) => f.key === "cameraTimezones");
  }, [settings]);

  const grouped = useMemo(() => {
    if (!settings) return [] as Array<[string, SettingsField[]]>;
    const byGroup = new Map<string, SettingsField[]>();
    for (const f of settings.fields) {
      if (f.key === "pathRewrites") continue; // Rendered in dedicated PathRewritesEditor
      if (f.key === "cameraClockOffsets") continue; // Rendered in dedicated CameraClockOffsetsEditor
      if (f.key === "cameraTimezones") continue; // Rendered in dedicated CameraTimezonesEditor
      if (f.key === "cameraNames") continue; // Rendered in dedicated CameraNamesSettings
      const list = byGroup.get(f.group) ?? [];
      list.push(f);
      byGroup.set(f.group, list);
    }
    return Array.from(byGroup.entries());
  }, [settings]);

  // Each field reports its own outcome inline (SaveCallbacks); there is
  // no page-level error banner to scroll back up to.
  const handleSave = (key: string, value: unknown, cb: SaveCallbacks) => {
    putSettings.mutate(
      { set: { [key]: value } },
      {
        onSuccess: () => cb.onSuccess(),
        onError: (err: unknown) => cb.onError((err as { message?: string }).message || `Failed to save ${key}`),
      }
    );
  };

  const handleRevert = (key: string, cb: SaveCallbacks) => {
    putSettings.mutate(
      { unset: [key] },
      {
        onSuccess: () => cb.onSuccess(),
        onError: (err: unknown) => cb.onError((err as { message?: string }).message || `Failed to revert ${key}`),
      }
    );
  };

  // Group the grouped fields by category for rendering.
  const categoryGroups = useMemo(() => {
    const byCategory = new Map<string, Array<[string, SettingsField[]]>>();
    for (const cat of CATEGORIES) {
      byCategory.set(cat.id, []);
    }
    for (const [group, fields] of grouped) {
      if (!GROUP_TO_CATEGORY[group]) {
        console.warn(`[SettingsPage] Unrecognized settings group "${group}", defaulting to "server" category`);
      }
      const catId = GROUP_TO_CATEGORY[group] || "server";
      const targetCatId = byCategory.has(catId) ? catId : "server";
      byCategory.get(targetCatId)!.push([group, fields]);
    }
    return byCategory;
  }, [grouped]);

  return (
    <DirtyFormContext.Provider value={dirtyContextValue}>
    <div className="p-6">
      <h1 className="mb-6 text-xl font-semibold text-neutral-100">System Settings</h1>
      <AssistantTagRevert />

      {settings && (settings.pendingRestart?.length ?? 0) > 0 && (
        <div className="mb-6 rounded-lg border border-amber-800/60 bg-amber-950/30 p-4 text-sm text-amber-300">
          <span className="font-semibold">Restart required</span> to apply: {settings.pendingRestart.join(", ")}
        </div>
      )}

      {settings && !settings.secretsAvailable && (
        <div className="mb-6 rounded-lg border border-red-800/60 bg-red-950/30 p-4 text-sm text-red-300">
          Secret storage is unavailable (<span className="font-mono">BRANCHDAM_SECRET_KEY</span> is not set) -- secret
          fields cannot be changed until it is configured.
        </div>
      )}

      <SettingsLayout categories={CATEGORIES}>
        {/* Server & Storage */}
        <section id="server" data-settings-section="server" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Server & Storage</h2>
          <div className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mb-4">
            <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">Server Info</h3>
            <p className="text-sm text-neutral-200">
              Version: <span className="font-mono text-emerald-400">{configLoading ? "Loading…" : config?.version || "unknown"}</span>
            </p>
            <p className="text-sm text-neutral-200">
              UI build:{" "}
              <span
                className="font-mono text-emerald-400"
                data-testid="spa-build-id"
                title="Inlined into this SPA bundle at build time; if it does not match the UI build reported by the server, you are looking at a stale browser cache or an old embedded SPA."
              >
                {clientBuildId || "unknown"}
              </span>
              {config &&
                config.spaBuildId &&
                normalizeBuildId(config.spaBuildId) !== normalizeBuildId(clientBuildId) && (
                  <span
                    className="ml-3 text-amber-400"
                    data-testid="spa-build-mismatch"
                    title="The running binary's embedded SPA is older than the SPA this browser is currently executing. Pull a new image / re-run `make build-embed` and hard-refresh."
                  >
                    (server embeds {config.spaBuildId})
                  </span>
                )}
            </p>
          </div>
          {categoryGroups.get("server")?.map(([group, fields]) => (
            <SettingsGroupCard
              key={group}
              title={group}
              fields={fields}
              saving={putSettings.isPending}
              secretsAvailable={settings?.secretsAvailable ?? true}
              onSave={handleSave}
              onRevert={handleRevert}
            />
          ))}
        </section>

        {/* Workers & Indexing */}
        <section id="workers" data-settings-section="workers" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Workers & Indexing</h2>
          {categoryGroups.get("workers")?.map(([group, fields]) => (
            <SettingsGroupCard
              key={group}
              title={group}
              fields={fields}
              saving={putSettings.isPending}
              secretsAvailable={settings?.secretsAvailable ?? true}
              onSave={handleSave}
              onRevert={handleRevert}
            >
              {group === "Thumbnails" && (
                <>
                  <ThumbnailStatusCard />
                  <ThumbnailLutsCard />
                </>
              )}
            </SettingsGroupCard>
          ))}
          <CameraClockOffsetsEditor
            field={cameraClockOffsetsField}
            saving={putSettings.isPending}
            loading={settingsLoading}
            loadFailed={Boolean(settingsError)}
            onSave={handleSave}
            onRevert={handleRevert}
          />
          <CameraNamesSettings
            field={cameraNamesField}
            saving={putSettings.isPending}
            loadFailed={Boolean(settingsError)}
            onSave={handleSave}
          />
          <CameraTimezonesEditor
            field={cameraTimezonesField}
            saving={putSettings.isPending}
            loading={settingsLoading}
            loadFailed={Boolean(settingsError)}
            onSave={handleSave}
            onRevert={handleRevert}
          />
          <CaptureTimezoneBackfillCard />
        </section>

        {/* Integrations */}
        <section id="integrations" data-settings-section="integrations" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Integrations</h2>
          <div className="rounded-lg border border-neutral-800 bg-neutral-900/50 p-4 mb-4">
            <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">Companion Pairing</h3>
            <p className="mb-3 text-sm text-neutral-200">
              Manage paired mobile devices (Android, iOS), rotate keys, and revoke lost devices.
            </p>
            <Link
              to="/companion"
              className="inline-block rounded bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500"
            >
              Open Companion Pairing
            </Link>
          </div>
          {categoryGroups.get("integrations")?.map(([group, fields]) => (
            <Fragment key={group}>
            <SettingsGroupCard
              title={group}
              fields={fields}
              saving={putSettings.isPending}
              secretsAvailable={settings?.secretsAvailable ?? true}
              onSave={handleSave}
              onRevert={handleRevert}
            />
            {group === "Faces" && <FaceStatusCard />}
            {group === "Smart search" && <SmartSearchStatusCard />}
            {group === "Transcription" && <TranscribeStatusCard />}
            {group === "LLM" && <LLMStatusCard />}
            {group === "OCR" && <OcrStatusCard />}
            </Fragment>
          ))}
          <PathRewritesEditor
            field={pathRewritesField}
            saving={putSettings.isPending}
            loading={settingsLoading}
            loadFailed={Boolean(settingsError)}
            onSave={handleSave}
            onRevert={handleRevert}
          />
        </section>

        {/* Security & Access */}
        <section id="security" data-settings-section="security" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Security & Access</h2>
          {categoryGroups.get("security")?.map(([group, fields]) => (
            <SettingsGroupCard
              key={group}
              title={group}
              fields={fields}
              saving={putSettings.isPending}
              secretsAvailable={settings?.secretsAvailable ?? true}
              onSave={handleSave}
              onRevert={handleRevert}
            />
          ))}
        </section>

        {/* Places */}
        <section id="places" data-settings-section="places" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Places</h2>
          <PlacesSettings />
        </section>

        {/* Tag rules */}
        <section id="tag-rules" data-settings-section="tag-rules" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Tag rules</h2>
          <TagRulesSettings />
        </section>

        {/* Maintenance */}
        <section id="maintenance" data-settings-section="maintenance" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Maintenance</h2>
          {categoryGroups.get("maintenance")?.map(([group, fields]) => (
            <SettingsGroupCard
              key={group}
              title={group}
              fields={fields}
              saving={putSettings.isPending}
              secretsAvailable={settings?.secretsAvailable ?? true}
              onSave={handleSave}
              onRevert={handleRevert}
            />
          ))}
          <RepathCard />
          <UploadRefileCard />
          <ThumbnailRetryCard />
          <RestartServerCard />
        </section>

        {/* Appearance */}
        <section id="appearance" data-settings-section="appearance" className="mb-8 scroll-mt-6">
          <h2 className="mb-4 text-lg font-semibold text-neutral-200">Appearance</h2>
          <AppearanceSettings />
          {categoryGroups.get("appearance")?.map(([group, fields]) => (
            <SettingsGroupCard
              key={group}
              title={group}
              fields={fields}
              saving={putSettings.isPending}
              secretsAvailable={settings?.secretsAvailable ?? true}
              onSave={handleSave}
              onRevert={handleRevert}
              className="mt-4"
              body={
                group === "Map" && settings ? (
                  <MapSettings
                    fields={fields}
                    saving={putSettings.isPending}
                    onSave={(set, cb) =>
                      putSettings.mutate(
                        { set },
                        {
                          onSuccess: () => cb.onSuccess(),
                          onError: (err: unknown) =>
                            cb.onError((err as { message?: string }).message || "Failed to save map settings"),
                        }
                      )
                    }
                    renderField={(f) => (
                      <SettingsFieldEditor
                        key={f.key}
                        field={f}
                        saving={putSettings.isPending}
                        secretsAvailable={settings?.secretsAvailable ?? true}
                        onSave={handleSave}
                        onRevert={handleRevert}
                      />
                    )}
                  />
                ) : undefined
              }
            />
          ))}
        </section>

        {/* Loading / error states */}
        {settingsLoading && (
          <p className="text-sm text-neutral-400">Loading settings…</p>
        )}
        {settingsError && (
          <p className="text-sm text-red-400">
            {settingsError instanceof ApiError && settingsError.status === 403
              ? "Admin access is required to view settings."
              : "Failed to load settings."}
          </p>
        )}
      </SettingsLayout>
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
