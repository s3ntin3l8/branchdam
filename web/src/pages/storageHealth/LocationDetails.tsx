import { useId, useState } from "react";
import { Link } from "react-router";
import { useStorageLocationStats } from "../../hooks/queries";
import type {
  StorageLocationHealth,
  StorageLocationKindStats,
  StorageLocationMediaKind,
  StorageLocationStats,
} from "../../api/types";
import { formatBytes } from "../../lib/formatBytes";
import Dialog from "../../components/Dialog";
import { PruneControl } from "./PruneControl";
import { StorageLocationEditForm } from "./StorageLocationEditForm";
import { formatRelativeTime } from "./format";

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

export function LocationGaugeCard({ loc }: { loc: StorageLocationHealth }) {
  const percentUsed = loc.totalBytes > 0 ? Math.min(100, Math.round((loc.usedBytes / loc.totalBytes) * 100)) : 0;
  const [editing, setEditing] = useState(false);
  const [detailsOpen, setDetailsOpen] = useState(false);
  const showCapacity = !loc.isVirtual && !loc.isDegraded;
  const droppedEvents = loc.watcherDroppedEvents ?? 0;
  const unwatched = loc.unwatchedDirectories ?? 0;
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

      {loc.watch && unwatched > 0 && (
        <div className={`${locationWarningClass} p-3 text-xs`}>
          <p className="font-semibold">
            {unwatched.toLocaleString()} {unwatched === 1 ? "directory" : "directories"} not watched (raise
            fs.inotify.max_user_watches)
          </p>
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
