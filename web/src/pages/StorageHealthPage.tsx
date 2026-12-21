import { useContext, useEffect, useId, useMemo, useState } from "react";
import { Link } from "react-router";
import { useDeleteAgentTelemetry, usePruneCache, usePutStorageLocation, useStorageHealth, useStorageLocationStats } from "../hooks/queries";
import type {
  AgentScratchHealth,
  PhoneHealth,
  PruneCandidate,
  StorageLocationHealth,
  StorageLocationKindStats,
  StorageLocationMediaKind,
  StorageLocationSafeField,
  StorageLocationStats,
  UnreportedPairing,
} from "../api/types";
import { FieldRow } from "../components/form/FieldRow";
import { NumberField } from "../components/form/NumberField";
import { SelectField, type SelectOption } from "../components/form/SelectField";
import { TextField } from "../components/form/TextField";
import { ToggleField } from "../components/form/ToggleField";
import { RestartToApplyButton } from "../components/RestartServerButton";
import { DirtyFormContext, useDirtyFormProvider, useDirtyGuard } from "../hooks/useDirtyFormGuard";
import { formatBytes } from "../lib/formatBytes";
import Dialog from "../components/Dialog";
import ConfirmDialog from "../components/ConfirmDialog";

function formatRelativeTime(unixSecs: number): string {
  if (unixSecs <= 0) return "never";
  const deltaSecs = Math.max(0, Math.floor(Date.now() / 1000) - unixSecs);
  if (deltaSecs < 60) return `${deltaSecs}s ago`;
  const deltaMins = Math.floor(deltaSecs / 60);
  if (deltaMins < 60) return `${deltaMins}m ago`;
  const deltaHours = Math.floor(deltaMins / 60);
  if (deltaHours < 24) return `${deltaHours}h ago`;
  const deltaDays = Math.floor(deltaHours / 24);
  return `${deltaDays}d ago`;
}

function formatDuration(durationMs: number): string {
  if (durationMs <= 0) return "0ms";
  if (durationMs < 1000) return `${durationMs}ms`;
  return `${(durationMs / 1000).toFixed(1)}s`;
}

// A cache location can have thousands of prune candidates; the preview
// lists this many and says how many more there are.
const PRUNE_PREVIEW_LIMIT = 200;

// PruneControl is a two-step flow: "Purge Cache" runs a dry-run plan and
// lists the candidate files (path and size) with a total; a second,
// explicit click ("Confirm Purge") re-posts with execute:true, narrowed via
// nodeIds to exactly the plan that was shown -- so a candidate that became
// eligible between the preview and the click is never purged without the
// operator having seen it counted. Mirrors the repo's existing feedback
// pattern (IngestPage/AuditQueuePage) -- isPending disables the button and
// swaps its label, errors render as inline text -- no toast library exists
// in this codebase, so this deliberately doesn't add one. The list renders
// at most PRUNE_PREVIEW_LIMIT rows and says below the scroll box how many
// more there are; the count and total above it, and the Confirm Purge
// label, always cover the whole plan.
function PruneControl({ locationId }: { locationId: number }) {
  const [plan, setPlan] = useState<PruneCandidate[] | null>(null);
  const [result, setResult] = useState<PruneCandidate[] | null>(null);
  const pruneCache = usePruneCache();

  const runPlan = () => {
    setResult(null);
    pruneCache.mutate(
      { storageLocationId: locationId },
      { onSuccess: (res) => setPlan(res.candidates) },
    );
  };

  const runExecute = () => {
    if (!plan || plan.length === 0) return;
    pruneCache.mutate(
      { storageLocationId: locationId, nodeIds: plan.map((c) => c.nodeId), execute: true },
      {
        onSuccess: (res) => {
          setPlan(null);
          setResult(res.candidates);
        },
      },
    );
  };

  const cancel = () => setPlan(null);

  if (result) {
    const purged = result.filter((c) => c.purged).length;
    const failed = result.length - purged;
    return (
      <div className="rounded bg-neutral-800/50 p-3 text-xs text-neutral-300 border border-neutral-700">
        <p>
          Purged {purged} file{purged === 1 ? "" : "s"}
          {failed > 0 ? `, ${failed} failed` : ""}.
        </p>
        {failed > 0 && (
          <ul className="mt-1 space-y-0.5 text-red-400">
            {result
              .filter((c) => !c.purged)
              .map((c) => (
                <li key={c.nodeId} className="font-mono break-all">
                  {c.filePath}: {c.error}
                </li>
              ))}
          </ul>
        )}
        <button
          type="button"
          onClick={() => setResult(null)}
          className="mt-2 rounded bg-neutral-700 px-2 py-1 text-xs text-neutral-200 hover:bg-neutral-600"
        >
          Dismiss
        </button>
      </div>
    );
  }

  if (plan) {
    const totalBytes = plan.reduce((sum, c) => sum + c.sizeBytes, 0);
    return (
      <div className="rounded bg-neutral-800/50 p-3 text-xs text-neutral-300 border border-neutral-700 space-y-2">
        <p>
          {plan.length === 0
            ? "No files are eligible for pruning right now."
            : `${plan.length} file${plan.length === 1 ? "" : "s"} eligible (${formatBytes(totalBytes)}).`}
        </p>
        {plan.length > 0 && (
          <ul
            aria-label="Files to be purged"
            className="max-h-48 overflow-y-auto rounded border border-neutral-700 bg-neutral-900/60 divide-y divide-neutral-800"
          >
            {plan.slice(0, PRUNE_PREVIEW_LIMIT).map((c) => (
              <li key={c.nodeId} className="flex items-baseline justify-between gap-3 px-2 py-1">
                <span className="font-mono break-all text-neutral-200">{c.filePath}</span>
                <span className="shrink-0 text-neutral-400">{formatBytes(c.sizeBytes)}</span>
              </li>
            ))}
          </ul>
        )}
        {plan.length > PRUNE_PREVIEW_LIMIT && (
          <p className="text-neutral-400">
            Showing the first {PRUNE_PREVIEW_LIMIT}; …and {plan.length - PRUNE_PREVIEW_LIMIT} more.
          </p>
        )}
        {pruneCache.isError && (
          <p className="text-red-400">Purge failed: {String(pruneCache.error)}</p>
        )}
        <div className="flex gap-2">
          {plan.length > 0 && (
            <button
              type="button"
              onClick={runExecute}
              disabled={pruneCache.isPending}
              className="rounded bg-red-900 px-2 py-1 text-xs text-red-200 hover:bg-red-800 disabled:opacity-50"
            >
              {pruneCache.isPending
                ? "Purging…"
                : `Confirm Purge (${plan.length} file${plan.length === 1 ? "" : "s"})`}
            </button>
          )}
          <button
            type="button"
            onClick={cancel}
            className="rounded bg-neutral-700 px-2 py-1 text-xs text-neutral-200 hover:bg-neutral-600"
          >
            Cancel
          </button>
        </div>
      </div>
    );
  }

  return (
    <div>
      {pruneCache.isError && (
        <p className="mb-1 text-xs text-red-400">Plan failed: {String(pruneCache.error)}</p>
      )}
      <button
        type="button"
        onClick={runPlan}
        disabled={pruneCache.isPending}
        className="rounded bg-neutral-800 px-2 py-1 text-xs text-neutral-300 border border-neutral-700 hover:bg-neutral-700 disabled:opacity-50"
      >
        {pruneCache.isPending ? "Checking…" : "Purge Cache"}
      </button>
    </div>
  );
}

