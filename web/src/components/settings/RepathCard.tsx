import { useMemo, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../../api/client";
import type {
  RepathApplyItem,
  RepathPlanCounts,
  RepathPlanItem,
  RepathPlanResponse,
  RepathPlanStatus,
  RepathStatus,
} from "../../api/types";
import { useRepathStatus, useStorageLocations } from "../../hooks/queries";
import ConfirmDialog from "../ConfirmDialog";
import { errorMessage } from "../../lib/errorMessage";

const REPATH_PAGE_SIZE = 50;
const REPATH_FETCH_ALL_LIMIT = 1000;

const STATUS_BADGE_CLASS: Record<RepathPlanStatus, string> = {
  move: "border-emerald-800/60 bg-emerald-950/60 text-emerald-400",
  collision: "border-red-800/60 bg-red-950/60 text-red-400",
  read_only: "border-amber-800/60 bg-amber-950/60 text-amber-400",
  skipped: "border-neutral-700 bg-neutral-800 text-neutral-400",
};

const STATUS_LABEL: Record<RepathPlanStatus, string> = {
  move: "Move",
  collision: "Collision",
  read_only: "Read-only",
  skipped: "Skipped",
};

function totalPlanItems(counts: RepathPlanCounts): number {
  return counts.move + counts.collision + counts.read_only + counts.skipped;
}

async function fetchAllMoveItems(
  storageLocationId: number,
  pathPrefix: string | undefined,
  initialPreview: RepathPlanResponse,
  initialOffset: number,
): Promise<RepathApplyItem[]> {
  const expectedTotal = totalPlanItems(initialPreview.counts);
  if (initialOffset === 0 && initialPreview.items.length >= expectedTotal) {
    return initialPreview.items.filter((item) => item.status === "move");
  }

  const moveItems: RepathApplyItem[] = [];
  let pageOffset = 0;
  for (;;) {
    const page = await api.planRepath({
      storageLocationId,
      pathPrefix,
      limit: REPATH_FETCH_ALL_LIMIT,
      offset: pageOffset,
    });
    if (page.fingerprint !== initialPreview.fingerprint) {
      throw new Error("The re-path plan changed. Preview again before applying.");
    }
    for (const item of page.items) {
      if (item.status === "move") {
        moveItems.push(item);
      }
    }
    const pageTotal = totalPlanItems(page.counts);
    pageOffset += page.items.length;
    if (page.items.length === 0 || pageOffset >= pageTotal) {
      break;
    }
  }
  return moveItems;
}

function StatusBadge({ status }: { status: RepathPlanStatus }) {
  return (
    <span
      className={`inline-block rounded border px-1.5 py-0.5 text-[11px] font-medium ${STATUS_BADGE_CLASS[status]}`}
    >
      {STATUS_LABEL[status]}
    </span>
  );
}

function PreviewSummary({ counts }: { counts: RepathPlanCounts }) {
  return (
    <div className="flex flex-wrap gap-3 text-xs text-neutral-300" data-testid="repath-counts">
      <span>
        Move: <strong className="font-semibold text-emerald-400">{counts.move}</strong>
      </span>
      <span>
        Collision: <strong className="font-semibold text-red-400">{counts.collision}</strong>
      </span>
      <span>
        Read-only: <strong className="font-semibold text-amber-400">{counts.read_only}</strong>
      </span>
      <span>
        Skipped: <strong className="font-semibold text-neutral-300">{counts.skipped}</strong>
      </span>
    </div>
  );
}

function RepathRunStatus({ status }: { status: RepathStatus }) {
  const hasFinishedResult = !status.running && (status.total > 0 || Boolean(status.error) || Boolean(status.finishedAtUnix));
  if (!status.running && !hasFinishedResult) {
    return null;
  }

  const processed = status.moved + status.skipped;
  const pct = status.total > 0 ? Math.min(100, Math.round((processed / status.total) * 100)) : 0;

  return (
    <div
      className="mt-4 rounded border border-neutral-800 bg-neutral-950/60 p-3 text-xs text-neutral-300"
      data-testid="repath-status"
      aria-live="polite"
    >
      {status.running ? (
        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <span className="font-medium text-neutral-200">
              Re-organising archive… Moved {status.moved} of {status.total}
              {status.skipped > 0 ? ` (${status.skipped} skipped)` : ""}
            </span>
            <span className="text-neutral-400">{pct}%</span>
          </div>
          <div
            role="progressbar"
            aria-valuenow={pct}
            aria-valuemin={0}
            aria-valuemax={100}
            aria-label="Archive re-organise progress"
            className="h-1.5 w-full overflow-hidden rounded bg-neutral-800"
          >
            <div className="h-full bg-indigo-500 transition-all" style={{ width: `${pct}%` }} />
          </div>
        </div>
      ) : (
        <div className="space-y-2">
          <p className="font-medium text-neutral-200">
            Last run: moved {status.moved} of {status.total}
            {status.skipped > 0 ? `, skipped ${status.skipped}` : ""}
          </p>
          {status.error && (
            <p role="alert" className="text-red-400">
              {status.error}
            </p>
          )}
          {status.skippedItems.length > 0 && (
            <div className="mt-2 space-y-1">
              <p className="font-medium text-neutral-400">Skipped during apply:</p>
              <ul className="max-h-40 space-y-1 overflow-y-auto font-mono text-[11px] text-neutral-400">
                {status.skippedItems.map((item, idx) => (
                  <li key={`${item.nodeId ?? idx}-${item.from}`}>
                    <span className="text-neutral-300">{item.from}</span>
                    {" → "}
                    <span className="text-neutral-300">{item.to}</span>
                    {item.reason ? <span className="text-amber-400"> ({item.reason})</span> : null}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

export default function RepathCard() {
  const queryClient = useQueryClient();
  const { data: locationsData, isLoading: locationsLoading } = useStorageLocations();
  const { data: repathStatus } = useRepathStatus();

  const tier3Locations = useMemo(
    () => (locationsData?.locations ?? []).filter((loc) => !loc.isVirtual && loc.tier === "TIER3_MASTER_ARCHIVE"),
    [locationsData],
  );

  const [selectedLocationId, setSelectedLocationId] = useState<number | null>(null);
  const [pathPrefix, setPathPrefix] = useState("");
  const [offset, setOffset] = useState(0);
  const [preview, setPreview] = useState<RepathPlanResponse | null>(null);
  const [previewScope, setPreviewScope] = useState<{ locationId: number; pathPrefix?: string } | null>(null);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [applyError, setApplyError] = useState<string | null>(null);
  const previewGenRef = useRef(0);

  const selectedLocation = useMemo(
    () =>
      tier3Locations.find((l) => l.id === selectedLocationId) ??
      tier3Locations[0] ??
      null,
    [tier3Locations, selectedLocationId],
  );
  const effectiveLocationId = selectedLocation?.id ?? null;

  const previewMutation = useMutation({
    mutationFn: (params: { storageLocationId: number; pathPrefix?: string; offset: number; gen: number }) =>
      api.planRepath({
        storageLocationId: params.storageLocationId,
        pathPrefix: params.pathPrefix,
        limit: REPATH_PAGE_SIZE,
        offset: params.offset,
      }),
    onSuccess: (data, vars) => {
      if (vars.gen !== previewGenRef.current) {
        return;
      }
      setPreview(data);
      setOffset(vars.offset);
      setPreviewScope({ locationId: vars.storageLocationId, pathPrefix: vars.pathPrefix });
      setApplyError(null);
    },
  });

  const applyMutation = useMutation({
    mutationFn: async () => {
      if (!preview || !previewScope) {
        throw new Error("No preview available");
      }
      const items = await fetchAllMoveItems(
        previewScope.locationId,
        previewScope.pathPrefix,
        preview,
        offset,
      );
      return api.applyRepath({
        storageLocationId: previewScope.locationId,
        pathPrefix: previewScope.pathPrefix,
        items,
      });
    },
    onSuccess: (status) => {
      setConfirmOpen(false);
      setApplyError(null);
      setPreview(null);
      setPreviewScope(null);
      setOffset(0);
      queryClient.setQueryData(["repath-status"], status);
      void queryClient.invalidateQueries({ queryKey: ["repath-status"] });
    },
    onError: (err) => {
      setConfirmOpen(false);
      setApplyError(errorMessage(err));
    },
  });

  const handleLocationChange = (nextId: number) => {
    previewGenRef.current += 1;
    setSelectedLocationId(nextId);
    setPreview(null);
    setPreviewScope(null);
    setOffset(0);
    setConfirmOpen(false);
    setApplyError(null);
    previewMutation.reset();
  };

  const handlePrefixChange = (nextPrefix: string) => {
    previewGenRef.current += 1;
    setPathPrefix(nextPrefix);
    setPreview(null);
    setPreviewScope(null);
    setOffset(0);
    setConfirmOpen(false);
    setApplyError(null);
    previewMutation.reset();
  };

  const runPreview = (nextOffset: number) => {
    if (effectiveLocationId === null) return;
    const gen = ++previewGenRef.current;
    const trimmedPrefix = pathPrefix.trim() || undefined;
    previewMutation.mutate({
      storageLocationId: effectiveLocationId,
      pathPrefix: trimmedPrefix,
      offset: nextOffset,
      gen,
    });
  };

  const totalItems = preview ? totalPlanItems(preview.counts) : 0;
  const moveCount = preview?.counts.move ?? 0;
  const isRunning = Boolean(repathStatus?.running);
  const canApply =
    Boolean(preview) &&
    previewScope?.locationId === effectiveLocationId &&
    moveCount > 0 &&
    Boolean(selectedLocation) &&
    !selectedLocation?.readOnly &&
    !isRunning &&
    !applyMutation.isPending &&
    !previewMutation.isPending;

  const pageStart = totalItems === 0 ? 0 : offset + 1;
  const pageEnd = Math.min(offset + (preview?.items.length ?? 0), totalItems);
  const hasPrev = offset > 0;
  const hasNext = preview !== null && offset + preview.items.length < totalItems;

  return (
    <div
      id="repath-card"
      data-testid="repath-card"
      className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4"
    >
      <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">
        Re-organise archive
      </h3>
      <p className="mb-3 text-xs text-neutral-500">
        Preview and move files in a Tier-3 master archive to match the current storage naming template.
      </p>

      {locationsLoading ? (
        <p className="text-xs text-neutral-400">Loading storage locations…</p>
      ) : tier3Locations.length === 0 ? (
        <p className="text-xs text-neutral-400">
          No physical Tier-3 master archive locations configured.
        </p>
      ) : (
        <div className="space-y-3">
          <div className="grid gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor="repath-location" className="mb-1 block text-xs text-neutral-400">
                Archive location
              </label>
              <select
                id="repath-location"
                value={effectiveLocationId ?? ""}
                onChange={(e) => handleLocationChange(Number(e.target.value))}
                disabled={isRunning || applyMutation.isPending || previewMutation.isPending}
                className="w-full rounded border border-neutral-700 bg-neutral-900 px-2.5 py-1.5 text-xs text-neutral-200 focus:border-neutral-500 focus:outline-none disabled:opacity-50"
              >
                {tier3Locations.map((loc) => (
                  <option key={loc.id} value={loc.id}>
                    {loc.name} ({loc.rootPath}){loc.readOnly ? " — read-only" : ""}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label htmlFor="repath-prefix" className="mb-1 block text-xs text-neutral-400">
                Path prefix (optional)
              </label>
              <input
                id="repath-prefix"
                type="text"
                value={pathPrefix}
                onChange={(e) => handlePrefixChange(e.target.value)}
                disabled={isRunning || applyMutation.isPending || previewMutation.isPending}
                placeholder="e.g. 2025/2025-08-10"
                className="w-full rounded border border-neutral-700 bg-neutral-900 px-2.5 py-1.5 text-xs text-neutral-200 placeholder:text-neutral-600 focus:border-neutral-500 focus:outline-none disabled:opacity-50"
              />
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => runPreview(0)}
              disabled={effectiveLocationId === null || previewMutation.isPending || applyMutation.isPending}
              className="rounded border border-neutral-700 px-3 py-1.5 text-xs text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
            >
              {previewMutation.isPending ? "Previewing…" : "Preview"}
            </button>
            <button
              type="button"
              onClick={() => setConfirmOpen(true)}
              disabled={!canApply}
              className="rounded border border-red-800/70 bg-red-950/40 px-3 py-1.5 text-xs font-medium text-red-400 hover:bg-red-950/70 disabled:opacity-50"
            >
              Apply re-path
            </button>
            {selectedLocation?.readOnly && (
              <span className="text-xs text-amber-400">
                Location is read-only; changes cannot be applied.
              </span>
            )}
          </div>
        </div>
      )}

      {previewMutation.isError && (
        <p role="alert" className="mt-3 text-sm text-red-400">
          {previewMutation.error.message}
        </p>
      )}
      {applyError && (
        <p role="alert" className="mt-3 text-sm text-red-400">
          {applyError}
        </p>
      )}

      {preview && (
        <div className="mt-4 space-y-3 border-t border-neutral-800 pt-3">
          <PreviewSummary counts={preview.counts} />

          {preview.items.length === 0 ? (
            <p className="text-xs text-neutral-400">
              No files need re-organising in this scope.
            </p>
          ) : (
            <>
              <div className="overflow-x-auto rounded border border-neutral-800">
                <table className="w-full border-collapse text-left text-xs">
                  <thead className="bg-neutral-950/60 text-neutral-400">
                    <tr>
                      <th className="px-2.5 py-1.5 font-medium">Status</th>
                      <th className="px-2.5 py-1.5 font-medium">Current path</th>
                      <th className="px-2.5 py-1.5 font-medium">New path</th>
                      <th className="px-2.5 py-1.5 font-medium">Reason</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-neutral-800/70">
                    {preview.items.map((item: RepathPlanItem, idx: number) => (
                      <tr key={`${item.nodeId ?? idx}-${item.from}`} className="text-neutral-300">
                        <td className="whitespace-nowrap px-2.5 py-1.5 align-top">
                          <StatusBadge status={item.status} />
                        </td>
                        <td className="min-w-[12rem] break-all px-2.5 py-1.5 align-top font-mono text-[11px] text-neutral-400">
                          {item.from}
                        </td>
                        <td className="min-w-[12rem] break-all px-2.5 py-1.5 align-top font-mono text-[11px] text-neutral-200">
                          {item.to || "—"}
                        </td>
                        <td className="min-w-[10rem] px-2.5 py-1.5 align-top text-neutral-400">
                          {item.reason || "—"}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>

              {totalItems > REPATH_PAGE_SIZE && (
                <div className="flex items-center justify-between text-xs text-neutral-400">
                  <span>
                    Showing {pageStart}–{pageEnd} of {totalItems}
                  </span>
                  <div className="flex gap-2">
                    <button
                      type="button"
                      onClick={() => runPreview(Math.max(0, offset - REPATH_PAGE_SIZE))}
                      disabled={!hasPrev || previewMutation.isPending}
                      className="rounded border border-neutral-700 px-2.5 py-1 text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
                    >
                      Previous
                    </button>
                    <button
                      type="button"
                      onClick={() => runPreview(offset + REPATH_PAGE_SIZE)}
                      disabled={!hasNext || previewMutation.isPending}
                      className="rounded border border-neutral-700 px-2.5 py-1 text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
                    >
                      Next
                    </button>
                  </div>
                </div>
              )}
            </>
          )}
        </div>
      )}

      {repathStatus && <RepathRunStatus status={repathStatus} />}

      {confirmOpen && selectedLocation && (
        <ConfirmDialog
          title="Re-organise archive?"
          body={
            <div className="space-y-2">
              <p>
                Move <strong>{moveCount}</strong> {moveCount === 1 ? "file" : "files"} in{" "}
                <strong>{selectedLocation.name}</strong>?
              </p>
              <p className="text-amber-400">
                Editing projects and other tools pointing at the old paths will lose their media and
                need relinking. branchDAM does not update them, and there is no undo.
              </p>
            </div>
          }
          confirmLabel={`Move ${moveCount} ${moveCount === 1 ? "file" : "files"}`}
          pendingLabel="Starting…"
          isPending={applyMutation.isPending}
          onConfirm={() => applyMutation.mutate()}
          onCancel={() => setConfirmOpen(false)}
        />
      )}
    </div>
  );
}
