import { useState } from "react";
import { usePruneCache } from "../../hooks/queries";
import type { PruneCandidate } from "../../api/types";
import { formatBytes } from "../../lib/formatBytes";
import { errorMessage } from "../../lib/errorMessage";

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
export function PruneControl({ locationId }: { locationId: number }) {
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
    const gone = result.filter((c) => c.gone).length;
    const failed = result.length - purged - gone;
    return (
      <div className="rounded bg-neutral-800/50 p-3 text-xs text-neutral-300 border border-neutral-700">
        <p>
          Purged {purged} file{purged === 1 ? "" : "s"}
          {gone > 0 ? `, ${gone} already gone` : ""}
          {failed > 0 ? `, ${failed} failed` : ""}.
        </p>
        {failed > 0 && (
          <ul className="mt-1 space-y-0.5 text-red-400">
            {result
              .filter((c) => !c.purged && !c.gone)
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
          <p className="text-red-400">Purge failed: {errorMessage(pruneCache.error)}</p>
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
        <p className="mb-1 text-xs text-red-400">Plan failed: {errorMessage(pruneCache.error)}</p>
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