// StorageLocationDraft holds the non-enabled safe fields as one unit --
// unlike SettingsFieldEditor (one field, one Save), this form batches an
// edit across several fields into a single PUT, so "dirty" and the
// baseline-resync check operate on the whole object rather than per-field.
interface StorageLocationDraft {
  name: string;
  watch: boolean;
  sweep: boolean;
  sweepIntervalSecs: number;
  cacheTtlHours: number;
  writeSidecars: SidecarMode;
}

type SidecarMode = "off" | "create" | "merge";

const SIDECAR_MODE_OPTIONS: SelectOption[] = [
  { value: "off", label: "off" },
  { value: "create", label: "create" },
  { value: "merge", label: "merge" },
];

// One line per mode, rendered under the select so the choice is explained
// without opening it. Kept in sync with docs/operations.md's write-back
// section.
const SIDECAR_MODE_DOC =
  "off — never write a sidecar · create — write one where none exists and keep branchDAM's own fresh · merge — also update the branchDAM-owned fields of a sidecar another tool wrote.";

// Plain-words help for the watch and sweep rows. Kept in sync with
// docs/configuration.md's storage location table.
const WATCH_DOC =
  "Picks up new and changed files within seconds, as they happen. Use it for local disks; it misses changes on network shares (SMB/NFS).";
const SWEEP_DOC =
  "Checks the whole location for changes every sweep interval. Use it for network shares, where watching doesn't work. Turn on one of the two, not both.";
const SWEEP_INTERVAL_DOC = "How often a periodic sweep runs. 0 uses the default of 600 (10 minutes).";
const NEVER_SCANNED_REASON =
  "Not used on the archive: it is never watched or swept. Run a scan to pick up changes.";

function draftFromLoc(loc: StorageLocationHealth): StorageLocationDraft {
  return {
    name: loc.name,
    watch: loc.watch,
    sweep: loc.sweep,
    sweepIntervalSecs: loc.sweepIntervalSecs,
    cacheTtlHours: loc.cacheTtlHours,
    writeSidecars: loc.writeSidecars ?? "off",
  };
}

function isOverridden(loc: StorageLocationHealth, field: StorageLocationSafeField): boolean {
  return loc.overriddenFields.includes(field);
}

