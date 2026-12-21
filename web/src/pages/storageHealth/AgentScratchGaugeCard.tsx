import { useState } from "react";
import { useDeleteAgentTelemetry } from "../../hooks/queries";
import type { AgentScratchHealth } from "../../api/types";
import { formatBytes } from "../../lib/formatBytes";
import ConfirmDialog from "../../components/ConfirmDialog";
import { formatDuration, formatRelativeTime } from "./format";

export function AgentScratchGaugeCard({ agent }: { agent: AgentScratchHealth }) {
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
