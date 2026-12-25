import { useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router";
import { useJobs, useCancelJob, useStorageLocations, useUploads, useImports, useDismissImport } from "../hooks/queries";
import ConfirmDialog from "../components/ConfirmDialog";
import { formatBytes } from "../lib/formatBytes";
import type { AgentImportState, ScanJob } from "../api/types";
import { errorMessage } from "../lib/errorMessage";

function formatUnixTime(unix?: number): string {
  if (!unix) return "—";
  return new Date(unix * 1000).toLocaleString();
}

function formatISOTime(iso?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleString();
}

function addedWindowHref(fromMs: number, toMs: number): string | null {
  if (!Number.isFinite(fromMs) || !Number.isFinite(toMs) || fromMs <= 0 || toMs <= 0) return null;
  const endMs = toMs >= fromMs ? toMs + 1000 : fromMs + 1000;
  const qs = new URLSearchParams({
    addedFrom: new Date(fromMs).toISOString(),
    addedTo: new Date(endMs).toISOString(),
  });
  return `/assets?${qs.toString()}`;
}

function importAssetsHref(startedAt: string, updatedAt: string): string | null {
  return addedWindowHref(Date.parse(startedAt), Date.parse(updatedAt));
}

function jobAssetsHref(job: Pick<ScanJob, "startedAt" | "finishedAt" | "updatedAt">): string | null {
  if (!job.startedAt) return null;
  const endUnix = job.finishedAt || job.updatedAt;
  if (!endUnix) return null;
  return addedWindowHref(job.startedAt * 1000, endUnix * 1000);
}

const importStateBadge: Record<AgentImportState, string> = {
  running: "bg-blue-950 text-blue-300 border-blue-800 animate-pulse",
  paused: "bg-amber-950 text-amber-300 border-amber-800",
  finished: "bg-emerald-950 text-emerald-300 border-emerald-800",
  cancelled: "bg-neutral-800 text-neutral-400 border-neutral-700",
  failed: "bg-red-950 text-red-300 border-red-800",
};

// formatElapsed renders a job's run time compactly ("45s", "3m 20s",
// "2h 5m", "3d 4h").
function formatElapsed(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${s % 60}s`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ${m % 60}m`;
  return `${Math.floor(h / 24)}d ${h % 24}h`;
}

const kindBadge: Record<ScanJob["kind"], string> = {
  FULL_SCAN: "bg-indigo-950 text-indigo-300 border-indigo-800",
  INCREMENTAL: "bg-amber-950 text-amber-300 border-amber-800",
  WATCH: "bg-purple-950 text-purple-300 border-purple-800",
  TAG_SUGGESTIONS: "bg-teal-950 text-teal-300 border-teal-800",
  CAPTURE_TZ_BACKFILL: "bg-cyan-950 text-cyan-300 border-cyan-800",
};

function getJobStateDisplay(job: Pick<ScanJob, "kind" | "state">): {
  label: string;
  badgeClass: string;
  title?: string;
} {
  if (job.kind === "WATCH") {
    if (job.state === "RUNNING") {
      return {
        label: "ACTIVE",
        badgeClass: "bg-emerald-950 text-emerald-300 border-emerald-800 animate-pulse",
        title: "Continuous filesystem watcher is actively monitoring storage",
      };
    }
    if (job.state === "CANCELLED") {
      return {
        label: "STOPPED",
        badgeClass: "bg-neutral-800 text-neutral-400 border-neutral-700",
        title: "Continuous background watcher stopped cleanly on server shutdown or restart",
      };
    }
  }

  const badgeMap: Record<ScanJob["state"], string> = {
    RUNNING: "bg-blue-950 text-blue-300 border-blue-800 animate-pulse",
    COMPLETED: "bg-emerald-950 text-emerald-300 border-emerald-800",
    FAILED: "bg-red-950 text-red-300 border-red-800",
    CANCELLED: "bg-neutral-800 text-neutral-400 border-neutral-700",
  };

  const what =
    job.kind === "TAG_SUGGESTIONS"
      ? "Tag suggestion job"
      : job.kind === "CAPTURE_TZ_BACKFILL"
        ? "Capture-time zone backfill"
        : "Scan";
  const titleMap: Partial<Record<ScanJob["state"], string>> = {
    RUNNING: `${what} in progress`,
    COMPLETED: `${what} completed successfully`,
    FAILED: `${what} encountered errors`,
    CANCELLED: `${what} was cancelled or interrupted`,
  };

  return {
    label: job.state,
    badgeClass: badgeMap[job.state] || "bg-neutral-800 text-neutral-300",
    title: titleMap[job.state],
  };
}

const PAGE_SIZE = 25;

export default function IngestJobsPage() {
  const [searchParams, setSearchParams] = useSearchParams();

  const kind = (searchParams.get("kind") as ScanJob["kind"] | null) ?? "";
  const state = (searchParams.get("state") as ScanJob["state"] | null) ?? "";
  const parsedPage = Number(searchParams.get("page") || "1");
  const page = Number.isFinite(parsedPage) ? Math.max(1, Math.floor(parsedPage)) : 1;

  const offset = (page - 1) * PAGE_SIZE;

  // Cancelling a scan asks first: the job can't be resumed, only re-run.
  // cancelTarget is the job whose confirm dialog is open (and, once
  // confirmed, the one whose request is in flight). cancelMutation is a
  // single shared instance, so every row's Cancel is disabled while any
  // cancel is pending -- a second row's click would otherwise re-target
  // the same mutation mid-flight and drop the first row's result.
  const [cancelTarget, setCancelTarget] = useState<ScanJob | null>(null);
  const cancelMutation = useCancelJob();

  const openCancelDialog = (job: ScanJob) => {
    cancelMutation.reset();
    setCancelTarget(job);
  };
  const closeCancelDialog = () => {
    cancelMutation.reset();
    setCancelTarget(null);
  };

  const { data, isLoading, isError, error } = useJobs({
    limit: PAGE_SIZE,
    offset,
    kind: kind || undefined,
    state: state || undefined,
  });

  const {
    data: uploadsData,
    isLoading: uploadsLoading,
    isError: uploadsError,
    error: uploadsErr,
  } = useUploads();
  const uploads = uploadsData?.uploads ?? [];
  const uploadsTotal = uploadsData?.total ?? uploads.length;

  const { data: importsData } = useImports();
  const agentImports = importsData?.imports ?? [];
  const {
    mutate: dismissImport,
    reset: resetDismiss,
    isPending: dismissPending,
    error: dismissError,
    variables: dismissTarget,
  } = useDismissImport();
  const dismissTargetGone =
    importsData !== undefined &&
    dismissTarget !== undefined &&
    !importsData.imports.some((imp) => imp.agentId === dismissTarget.agentId && imp.runId === dismissTarget.runId);

  useEffect(() => {
    if (dismissError && dismissTargetGone) resetDismiss();
  }, [dismissError, dismissTargetGone, resetDismiss]);

  // Location names for the jobs table; a job whose location isn't in the
  // list (or before the list loads) shows its id.
  const { data: locationList } = useStorageLocations();
  const locationNames = new Map((locationList?.locations ?? []).map((l) => [l.id, l.name]));

  const jobs = data?.jobs ?? [];
  const total = data?.total ?? 0;
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));

  const updateFilters = (updates: Record<string, string | null>) => {
    const nextParams = new URLSearchParams(searchParams);
    nextParams.set("page", "1");
    Object.entries(updates).forEach(([key, value]) => {
      if (value === null || value === "") {
        nextParams.delete(key);
      } else {
        nextParams.set(key, value);
      }
    });
    setSearchParams(nextParams);
  };

  const handlePageChange = (newPage: number) => {
    const nextParams = new URLSearchParams(searchParams);
    nextParams.set("page", String(newPage));
    setSearchParams(nextParams);
  };

  const clearFilters = () => {
    setSearchParams(new URLSearchParams());
  };

  const hasActiveFilters = Boolean(kind || state);

  return (
    <div className="p-6 space-y-6">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-xl font-semibold text-neutral-100">Ingest Jobs History</h1>
          <p className="text-xs text-neutral-400 mt-0.5">
            Complete audit record of background filesystem scans and index jobs
          </p>
        </div>

        {hasActiveFilters && (
          <button
            onClick={clearFilters}
            className="text-xs text-amber-400 hover:text-amber-300 border border-amber-800/60 rounded px-2.5 py-1 bg-amber-950/40"
          >
            Clear Filters
          </button>
        )}
      </div>

      {/* AGENT IMPORTS */}
      {agentImports.length > 0 && (
        <section
          aria-labelledby="agent-imports-heading"
          className="rounded-lg border border-neutral-800 bg-neutral-900/80 p-4 space-y-3"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 id="agent-imports-heading" className="text-sm font-semibold text-neutral-100">
              Agent imports
            </h2>
            <div className="text-xs text-neutral-400 font-mono">
              {agentImports.length} {agentImports.length === 1 ? "run" : "runs"}
            </div>
          </div>
          {dismissError && !dismissTargetGone && (
            <p role="alert" className="text-xs text-red-400">
              Failed to dismiss import. {dismissError.message}
            </p>
          )}

          <div className="divide-y divide-neutral-800/80">
            {agentImports.map((imp) => {
              const bytesPct =
                imp.bytesTotal > 0 ? Math.min(100, Math.round((imp.bytesDone / imp.bytesTotal) * 100)) : 0;
              const hasCurrentBytes =
                imp.currentBytesDone !== undefined && imp.currentBytesTotal !== undefined;
              const deviceLabel = imp.device || imp.agentId;
              return (
                <div key={`${imp.agentId}:${imp.runId}`} className="py-3 first:pt-0 last:pb-0 space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                    <div className="flex flex-wrap items-center gap-2 min-w-0">
                      <span className="rounded px-1.5 py-0.5 text-[11px] border border-neutral-700 bg-neutral-800 text-neutral-300">
                        {deviceLabel}
                      </span>
                      <span className="font-mono font-medium text-neutral-200 truncate" title={imp.source}>
                        {imp.source}
                      </span>
                      <span
                        className={`rounded px-1.5 py-0.5 text-[11px] border uppercase ${
                          importStateBadge[imp.state] ?? "bg-neutral-800 text-neutral-300 border-neutral-700"
                        }`}
                      >
                        {imp.state}
                      </span>
                      {imp.stalled && (
                        <span className="rounded px-1.5 py-0.5 text-[11px] border border-amber-800 bg-amber-950 text-amber-300 uppercase">
                          stalled
                        </span>
                      )}
                    </div>
                    <div className="flex flex-wrap items-center gap-3 font-mono text-neutral-400 whitespace-nowrap">
                      <span>
                        {imp.filesDone} / {imp.filesTotal} files
                        {imp.filesFailed > 0 ? ` · ${imp.filesFailed} failed` : ""}
                        {imp.filesQueued > 0 ? ` · ${imp.filesQueued} queued` : ""}
                      </span>
                      {(() => {
                        const href = importAssetsHref(imp.startedAt, imp.updatedAt);
                        return href ? (
                          <Link
                            to={href}
                            className="font-sans text-indigo-400 hover:text-indigo-300 hover:underline"
                          >
                            Show assets
                          </Link>
                        ) : null;
                      })()}
                      {imp.stalled && (
                        <button
                          type="button"
                          disabled={dismissPending}
                          onClick={() => {
                            resetDismiss();
                            dismissImport({ agentId: imp.agentId, runId: imp.runId });
                          }}
                          className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 font-sans text-[11px] font-medium text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
                        >
                          Dismiss
                        </button>
                      )}
                    </div>
                  </div>

                  <div className="space-y-1">
                    <div className="flex flex-wrap items-center justify-between gap-2 text-xs font-mono text-neutral-400">
                      <span>
                        {formatBytes(imp.bytesDone)} /{" "}
                        {imp.bytesTotal > 0 ? `${formatBytes(imp.bytesTotal)} (${bytesPct}%)` : "Unknown size"}
                      </span>
                      <span className="text-[11px] text-neutral-500">
                        Started {formatISOTime(imp.startedAt)} · Updated {formatISOTime(imp.updatedAt)}
                      </span>
                    </div>
                    <div className="h-1.5 w-full rounded-full bg-neutral-800 overflow-hidden">
                      <div className="h-full bg-blue-500 transition-all" style={{ width: `${bytesPct}%` }} />
                    </div>
                  </div>

                  {(imp.currentFile || imp.currentPhase || hasCurrentBytes) && (
                    <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-neutral-400 font-mono">
                      <div className="flex items-center gap-2 min-w-0">
                        {imp.currentPhase && (
                          <span className="rounded px-1.5 py-0.5 border border-neutral-700 bg-neutral-800 text-neutral-300">
                            {imp.currentPhase}
                          </span>
                        )}
                        {imp.currentFile && (
                          <span className="truncate text-neutral-300" title={imp.currentFile}>
                            {imp.currentFile}
                          </span>
                        )}
                      </div>
                      {hasCurrentBytes && (
                        <span className="whitespace-nowrap">
                          {formatBytes(imp.currentBytesDone!)} / {formatBytes(imp.currentBytesTotal!)}
                        </span>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </section>
      )}

      {/* IN-FLIGHT UPLOADS */}
      <section aria-labelledby="uploads-heading" className="rounded-lg border border-neutral-800 bg-neutral-900/80 p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 id="uploads-heading" className="text-sm font-semibold text-neutral-100">
            Uploads
          </h2>
          {uploadsTotal > 0 && (
            <div className="text-xs text-neutral-400 font-mono">
              {uploadsTotal} {uploadsTotal === 1 ? "file" : "files"} · {formatBytes(uploadsData?.totalOffsetBytes ?? 0)}{" "}
              of {formatBytes(uploadsData?.totalSizeBytes ?? 0)}
            </div>
          )}
        </div>

        {uploadsLoading ? (
          <div className="text-xs text-neutral-400">Loading uploads…</div>
        ) : uploadsError ? (
          <div className="text-xs text-red-400">Failed to load uploads: {errorMessage(uploadsErr)}</div>
        ) : uploads.length === 0 ? (
          <div className="text-xs text-neutral-500 py-2">No uploads in progress.</div>
        ) : (
          <div className="divide-y divide-neutral-800/80">
            {uploads.map((u) => {
              const pct = u.size > 0 ? Math.min(100, Math.round((u.offset / u.size) * 100)) : 0;
              const sourceLabel = u.source === "agent" ? (u.device ? `Agent (${u.device})` : "Agent") : "Browser";
              return (
                <div key={u.id} className="py-2.5 first:pt-0 last:pb-0 space-y-1.5">
                  <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                    <div className="flex items-center gap-2 min-w-0">
                      <span className="font-mono font-medium text-neutral-200 truncate">{u.filename}</span>
                      <span className="rounded px-1.5 py-0.5 text-[11px] border border-neutral-700 bg-neutral-800 text-neutral-300">
                        {sourceLabel}
                      </span>
                      {u.active && (
                        <span className="rounded px-1.5 py-0.5 text-[11px] border border-blue-800 bg-blue-950 text-blue-300 animate-pulse">
                          ACTIVE
                        </span>
                      )}
                    </div>
                    <div className="font-mono text-neutral-400 whitespace-nowrap">
                      {formatBytes(u.offset)} / {u.size > 0 ? `${formatBytes(u.size)} (${pct}%)` : "Unknown size"}
                    </div>
                  </div>
                  <div className="h-1.5 w-full rounded-full bg-neutral-800 overflow-hidden">
                    <div className="h-full bg-blue-500 transition-all" style={{ width: `${pct}%` }} />
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* FILTER BAR */}
      <div className="rounded-lg border border-neutral-800 bg-neutral-900/80 p-4 text-xs space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="font-semibold text-neutral-300 uppercase tracking-wider text-[11px]">Filter Jobs</div>
          {/* Quick presets */}
          <div className="flex flex-wrap items-center gap-1.5 whitespace-nowrap">
            <button
              type="button"
              onClick={() => updateFilters({ kind: null })}
              className={`rounded px-2 py-1 text-[11px] font-medium transition-colors ${
                kind === ""
                  ? "bg-neutral-700 text-neutral-100"
                  : "bg-neutral-800 text-neutral-400 hover:bg-neutral-750 hover:text-neutral-200"
              }`}
            >
              All Types
            </button>
            <button
              type="button"
              onClick={() => updateFilters({ kind: "FULL_SCAN" })}
              className={`rounded px-2 py-1 text-[11px] font-medium transition-colors ${
                kind === "FULL_SCAN"
                  ? "bg-indigo-900 text-indigo-200 border border-indigo-700"
                  : "bg-neutral-800 text-neutral-400 hover:bg-neutral-750 hover:text-neutral-200"
              }`}
            >
              Full Scans
            </button>
            <button
              type="button"
              onClick={() => updateFilters({ kind: "INCREMENTAL" })}
              className={`rounded px-2 py-1 text-[11px] font-medium transition-colors ${
                kind === "INCREMENTAL"
                  ? "bg-amber-900 text-amber-200 border border-amber-700"
                  : "bg-neutral-800 text-neutral-400 hover:bg-neutral-750 hover:text-neutral-200"
              }`}
            >
              Incremental
            </button>
            <button
              type="button"
              onClick={() => updateFilters({ kind: "WATCH" })}
              className={`rounded px-2 py-1 text-[11px] font-medium transition-colors ${
                kind === "WATCH"
                  ? "bg-purple-900 text-purple-300 border border-purple-700"
                  : "bg-neutral-800 text-neutral-400 hover:bg-neutral-750 hover:text-neutral-200"
              }`}
            >
              Watchers
            </button>
            <button
              type="button"
              onClick={() => updateFilters({ kind: "TAG_SUGGESTIONS" })}
              className={`rounded px-2 py-1 text-[11px] font-medium transition-colors ${
                kind === "TAG_SUGGESTIONS"
                  ? "bg-teal-900 text-teal-200 border border-teal-700"
                  : "bg-neutral-800 text-neutral-400 hover:bg-neutral-750 hover:text-neutral-200"
              }`}
            >
              Suggestions
            </button>
          </div>
        </div>

        <div className="flex flex-wrap gap-4 items-center pt-1 border-t border-neutral-800/60">
          <div>
            <label htmlFor="kind-filter" className="block text-neutral-400 mb-1">Scan Kind</label>
            <select
              id="kind-filter"
              value={kind}
              onChange={(e) => updateFilters({ kind: e.target.value })}
              className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500 min-w-[140px]"
            >
              <option value="">All Kinds</option>
              <option value="FULL_SCAN">FULL_SCAN</option>
              <option value="INCREMENTAL">INCREMENTAL</option>
              <option value="WATCH">WATCH</option>
              <option value="TAG_SUGGESTIONS">SUGGESTIONS</option>
              <option value="CAPTURE_TZ_BACKFILL">CAPTURE_TZ_BACKFILL</option>
            </select>
          </div>

          <div>
            <label htmlFor="state-filter" className="block text-neutral-400 mb-1">State</label>
            <select
              id="state-filter"
              value={state}
              onChange={(e) => updateFilters({ state: e.target.value })}
              className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1.5 text-neutral-200 focus:outline-none focus:border-neutral-500 min-w-[140px]"
            >
              <option value="">All States</option>
              <option value="RUNNING">RUNNING</option>
              <option value="COMPLETED">COMPLETED</option>
              <option value="FAILED">FAILED</option>
              <option value="CANCELLED">CANCELLED</option>
            </select>
          </div>
        </div>
      </div>

      {isLoading ? (
        <div className="p-6 text-neutral-400">Loading scan jobs history…</div>
      ) : isError ? (
        <div className="p-6 text-red-400">Failed to load scan jobs: {errorMessage(error)}</div>
      ) : jobs.length === 0 ? (
        <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-8 text-center text-neutral-500">
          No scan jobs found.
        </div>
      ) : (
        <>
          <div className="rounded-lg border border-neutral-800 overflow-x-auto">
            <table className="w-full min-w-[1200px] text-left text-sm">
              <thead className="border-b border-neutral-800 bg-neutral-900/60 text-neutral-400 text-xs">
                <tr>
                  <th className="py-2.5 px-4 font-semibold">Job ID</th>
                  <th className="py-2.5 px-4 font-semibold">Kind</th>
                  <th className="py-2.5 px-4 font-semibold">State</th>
                  <th className="py-2.5 px-4 font-semibold">Location</th>
                  <th className="py-2.5 px-4 font-semibold">Started</th>
                  <th className="py-2.5 px-4 font-semibold">Finished</th>
                  <th className="py-2.5 px-4 font-semibold text-right">Files Seen</th>
                  <th className="py-2.5 px-4 font-semibold text-right">Files Hashed</th>
                  <th className="py-2.5 px-4 font-semibold text-right">Duplicates</th>
                  <th className="py-2.5 px-4 font-semibold text-right">Failed</th>
                  <th className="py-2.5 px-4 font-semibold text-right">Edges Created</th>
                  <th className="py-2.5 px-4 font-semibold">Error / Details</th>
                  <th className="py-2.5 px-4 font-semibold text-right">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-neutral-900">
                {jobs.map((j) => {
                  const stateDisplay = getJobStateDisplay(j);
                  return (
                    <tr key={j.id} className="hover:bg-neutral-900/50 text-xs">
                      <td className="py-2.5 px-4 font-mono font-medium text-neutral-300">#{j.id}</td>
                      <td className="py-2.5 px-4">
                        <span className={`inline-block rounded px-2 py-0.5 font-mono text-[11px] border ${kindBadge[j.kind] || "bg-neutral-800 text-neutral-300"}`}>
                          {j.kind}
                        </span>
                      </td>
                      <td className="py-2.5 px-4">
                        <span
                          title={stateDisplay.title}
                          className={`inline-block rounded px-2 py-0.5 font-mono text-[11px] border ${stateDisplay.badgeClass}`}
                        >
                          {stateDisplay.label}
                        </span>
                      </td>
                      <td className="py-2.5 px-4 text-neutral-300">
                        {j.storageLocationId === undefined
                          ? "—"
                          : locationNames.get(j.storageLocationId) ?? `#${j.storageLocationId}`}
                      </td>
                      <td className="py-2.5 px-4 whitespace-nowrap text-neutral-400">{formatUnixTime(j.startedAt)}</td>
                      <td className="py-2.5 px-4 whitespace-nowrap text-neutral-400">
                        {j.finishedAt && j.startedAt ? (
                          <>
                            {formatUnixTime(j.finishedAt)}
                            <span className="ml-1 text-neutral-500">({formatElapsed(j.finishedAt - j.startedAt)})</span>
                          </>
                        ) : j.state === "RUNNING" ? (
                          <span title={`Last progress ${formatUnixTime(j.updatedAt)}`}>Running</span>
                        ) : (
                          "—"
                        )}
                      </td>
                      <td className="py-2.5 px-4 text-right font-mono text-neutral-300">{j.filesSeen.toLocaleString()}</td>
                      <td className="py-2.5 px-4 text-right font-mono text-neutral-300">{j.filesHashed.toLocaleString()}</td>
                      <td className="py-2.5 px-4 text-right font-mono text-neutral-300">{j.filesDuplicate.toLocaleString()}</td>
                      <td className="py-2.5 px-4 text-right font-mono text-red-400">{j.filesFailed > 0 ? j.filesFailed.toLocaleString() : "0"}</td>
                      <td className="py-2.5 px-4 text-right font-mono text-emerald-400">{j.edgesCreated.toLocaleString()}</td>
                      <td className="py-2.5 px-4 font-mono text-red-400 max-w-xs truncate">
                        {j.lastError || "—"}
                      </td>
                      <td className="py-2.5 px-4 text-right whitespace-nowrap">
                        {(() => {
                          const href = jobAssetsHref(j);
                          return (
                            <div className="inline-flex items-center justify-end gap-2">
                              {href ? (
                                <Link
                                  to={href}
                                  className="text-[11px] font-medium text-indigo-400 hover:text-indigo-300 hover:underline"
                                >
                                  Show assets
                                </Link>
                              ) : null}
                              {/* A tag suggestion or capture-time backfill job is not a scan: it cannot be cancelled here. */}
                              {j.state === "RUNNING" && j.kind !== "TAG_SUGGESTIONS" && j.kind !== "CAPTURE_TZ_BACKFILL" ? (
                                <button
                                  type="button"
                                  disabled={cancelMutation.isPending}
                                  onClick={() => openCancelDialog(j)}
                                  aria-label={`Cancel job #${j.id}`}
                                  className="rounded bg-red-950/60 border border-red-800/80 px-2.5 py-1 text-[11px] font-medium text-red-300 hover:bg-red-900/80 disabled:opacity-50 transition-colors"
                                  title="Cancel this running scan job"
                                >
                                  {cancelMutation.isPending && cancelTarget?.id === j.id ? "Cancelling…" : "Cancel"}
                                </button>
                              ) : !href ? (
                                <span className="text-neutral-600">—</span>
                              ) : null}
                            </div>
                          );
                        })()}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          {/* PAGINATION CONTROLS */}
          <div className="flex items-center justify-between pt-2 text-xs text-neutral-400">
            <div>
              Showing {Math.min(offset + 1, total)} to {Math.min(offset + jobs.length, total)} of {total} jobs
            </div>
            <div className="flex items-center space-x-2">
              <button
                aria-label="Previous page"
                disabled={page <= 1}
                onClick={() => handlePageChange(page - 1)}
                className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800"
              >
                Previous
              </button>
              <span className="px-2 font-mono">
                Page {page} of {totalPages}
              </span>
              <button
                aria-label="Next page"
                disabled={page >= totalPages}
                onClick={() => handlePageChange(page + 1)}
                className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800"
              >
                Next
              </button>
            </div>
          </div>
        </>
      )}

      {cancelTarget && (
        <ConfirmDialog
          titleId="cancel-job-title"
          title="Cancel Scan Job"
          body={
            <>
              Stop scan job <strong className="text-amber-300">#{cancelTarget.id}</strong> ({cancelTarget.kind})? Files it
              has already indexed stay indexed, but the job can&apos;t be resumed: files it hasn&apos;t reached yet are only
              picked up by the next scan.
            </>
          }
          confirmLabel="Cancel Job"
          pendingLabel="Cancelling…"
          isPending={cancelMutation.isPending}
          error={cancelMutation.isError ? cancelMutation.error : undefined}
          errorLabel="Failed to cancel"
          onConfirm={() => {
            cancelMutation.mutate(cancelTarget.id, { onSuccess: () => setCancelTarget(null) });
          }}
          onCancel={closeCancelDialog}
        />
      )}
    </div>
  );
}