// StorageLocationEditForm edits the safe fields inline on LocationGaugeCard
// (enable/disable is its own immediate action, see below). useStorageHealth
// polls every 10s and useEventStream invalidates it on every SSE nudge, so
// the draft must survive a background refetch while the form is open --
// same baseline-resync-during-render pattern as SettingsFieldEditor
// (SettingsPage.tsx), applied to the whole draft object at once via a JSON
// key rather than per field.
function StorageLocationEditForm({ loc, onClose }: { loc: StorageLocationHealth; onClose: () => void }) {
  const { register } = useContext(DirtyFormContext);
  const { markDirty, markClean } = useMemo(() => register(`storage-location-${loc.id}`), [register, loc.id]);
  const putLocation = usePutStorageLocation();
  const baseline = draftFromLoc(loc);
  const baselineKey = JSON.stringify(baseline);
  const [prevBaselineKey, setPrevBaselineKey] = useState(baselineKey);
  const [draft, setDraft] = useState<StorageLocationDraft>(baseline);
  const [dirty, setDirty] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Switching to merge edits sidecars other tools wrote, so the select
  // stages the choice behind a confirmation instead of applying on change.
  const [confirmMerge, setConfirmMerge] = useState(false);

  useEffect(() => {
    return () => {
      markClean();
    };
  }, [markClean]);

  if (baselineKey !== prevBaselineKey) {
    setPrevBaselineKey(baselineKey);
    if (!dirty) {
      setDraft(baseline);
    }
  }

  const update = <K extends keyof StorageLocationDraft>(key: K, value: StorageLocationDraft[K]) => {
    setDraft((d) => ({ ...d, [key]: value }));
    setDirty(true);
    markDirty();
    setError(null);
  };

  const nameInvalid = draft.name.trim() === "";
  // The server never watches or sweeps the archive or a virtual location.
  const watchSweepUnused = loc.tier === "TIER3_MASTER_ARCHIVE" || (loc.isVirtual ?? false);
  const watchSweepReason = watchSweepUnused ? NEVER_SCANNED_REASON : undefined;
  // A disabled interval cannot be corrected, so it must not block Save.
  const sweepSecsInvalid =
    !watchSweepUnused && (Number.isNaN(draft.sweepIntervalSecs) || draft.sweepIntervalSecs < 0);
  const cacheTtlInvalid = Number.isNaN(draft.cacheTtlHours) || draft.cacheTtlHours < 0;
  const canSave = dirty && !nameInvalid && !sweepSecsInvalid && !cacheTtlInvalid;
  const sidecarsDisabled = loc.readOnly || (loc.isVirtual ?? false);
  const sidecarsDisabledReason = loc.isVirtual
    ? "Virtual locations never write sidecars."
    : loc.readOnly
      ? "Read-only locations never write sidecars."
      : undefined;

  const handleSidecarModeChange = (mode: string) => {
    if (mode === "merge" && draft.writeSidecars !== "merge") {
      setConfirmMerge(true);
      return;
    }
    update("writeSidecars", mode as SidecarMode);
  };

  const handleSave = () => {
    const set: Partial<Record<StorageLocationSafeField, unknown>> = {};
    if (draft.name !== baseline.name) set.name = draft.name;
    if (draft.watch !== baseline.watch) set.watch = draft.watch;
    if (draft.sweep !== baseline.sweep) set.sweep = draft.sweep;
    if (draft.sweepIntervalSecs !== baseline.sweepIntervalSecs) set.sweepIntervalSecs = draft.sweepIntervalSecs;
    if (loc.prunable && draft.cacheTtlHours !== baseline.cacheTtlHours) set.cacheTtlHours = draft.cacheTtlHours;
    if (draft.writeSidecars !== baseline.writeSidecars) set.writeSidecars = draft.writeSidecars;
    if (Object.keys(set).length === 0) {
      setDirty(false);
      markClean();
      return;
    }
    setError(null);
    putLocation.mutate(
      { id: loc.id, input: { set } },
      {
        onSuccess: () => {
          setDirty(false);
          markClean();
        },
        onError: (err: unknown) => setError((err as { message?: string }).message || "Failed to save"),
      }
    );
  };

  const handleResetToConfig = () => {
    setError(null);
    putLocation.mutate(
      { id: loc.id, input: { unset: loc.overriddenFields } },
      {
        onSuccess: () => {
          setDirty(false);
          markClean();
        },
        onError: (err: unknown) => setError((err as { message?: string }).message || "Failed to reset to config"),
      }
    );
  };

  const handleToggleEnabled = () => {
    setError(null);
    putLocation.mutate(
      { id: loc.id, input: { set: { enabled: loc.disabled } } },
      {
        onError: (err: unknown) =>
          setError((err as { message?: string }).message || "Failed to change enabled state"),
      }
    );
  };

  return (
    <div className="rounded border border-neutral-700 bg-neutral-950/40 p-3">
      {error && <p className="mb-2 text-xs text-red-400">{error}</p>}

      <FieldRow label="Name" source={isOverridden(loc, "name") ? "override" : "config"} pendingRestart>
        <TextField value={draft.name} onChange={(v) => update("name", v)} />
      </FieldRow>

      <FieldRow
        label="Watch for changes"
        source={isOverridden(loc, "watch") ? "override" : "config"}
        doc={watchSweepUnused ? undefined : WATCH_DOC}
        readOnlyReason={watchSweepReason}
        pendingRestart
      >
        <ToggleField checked={draft.watch} onChange={(v) => update("watch", v)} disabled={watchSweepUnused} />
      </FieldRow>

      <FieldRow
        label="Periodic sweep"
        source={isOverridden(loc, "sweep") ? "override" : "config"}
        doc={watchSweepUnused ? undefined : SWEEP_DOC}
        readOnlyReason={watchSweepReason}
        pendingRestart
      >
        <ToggleField checked={draft.sweep} onChange={(v) => update("sweep", v)} disabled={watchSweepUnused} />
        {!watchSweepUnused && draft.watch && draft.sweep && (
          <p role="status" className="mt-1 text-xs text-amber-400">
            Watching and sweeping the same location does the work twice.
          </p>
        )}
      </FieldRow>

      <FieldRow
        label="Sweep interval (seconds)"
        source={isOverridden(loc, "sweepIntervalSecs") ? "override" : "config"}
        doc={watchSweepUnused ? undefined : SWEEP_INTERVAL_DOC}
        readOnlyReason={watchSweepReason}
        pendingRestart
      >
        <NumberField
          value={draft.sweepIntervalSecs}
          onChange={(v) => update("sweepIntervalSecs", v)}
          disabled={watchSweepUnused}
        />
      </FieldRow>

      {loc.prunable && (
        <FieldRow
          label="Cache TTL (hours)"
          source={isOverridden(loc, "cacheTtlHours") ? "override" : "config"}
          pendingRestart
        >
          <NumberField value={draft.cacheTtlHours} onChange={(v) => update("cacheTtlHours", v)} />
        </FieldRow>
      )}

      <FieldRow
        label="Sidecar write-back"
        source={isOverridden(loc, "writeSidecars") ? "override" : "config"}
        doc={SIDECAR_MODE_DOC}
        readOnlyReason={sidecarsDisabledReason}
      >
        <SelectField
          value={draft.writeSidecars}
          options={SIDECAR_MODE_OPTIONS}
          onChange={handleSidecarModeChange}
          disabled={sidecarsDisabled}
        />
      </FieldRow>

      <div className="flex flex-wrap items-center justify-between gap-2 pt-2">
        <div className="flex flex-wrap gap-2">
          <button
            type="button"
            onClick={handleSave}
            disabled={!canSave || putLocation.isPending}
            className="rounded bg-indigo-600 px-2 py-1 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {putLocation.isPending ? "Saving…" : "Save"}
          </button>
          <button
            type="button"
            onClick={onClose}
            className="rounded border border-neutral-700 px-2 py-1 text-xs text-neutral-300 hover:border-neutral-500"
          >
            Close
          </button>
          {loc.overriddenFields.length > 0 && (
            <button
              type="button"
              onClick={handleResetToConfig}
              disabled={putLocation.isPending}
              className="rounded border border-neutral-700 px-2 py-1 text-xs text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
            >
              Reset to config
            </button>
          )}
        </div>
        {/* Enable/disable is deliberately its own immediate action, not part
            of the batched Save above -- the server rejects disabling the
            last enabled location with a 422. Disabled while dirty: it fires
            its own PUT with only {enabled}, which would silently drop any
            unsaved edits to the other six fields sitting in the form. */}
        <div className="flex flex-col items-end gap-1">
          <button
            type="button"
            onClick={handleToggleEnabled}
            disabled={putLocation.isPending || dirty}
            title={dirty ? "Save or discard your other edits first" : undefined}
            className={`rounded border px-2 py-1 text-xs disabled:opacity-50 ${
              loc.disabled
                ? "border-emerald-800 text-emerald-300 hover:border-emerald-600"
                : "border-red-900 text-red-300 hover:border-red-700"
            }`}
          >
            {loc.disabled ? "Enable location" : "Disable location"}
          </button>
          <p className="max-w-[16rem] text-right text-[10px] text-neutral-500">
            {dirty
              ? "Save or discard your other edits above first."
              : "Takes effect on next restart: no watch/sweep/manual-scan-target. Reads and Tier-3 prune authorization are unaffected either way."}
          </p>
        </div>
      </div>

      {confirmMerge && (
        <ConfirmDialog
          title="Use merge mode?"
          body={
            <>
              <strong>merge</strong> also updates the branchDAM-owned fields of a sidecar another tool wrote
              (Lightroom, Resolve, darktable), keeping every other property. <strong>create</strong> never touches a
              sidecar another tool wrote.
            </>
          }
          confirmLabel="Use merge"
          pendingLabel="Saving…"
          isPending={false}
          onConfirm={() => {
            update("writeSidecars", "merge");
            setConfirmMerge(false);
          }}
          onCancel={() => setConfirmMerge(false)}
        />
      )}
    </div>
  );
}

const locationWarningClass = "rounded bg-red-950/50 text-red-300 border border-red-900/50";

const KIND_ORDER: StorageLocationMediaKind[] = [
  "photo",
  "raw",
  "video",
  "proxy",
  "audio",
  "sidecar",
  "project",
  "other",
];

const KIND_LABEL: Record<StorageLocationMediaKind, string> = {
  photo: "Photos",
  raw: "RAW photos",
  video: "Videos",
  proxy: "Video proxies",
  audio: "Audio",
  sidecar: "Sidecars",
  project: "Project files",
  other: "Other",
};

function kindLabel(kind: string): string {
  return KIND_LABEL[kind as StorageLocationMediaKind] ?? kind;
}

function orderedKinds(kinds: StorageLocationKindStats[]): StorageLocationKindStats[] {
  const rank = new Map(KIND_ORDER.map((kind, index) => [kind, index]));
  return [...kinds].sort((a, b) => (rank.get(a.kind) ?? KIND_ORDER.length) - (rank.get(b.kind) ?? KIND_ORDER.length));
}

