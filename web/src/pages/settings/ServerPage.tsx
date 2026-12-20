import { RestartServerCard } from "../../components/RestartServerButton";
import { SettingsGroups, SettingsLoadState } from "../../components/settings/SettingsGroups";
import { SettingsPageTitle } from "../../components/settings/SettingsPageParts";
import { useSettingsEditor } from "../../components/settings/useSettingsEditor";
import { useConfig } from "../../hooks/queries";

// Inlined by Vite's `define` at build time (see vite.config.ts) and typed via
// vite-env.d.ts. The empty-string fallback covers vitest's default env, where
// `define` does not substitute the global.
const clientBuildId: string = typeof __BRANCHDAM_BUILD__ === "string" ? __BRANCHDAM_BUILD__ : "";

// resolveBuildId() appends `-dirty` whenever the working tree has any
// uncommitted change, and Vite applies `define` in dev as well as build -- so
// under `make dev-web` / `make dev-all` the client value carries `-dirty` even
// on a healthy setup, while the server's BUILD_ID only gets `-dirty` after a
// real `npm run build`. Strip the suffix before comparing so the mismatch hint
// does not fire on a dirty dev tree.
const normalizeBuildId = (id: string): string => id.replace(/-dirty$/, "");

export default function ServerPage() {
  const { data: config, isLoading: configLoading } = useConfig();
  const editor = useSettingsEditor();
  return (
    <>
      <SettingsPageTitle>Server</SettingsPageTitle>
      <div data-testid="server-info" className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4">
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
      <SettingsGroups editor={editor} page="server" />
      <SettingsLoadState editor={editor} />
      <RestartServerCard />
    </>
  );
}
