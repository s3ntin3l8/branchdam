import { useContext, useEffect, useMemo, useState } from "react";
import { usePutStorageLocation } from "../../hooks/queries";
import type { StorageLocationHealth, StorageLocationSafeField } from "../../api/types";
import { FieldRow } from "../../components/form/FieldRow";
import { NumberField } from "../../components/form/NumberField";
import { SelectField, type SelectOption } from "../../components/form/SelectField";
import { TextField } from "../../components/form/TextField";
import { ToggleField } from "../../components/form/ToggleField";
import { DirtyFormContext } from "../../hooks/useDirtyFormGuard";
import ConfirmDialog from "../../components/ConfirmDialog";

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
export function StorageLocationEditForm({ loc, onClose }: { loc: StorageLocationHealth; onClose: () => void }) {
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