// branchDAM's indexed size can exceed statfs used (the two are measured
// differently). The indigo segment, and the "on disk" legend figure, are
// capped at the used space that actually fits on the volume so the bar
// never paints over the empty track. freeBytes is st_bavail (it excludes
// reserved blocks) and would under-report that empty track, so the legend's
// Free is total − used. The "branchDAM Files" stat stays the uncapped index.
function capacitySplit(loc: StorageLocationHealth) {
  const indexed = Math.max(0, loc.indexedBytes ?? 0);
  const total = Math.max(0, loc.totalBytes);
  const usedOnDisk = Math.min(Math.max(0, loc.usedBytes), total);
  const branchBytes = Math.min(indexed, usedOnDisk);
  const otherBytes = Math.max(0, usedOnDisk - branchBytes);
  const freeTrack = Math.max(0, total - usedOnDisk);
  const width = (bytes: number) => (total > 0 ? (bytes / total) * 100 : 0);
  const legend = `branchDAM files on disk ${formatBytes(branchBytes)} · Other files ${formatBytes(otherBytes)} · Free ${formatBytes(freeTrack)}`;
  return { branchPct: width(branchBytes), otherPct: width(otherBytes), legend };
}

function capacityTextClass(percentUsed: number): string | undefined {
  if (percentUsed > 90) return "text-red-400";
  if (percentUsed > 75) return "text-amber-400";
  return undefined;
}

function IndexedSizeStats({ loc }: { loc: StorageLocationHealth }) {
  const trashed = loc.trashedBytes ?? 0;
  return (
    <>
      <div>
        <span className="block text-neutral-400">branchDAM Files</span>
        <span className="font-semibold text-neutral-200">{formatBytes(loc.indexedBytes ?? 0)}</span>
      </div>
      {trashed > 0 && (
        <div>
          <span className="block text-neutral-400">In Trash</span>
          <span className="font-semibold text-neutral-200">{formatBytes(trashed)}</span>
        </div>
      )}
    </>
  );
}

const detailsPanelClass =
  "w-full max-w-lg rounded-lg border border-neutral-800 bg-neutral-900 p-6 shadow-xl max-h-[90vh] overflow-y-auto";

function LocationDetailsDialog({ loc, onClose }: { loc: StorageLocationHealth; onClose: () => void }) {
  const stats = useStorageLocationStats(loc.id);

  return (
    <Dialog
      title={`${loc.name} details`}
      onClose={onClose}
      panelClassName={detailsPanelClass}
      headerAction={
        <button
          type="button"
          onClick={onClose}
          aria-label="Close details"
          className="rounded p-1 text-neutral-400 hover:bg-neutral-800 hover:text-neutral-100"
        >
          ✕
        </button>
      }
    >
      {stats.isPending ? (
        <p className="text-xs text-neutral-400">Loading library stats…</p>
      ) : stats.isError || !stats.data ? (
        <div role="alert" className="space-y-2">
          <p className="text-xs text-red-400">Couldn't load library stats.</p>
          <button
            type="button"
            onClick={() => void stats.refetch()}
            className="rounded border border-neutral-700 px-2 py-1 text-xs text-neutral-300 hover:border-neutral-500"
          >
            Retry
          </button>
        </div>
      ) : (
        <LocationStatsBody stats={stats.data} />
      )}
    </Dialog>
  );
}

function LocationStatsBody({ stats }: { stats: StorageLocationStats }) {
  const libraryId = useId();
  const largestId = useId();
  const kinds = orderedKinds(stats.kinds ?? []);
  const totalCount = kinds.reduce((sum, row) => sum + row.count, 0);
  const totalBytes = kinds.reduce((sum, row) => sum + row.bytes, 0);
  const largest = (stats.largestFiles ?? []).slice(0, 5);

  return (
    <div className="space-y-5 text-xs">
      <section aria-labelledby={libraryId}>
        <h3 id={libraryId} className="mb-2 text-sm font-semibold text-neutral-200">
          Library
        </h3>
        <div className="overflow-x-auto rounded border border-neutral-800">
          <table className="w-full text-left text-xs">
            <thead className="border-b border-neutral-800 text-neutral-500">
              <tr>
                <th scope="col" className="px-3 py-2 font-medium">Kind</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">Files</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">Size</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-neutral-800/60 text-neutral-300">
              {kinds.map((row) => (
                <tr key={row.kind}>
                  <th scope="row" className="px-3 py-2 font-normal text-neutral-200">{kindLabel(row.kind)}</th>
                  <td className="px-3 py-2 text-right tabular-nums">{row.count.toLocaleString()}</td>
                  <td className="px-3 py-2 text-right tabular-nums">{formatBytes(row.bytes)}</td>
                </tr>
              ))}
              <tr className="border-t border-neutral-700 font-semibold text-neutral-100">
                <th scope="row" className="px-3 py-2">Total</th>
                <td className="px-3 py-2 text-right tabular-nums">{totalCount.toLocaleString()}</td>
                <td className="px-3 py-2 text-right tabular-nums">{formatBytes(totalBytes)}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>

      {stats.missing.count > 0 && (
        <p className="text-neutral-300">
          Missing: {stats.missing.count.toLocaleString()} {stats.missing.count === 1 ? "file" : "files"},{" "}
          {formatBytes(stats.missing.bytes)}. Indexed but not found on disk.
        </p>
      )}
      {stats.trashed.count > 0 && (
        <p className="text-neutral-300">
          Trashed: {stats.trashed.count.toLocaleString()} {stats.trashed.count === 1 ? "file" : "files"},{" "}
          {formatBytes(stats.trashed.bytes)}.
        </p>
      )}

      <section aria-labelledby={largestId}>
        <h3 id={largestId} className="mb-2 text-sm font-semibold text-neutral-200">
          Largest files
        </h3>
        {largest.length === 0 ? (
          <p className="text-neutral-500">No indexed files.</p>
        ) : (
          <ul className="divide-y divide-neutral-800/60 rounded border border-neutral-800">
            {largest.map((file) => (
              <li key={file.nodeId} className="flex items-baseline justify-between gap-3 px-3 py-2">
                <Link to={`/assets/${file.nodeId}`} className="min-w-0 truncate text-indigo-300 hover:underline">
                  {file.fileName}
                </Link>
                <span className="shrink-0 tabular-nums text-neutral-400">{formatBytes(file.bytes)}</span>
              </li>
            ))}
          </ul>
        )}
      </section>

      <section aria-label="branchDAM data on this server">
        <h3 className="text-sm font-semibold text-neutral-200">branchDAM data on this server</h3>
        <p className="mt-0.5 text-neutral-500">Shared by all locations</p>
        <dl data-testid="location-server-data-values" className="mt-2 grid grid-cols-2 gap-2">
          <div>
            <dt className="text-neutral-400">Database</dt>
            <dd className="font-semibold text-neutral-200">{formatBytes(stats.serverData.databaseBytes)}</dd>
          </div>
          <div>
            <dt className="text-neutral-400">Thumbnails</dt>
            <dd className="font-semibold text-neutral-200">
              {formatBytes(stats.serverData.thumbnailBytes)}
              <span className="mt-0.5 block font-normal text-neutral-500">
                measured {formatRelativeTime(stats.serverData.thumbnailBytesAt)}
              </span>
            </dd>
          </div>
        </dl>
      </section>
    </div>
  );
}

function LocationGaugeCard({ loc }: { loc: StorageLocationHealth }) {
  const percentUsed = loc.totalBytes > 0 ? Math.min(100, Math.round((loc.usedBytes / loc.totalBytes) * 100)) : 0;
  const [editing, setEditing] = useState(false);
  const [detailsOpen, setDetailsOpen] = useState(false);
  const showCapacity = !loc.isVirtual && !loc.isDegraded;
  const droppedEvents = loc.watcherDroppedEvents ?? 0;
  const split = capacitySplit(loc);
  const hasTrash = (loc.trashedBytes ?? 0) > 0;
  // Disk cells are nodes, branchDAM, optional trash, used and free. Without a
  // watcher they share the outer grid with Max Concurrent Reads (5 or 6).
  // With a watcher they take their own row (4 or 5) and the outer grid stays
  // at 4: Max Concurrent Reads plus the three watcher counters.
  const diskRowClass = loc.watch
    ? hasTrash
      ? "col-span-full grid grid-cols-2 gap-2 sm:grid-cols-5"
      : "col-span-full grid grid-cols-2 gap-2 sm:grid-cols-4"
    : "contents";
  const statsGridClass =
    showCapacity && !loc.watch
      ? hasTrash
        ? "grid grid-cols-2 gap-2 border-t border-neutral-800 pt-2 text-center text-xs sm:grid-cols-6"
        : "grid grid-cols-2 gap-2 border-t border-neutral-800 pt-2 text-center text-xs sm:grid-cols-5"
      : "grid grid-cols-2 gap-2 border-t border-neutral-800 pt-2 text-center text-xs sm:grid-cols-4";

  return (
    <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-5 shadow-sm space-y-4">
      <div className="flex items-start justify-between">
        <div>
          <div className="flex items-center space-x-2">
            <h3 className="text-base font-semibold text-neutral-100">{loc.name}</h3>
            <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs font-mono text-neutral-300">{loc.tier}</span>
          </div>
          <p className="mt-1 text-xs font-mono text-neutral-400 break-all">{loc.rootPath}</p>
        </div>
        <div className="flex flex-wrap gap-1.5 justify-end">
          <button
            type="button"
            onClick={() => setDetailsOpen(true)}
            className="rounded bg-neutral-800 px-2 py-0.5 text-xs text-neutral-300 border border-neutral-700 hover:bg-neutral-700"
          >
            Details
          </button>
          <button
            type="button"
            onClick={() => setEditing((e) => !e)}
            className="rounded bg-neutral-800 px-2 py-0.5 text-xs text-neutral-300 border border-neutral-700 hover:bg-neutral-700"
          >
            {editing ? "Close" : "Edit"}
          </button>
          {/* Disabled (an override the operator set) is deliberately a
              distinct badge from Inactive (the mount failed to resolve at
              startup, self-healing) -- conflating them would make "I turned
              this off" indistinguishable from "the NAS fell off the
              network". */}
          {loc.disabled && (
            <span className="rounded bg-red-950 px-2 py-0.5 text-xs font-medium text-red-300 border border-red-800">
              DISABLED
            </span>
          )}
          {/* watch/sweep/sweepIntervalSecs/cacheTtlHours/enabled overrides
              are all restart-required (main.go's seedStorageLocations only
              runs at boot), so the merged values above the fold can
              legitimately disagree with what's actually running right now
              -- this chip is the only always-visible signal of that, since
              the per-field "Applies on restart" badges are inside the
              collapsed Edit form. It keys on the server's pendingRestart
              (changed since boot), not on overriddenFields: an override
              persists after the restart that applied it. */}
          {loc.pendingRestart && (
            <span className="rounded bg-amber-950 px-2 py-0.5 text-xs font-medium text-amber-300 border border-amber-800">
              PENDING RESTART
            </span>
          )}
          {!loc.isActive && (
            <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs font-medium text-neutral-400 border border-neutral-700">
              INACTIVE
            </span>
          )}
          {loc.isVirtual ? (
            <span className="rounded bg-sky-950 px-2 py-0.5 text-xs font-medium text-sky-300 border border-sky-800">
              VIRTUAL
            </span>
          ) : loc.isDegraded ? (
            <span className="rounded bg-red-950 px-2 py-0.5 text-xs font-medium text-red-300 border border-red-800">
              DEGRADED
            </span>
          ) : (
            <span className="rounded bg-emerald-950 px-2 py-0.5 text-xs font-medium text-emerald-300 border border-emerald-800">
              HEALTHY
            </span>
          )}
          {loc.readOnly && (
            <span className="rounded bg-amber-950 px-2 py-0.5 text-xs text-amber-300 border border-amber-800">
              READ-ONLY
            </span>
          )}
          {loc.prunable && (
            <span className="rounded bg-blue-950 px-2 py-0.5 text-xs text-blue-300 border border-blue-800">
              PRUNABLE
            </span>
          )}
        </div>
      </div>

      {editing && <StorageLocationEditForm loc={loc} onClose={() => setEditing(false)} />}

      {loc.isVirtual ? (
        <div className="rounded bg-neutral-800/40 p-3 text-xs text-neutral-300 border border-neutral-800 space-y-2">
          <p className="text-neutral-400">
            Virtual staging namespace for offline agent ingest and temporary metadata registration. No local host filesystem mount required.
          </p>
          <div className="pt-2 border-t border-neutral-800 grid grid-cols-2 gap-2 text-center text-xs">
            <div>
              <span className="block text-neutral-400">Indexed Nodes</span>
              <span className="font-semibold text-neutral-200">{loc.nodeCount.toLocaleString()}</span>
            </div>
            <IndexedSizeStats loc={loc} />
          </div>
        </div>
      ) : loc.isDegraded ? (
        <div className={`${locationWarningClass} p-3 text-xs`}>
          <p className="font-semibold">Location Access Failed</p>
          <p className="mt-0.5 font-mono text-neutral-400">{loc.degradedMessage || "Failed to query filesystem stats via statfs"}</p>
        </div>
      ) : (
        <div>
          <div className="flex justify-between text-xs text-neutral-400 mb-1.5">
            <span className={capacityTextClass(percentUsed)}>Capacity Used: {percentUsed}%</span>
            <span>
              {formatBytes(loc.usedBytes)} / {formatBytes(loc.totalBytes)}
            </span>
          </div>
          <div
            role="img"
            aria-label={split.legend}
            className="flex h-2.5 w-full overflow-hidden rounded-full bg-neutral-800"
          >
            <div className="h-full shrink-0 bg-indigo-500" style={{ width: `${split.branchPct}%` }} />
            <div className="h-full shrink-0 bg-neutral-500" style={{ width: `${split.otherPct}%` }} />
          </div>
          <p data-capacity-legend aria-hidden="true" className="mt-1.5 text-xs text-neutral-500">
            {split.legend}
          </p>
        </div>
      )}

      {(showCapacity || loc.watch) && (
        <div className={statsGridClass}>
          {showCapacity && (
            <div className={diskRowClass}>
              <div>
                <span className="block text-neutral-400">Indexed Nodes</span>
                <span className="font-semibold text-neutral-200">{loc.nodeCount.toLocaleString()}</span>
              </div>
              <IndexedSizeStats loc={loc} />
              <div>
                <span className="block text-neutral-400">Used Space</span>
                <span className="font-semibold text-neutral-200">{formatBytes(loc.usedBytes)}</span>
              </div>
              <div>
                <span className="block text-neutral-400">Free Space</span>
                <span className="font-semibold text-neutral-200">{formatBytes(loc.freeBytes)}</span>
              </div>
            </div>
          )}
          {/* The scan producer enforces this config-only cap. */}
          <div>
            <span className="block text-neutral-400">Max Concurrent Reads</span>
            <span className="font-semibold text-neutral-200">{loc.maxConcurrentReads || "Unlimited"}</span>
          </div>
          {loc.watch && (
            <>
              <div>
                <span className="block text-neutral-400">Watcher Backlog</span>
                <span className="font-semibold text-neutral-200">{(loc.watcherBacklog ?? 0).toLocaleString()}</span>
              </div>
              <div className={droppedEvents > 0 ? locationWarningClass : "text-neutral-400"}>
                <span className="block">Dropped Events</span>
                <span className="font-semibold text-neutral-200">{droppedEvents.toLocaleString()}</span>
              </div>
              <div>
                <span className="block text-neutral-400">Watcher Restarts</span>
                <span className="font-semibold text-neutral-200">{(loc.watcherRestartCount ?? 0).toLocaleString()}</span>
              </div>
            </>
          )}
        </div>
      )}

      {loc.watch && loc.watcherLastError && (
        <div className={`${locationWarningClass} p-3 text-xs`}>
          <p className="font-semibold">Last Watcher Error</p>
          <p className="mt-0.5 font-mono text-neutral-400 whitespace-pre-wrap wrap-anywhere">{loc.watcherLastError}</p>
        </div>
      )}

      {loc.prunable && (
        <div className="pt-2 border-t border-neutral-800">
          <PruneControl locationId={loc.id} />
        </div>
      )}

      {detailsOpen && <LocationDetailsDialog loc={loc} onClose={() => setDetailsOpen(false)} />}
    </div>
  );
}

function AgentScratchGaugeCard({ agent }: { agent: AgentScratchHealth }) {
  const displayName = agent.label || agent.agentId;
  const hasLocalEditDrive = !(agent.mountPath === "" && agent.totalBytes === 0);
  const percentUsed =
    agent.totalBytes > 0 ? Math.min(100, Math.round((agent.usedBytes / agent.totalBytes) * 100)) : 0;
  const deleteAgent = useDeleteAgentTelemetry();
  const [confirmDelete, setConfirmDelete] = useState(false);

  const handleDelete = () => {
    deleteAgent.mutate(agent.agentId, {
      onSuccess: () => setConfirmDelete(false),
    });
  };

  const itemCounts = Object.entries(agent.prunedItemCounts || {});

  return (
    <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-5 shadow-sm space-y-4">
      <div className="flex items-start justify-between gap-2">
        <div>
          <div className="flex items-center space-x-2 flex-wrap gap-y-1">
            <h3 className="text-base font-semibold text-neutral-100">{displayName}</h3>
            {agent.clientVersion && (
              <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs font-mono text-neutral-300">
                v{agent.clientVersion}
              </span>
            )}
            <span className="rounded bg-indigo-950/80 px-2 py-0.5 text-xs font-mono text-indigo-300 border border-indigo-800/60">
              TIER1_SCRATCH
            </span>
          </div>
          {agent.label && (
            <p className="mt-0.5 text-xs font-mono text-neutral-400 break-all">{agent.agentId}</p>
          )}
          {agent.mountPath && (
            <p className="mt-1 text-xs font-mono text-neutral-400 break-all">{agent.mountPath}</p>
          )}
        </div>
        <div className="flex flex-wrap gap-1.5 justify-end items-center">
          <button
            type="button"
            onClick={() => {
              deleteAgent.reset();
              setConfirmDelete(true);
            }}
            className="rounded bg-neutral-800 px-2 py-0.5 text-xs text-neutral-400 border border-neutral-700 hover:text-neutral-200 hover:bg-neutral-700"
            title="Remove agent from dashboard"
          >
            Dismiss
          </button>
          {confirmDelete && (
            <ConfirmDialog
              title={`Dismiss ${displayName}?`}
              body="Removes this workstation's scratch storage report from this page. Nothing on the workstation is deleted, and it isn't unpaired. If it's still running, it reappears the next time it reports."
              confirmLabel="Dismiss"
              pendingLabel="Dismissing…"
              isPending={deleteAgent.isPending}
              error={deleteAgent.isError ? deleteAgent.error : undefined}
              errorLabel="Failed to dismiss"
              onConfirm={handleDelete}
              onCancel={() => setConfirmDelete(false)}
            />
          )}
          {agent.isStale && (
            <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs font-medium text-neutral-400 border border-neutral-700">
              STALE
            </span>
          )}
          {hasLocalEditDrive &&
            (agent.isCriticalSpace ? (
              <span className="rounded bg-red-950 px-2 py-0.5 text-xs font-medium text-red-300 border border-red-800">
                CRITICAL SPACE
              </span>
            ) : agent.isLowSpace ? (
              <span className="rounded bg-amber-950 px-2 py-0.5 text-xs font-medium text-amber-300 border border-amber-800">
                LOW SPACE
              </span>
            ) : (
              <span className="rounded bg-emerald-950 px-2 py-0.5 text-xs font-medium text-emerald-300 border border-emerald-800">
                HEALTHY
              </span>
            ))}
        </div>
      </div>

      {agent.isCriticalSpace && (
        <div className="rounded bg-red-950/50 p-2.5 text-xs text-red-300 border border-red-900/50">
          ⚠️ Critical low scratch storage space: less than 5% or 5 GB remaining on workstation.
        </div>
      )}

      {/* Capacity gauge */}
      {hasLocalEditDrive ? (
        <div>
          <div className="flex justify-between text-xs text-neutral-400 mb-1.5">
            <span>Capacity Used: {percentUsed}%</span>
            <span>
              {formatBytes(agent.usedBytes)} / {formatBytes(agent.totalBytes)}
            </span>
          </div>
          <div className="h-2.5 w-full rounded-full bg-neutral-800 overflow-hidden">
            <div
              className={`h-full transition-all duration-300 ${
                agent.isCriticalSpace
                  ? "bg-red-500"
                  : agent.isLowSpace || percentUsed > 75
                  ? "bg-amber-500"
                  : "bg-indigo-500"
              }`}
              style={{ width: `${percentUsed}%` }}
            />
          </div>
        </div>
      ) : (
        <div className="rounded bg-neutral-800/40 p-3 text-xs text-neutral-400 border border-neutral-800">
          No local edit drive set
        </div>
      )}

      {/* Storage Breakdown Grid */}
      <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 pt-2 border-t border-neutral-800 text-center text-xs">
        <div>
          <span className="block text-neutral-400">Render Cache</span>
          <span className="font-semibold text-neutral-200">{formatBytes(agent.renderCacheSizeBytes)}</span>
        </div>
        <div>
          <span className="block text-neutral-400">Ingest Mirrors</span>
          <span className="font-semibold text-neutral-200">{formatBytes(agent.mirrorsSizeBytes)}</span>
        </div>
        <div>
          <span className="block text-neutral-400">Proxies</span>
          <span className="font-semibold text-neutral-200">{formatBytes(agent.proxiesSizeBytes)}</span>
        </div>
        <div>
          <span className="block text-neutral-400">Prunable</span>
          <span className="font-semibold text-neutral-200">{formatBytes(agent.prunableBytes)}</span>
        </div>
      </div>

      {/* Pruning Stats */}
      <div className="rounded bg-neutral-950/40 p-3 border border-neutral-800 text-xs space-y-1.5">
        <div className="flex items-center justify-between text-neutral-300">
          <span className="font-semibold text-neutral-200">Pruning Run Statistics</span>
          <span className="text-neutral-400">
            {agent.lastPruneTimestampUnix > 0
              ? `Last pruned ${formatRelativeTime(agent.lastPruneTimestampUnix)}`
              : "No prune runs recorded"}
          </span>
        </div>
        {agent.lastPruneTimestampUnix > 0 && (
          <>
            <div className="text-neutral-300">
              Reclaimed{" "}
              <span className="font-semibold text-emerald-400">{formatBytes(agent.lastReclaimedBytes)}</span> in{" "}
              <span className="font-semibold text-neutral-200">{formatDuration(agent.lastPruneDurationMs)}</span>.
            </div>
            {itemCounts.length > 0 && (
              <div className="flex flex-wrap gap-1.5 pt-1">
                {itemCounts.map(([key, count]) => (
                  <span
                    key={key}
                    className="rounded bg-neutral-800/80 px-2 py-0.5 text-[11px] font-mono text-neutral-300 border border-neutral-700/60"
                  >
                    {count} {key}
                  </span>
                ))}
              </div>
            )}
          </>
        )}
      </div>

      <div className="text-right text-[11px] text-neutral-500">
        Last reported {formatRelativeTime(agent.timestampUnix)}
      </div>
    </div>
  );
}

// What a phone's queued uploads are waiting for, derived from its last
// report: Wi-Fi unless it is on Wi-Fi, and the charger when the battery is low
// and it is not charging. Empty when nothing is queued or nothing is missing.
const LOW_BATTERY_PERCENT = 20;

function phoneWaitingFor(t: NonNullable<PhoneHealth["telemetry"]>): string[] {
  if (t.pendingQueueCount <= 0) return [];
  const waits: string[] = [];
  if (t.networkType !== "wifi") waits.push("Wi-Fi");
  if (!t.isCharging && t.batteryLevel < LOW_BATTERY_PERCENT) waits.push("charger");
  return waits;
}

function PhoneHealthCard({ phone }: { phone: PhoneHealth }) {
  const t = phone.telemetry;
  const waits = t ? phoneWaitingFor(t) : [];
  return (
    <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-5 shadow-sm space-y-3" data-testid="phone-card">
      <div className="flex items-start justify-between gap-2">
        <div>
          <h3 className="text-base font-semibold text-neutral-100">{phone.label}</h3>
          <p className="mt-0.5 text-xs font-mono text-neutral-400 break-all">{phone.agentId}</p>
        </div>
        <div className="flex flex-wrap gap-1.5 justify-end">
          {!t && (
            <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs font-medium text-neutral-400 border border-neutral-700">
              NOT REPORTED
            </span>
          )}
          {phone.isStale && (
            <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs font-medium text-neutral-400 border border-neutral-700">
              STALE
            </span>
          )}
        </div>
      </div>

      <dl className="grid grid-cols-2 gap-2 text-xs">
        <div>
          <dt className="text-neutral-400">Last seen</dt>
          <dd className="font-semibold text-neutral-200">{formatRelativeTime(phone.lastSeenUnix)}</dd>
        </div>
        <div>
          <dt className="text-neutral-400">Last upload</dt>
          <dd className="font-semibold text-neutral-200">
            {formatRelativeTime(phone.lastUploadUnix)}
            <span className="font-normal text-neutral-400">
              {" "}
              · {phone.uploadCount} upload{phone.uploadCount === 1 ? "" : "s"}
            </span>
          </dd>
        </div>
        {t && (
          <>
            <div>
              <dt className="text-neutral-400">Queue</dt>
              <dd className="font-semibold text-neutral-200">
                {t.pendingQueueCount} pending
                <span className={t.failedQueueCount > 0 ? "text-red-400" : "text-neutral-400"}>
                  {" "}
                  · {t.failedQueueCount} failed
                </span>
              </dd>
            </div>
            <div>
              <dt className="text-neutral-400">Space</dt>
              <dd className="font-semibold text-neutral-200">
                {formatBytes(t.freeBytes)} free
                <span className="font-normal text-neutral-400"> of {formatBytes(t.totalBytes)}</span>
              </dd>
            </div>
          </>
        )}
      </dl>

      {t && (
        <>
          <div className="rounded bg-neutral-950/40 p-3 border border-neutral-800 text-xs space-y-1.5 text-neutral-300">
            <div>
              <span className="font-semibold text-neutral-200">{formatBytes(t.backedUpBytes)}</span> in{" "}
              {t.backedUpCount} item{t.backedUpCount === 1 ? "" : "s"} backed up,{" "}
              <span className="font-semibold text-emerald-400">{formatBytes(t.safeToFreeBytes)}</span> in{" "}
              {t.safeToFreeCount} item{t.safeToFreeCount === 1 ? "" : "s"} safe to free
            </div>
            <div className="text-neutral-400">
              Battery {t.batteryLevel}%{t.isCharging ? " (charging)" : ""} ·{" "}
              {t.networkType === "wifi" ? "Wi-Fi" : t.networkType === "cellular" ? "Cellular" : "Offline"}
            </div>
            {waits.length > 0 && (
              <div className="text-amber-300" data-testid="phone-waiting">
                Waiting for {waits.join(" / ")}
              </div>
            )}
          </div>
          <div className="text-right text-[11px] text-neutral-500">
            Last reported {formatRelativeTime(t.reportedAtUnix)}
          </div>
        </>
      )}
    </div>
  );
}

function UnreportedPairingCard({ pairing }: { pairing: UnreportedPairing }) {
  const displayName = pairing.label || pairing.agentId;
  return (
    <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-5 shadow-sm space-y-3" data-testid="unreported-card">
      <div className="flex items-start justify-between gap-2">
        <div>
          <h3 className="text-base font-semibold text-neutral-100">{displayName}</h3>
          {pairing.label && (
            <p className="mt-0.5 text-xs font-mono text-neutral-400 break-all">{pairing.agentId}</p>
          )}
        </div>
        <span className="rounded bg-neutral-800 px-2 py-0.5 text-xs font-medium text-neutral-400 border border-neutral-700">
          NOT REPORTED
        </span>
      </div>
      <dl className="grid grid-cols-3 gap-2 text-xs">
        <div>
          <dt className="text-neutral-400">Paired</dt>
          <dd className="font-semibold text-neutral-200">{formatRelativeTime(pairing.pairedAtUnix)}</dd>
        </div>
        <div>
          <dt className="text-neutral-400">Last seen</dt>
          <dd className="font-semibold text-neutral-200">{formatRelativeTime(pairing.lastSeenUnix)}</dd>
        </div>
        <div>
          <dt className="text-neutral-400">Last upload</dt>
          <dd className="font-semibold text-neutral-200">
            {formatRelativeTime(pairing.lastUploadUnix)}
            <span className="font-normal text-neutral-400">
              {" "}
              · {pairing.uploadCount} upload{pairing.uploadCount === 1 ? "" : "s"}
            </span>
          </dd>
        </div>
      </dl>
    </div>
  );
}

export default function StorageHealthPage() {
  const dirtyContextValue = useDirtyFormProvider();
  const blocker = useDirtyGuard(dirtyContextValue.dirtyCount);
  const { data: health, isLoading, isError } = useStorageHealth();

  if (isLoading) {
    return <div className="p-6 text-neutral-400">Loading storage health metrics…</div>;
  }

  if (isError || !health) {
    return <div className="p-6 text-red-400">Failed to load storage health metrics.</div>;
  }

  const { locations, queues, agents = [], phones = [], unreported = [] } = health;
  // Store.PendingRestart() (SettingsPage's banner) never covers
  // storage-location overrides -- they live outside the settings Field
  // registry by design (see AGENTS.md's storageLocation.<rootPath>.*
  // invariant) -- so this page needs its own restart affordance rather than
  // relying on that banner to ever appear for a location-only edit.
  const hasPendingLocationOverride = locations.some((loc) => loc.pendingRestart);

  return (
    <DirtyFormContext.Provider value={dirtyContextValue}>
      <div className="p-6 space-y-8">
      <div className="flex items-start justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold text-neutral-100">Storage Health</h1>
          <p className="mt-1 text-sm text-neutral-400">
            Real-time storage capacity across Tiers 1–3, connected workstation scratch disks, and background processing queue depths.
          </p>
        </div>
        {hasPendingLocationOverride && <RestartToApplyButton />}
      </div>

      <section className="space-y-4">
        <h2 className="text-lg font-semibold text-neutral-200">Storage Tier Capacity</h2>
        {locations.length === 0 ? (
          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-6 text-center text-neutral-400">
            No storage locations registered.
          </div>
        ) : (
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            {locations.map((loc) => (
              <LocationGaugeCard key={loc.id} loc={loc} />
            ))}
          </div>
        )}
      </section>

      {/* Workstation Scratch Storage (Tier 1) Section */}
      <section className="space-y-4">
        <div className="flex items-center justify-between">
          <div>
            <h2 className="text-lg font-semibold text-neutral-200">Workstation Scratch Storage (Tier 1)</h2>
            <p className="text-xs text-neutral-400">
              Workstation-local scratch NVMe capacity, render caches, proxies, and automated prune run statistics.
            </p>
          </div>
          {agents.length > 0 && (
            <span className="text-xs font-mono text-neutral-400">
              {agents.length} workstation{agents.length === 1 ? "" : "s"} reporting
            </span>
          )}
        </div>
        {agents.length === 0 ? (
          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-6 text-center text-neutral-400">
            No workstation agents reporting scratch telemetry yet.
          </div>
        ) : (
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            {agents.map((agent) => (
              <AgentScratchGaugeCard key={agent.agentId} agent={agent} />
            ))}
          </div>
        )}
      </section>

      {phones.length > 0 && (
        <section className="space-y-4" aria-labelledby="phones-heading">
          <div className="flex items-center justify-between">
            <div>
              <h2 id="phones-heading" className="text-lg font-semibold text-neutral-200">
                Phones
              </h2>
              <p className="text-xs text-neutral-400">
                Paired phones: when they last connected and uploaded, their upload queue, free space and what is safe to free.
              </p>
            </div>
            <span className="text-xs font-mono text-neutral-400">
              {phones.length} phone{phones.length === 1 ? "" : "s"} paired
            </span>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            {phones.map((phone) => (
              <PhoneHealthCard key={phone.agentId} phone={phone} />
            ))}
          </div>
        </section>
      )}

      {unreported.length > 0 && (
        <section className="space-y-4" aria-labelledby="unreported-heading">
          <div className="flex items-center justify-between">
            <div>
              <h2 id="unreported-heading" className="text-lg font-semibold text-neutral-200">
                Paired, not reported yet
              </h2>
              <p className="text-xs text-neutral-400">
                Each device appears under workstations or phones once it sends its first status report.
              </p>
            </div>
            <span className="text-xs font-mono text-neutral-400">
              {unreported.length} device{unreported.length === 1 ? "" : "s"}
            </span>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            {unreported.map((pairing) => (
              <UnreportedPairingCard key={pairing.agentId} pairing={pairing} />
            ))}
          </div>
        </section>
      )}

      <section className="space-y-4">
        <div>
          <h2 className="text-lg font-semibold text-neutral-200">Queue & Worker Pool Status</h2>
          <p className="text-xs text-neutral-400">
            Ingest runs as two stages: hashing (file I/O) hands each file to probing (exiftool, ffprobe,
            perceptual hashes) over a bounded queue, so a slow hash cannot stall a quick probe and vice versa.
          </p>
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4">
          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Hash In-Flight
            </span>
            <span className="mt-2 text-2xl font-bold text-indigo-400 block">
              {queues.hash.inFlight}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Hash-stage jobs in flight</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Hash Queue
            </span>
            <span className="mt-2 text-2xl font-bold text-amber-400 block">
              {queues.hash.queued} / {queues.hash.capacity || "—"}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Pending hash queue depth</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Hash Workers
            </span>
            <span className="mt-2 text-2xl font-bold text-emerald-400 block">
              {queues.hash.workers || "—"}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Configured hash pool size</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Probe In-Flight
            </span>
            <span className="mt-2 text-2xl font-bold text-sky-400 block">
              {queues.probe.inFlight}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Probe-stage jobs in flight</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Probe Queue
            </span>
            <span className="mt-2 text-2xl font-bold text-amber-400 block">
              {queues.probe.queued} / {queues.probe.capacity || "—"}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Pending probe queue depth</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Probe Workers
            </span>
            <span className="mt-2 text-2xl font-bold text-emerald-400 block">
              {queues.probe.workers || "—"}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Configured probe pool size</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Running Scan Jobs
            </span>
            <span className="mt-2 text-2xl font-bold text-blue-400 block">
              {queues.runningScanJobs}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">Active pipeline scans</span>
          </div>

          <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
            <span className="text-xs text-neutral-400 font-medium uppercase tracking-wider block">
              Hash Backfill Backlog
            </span>
            <span className="mt-2 text-2xl font-bold text-amber-400 block">
              {queues.hashBackfillBacklog ?? 0}
            </span>
            <span className="text-xs text-neutral-400 mt-1 block">
              Files still missing a full hash (paused during scans)
            </span>
          </div>
        </div>
      </section>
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
          You have unsaved changes. Leave without saving?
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
