import { useSmartSearchStatus } from "../../hooks/queries";

// The smart search status card, next to the registry-rendered "Smart search"
// settings group (docs/smart-search.md): whether it is on, whether the
// engine answers, which CLIP model, and how far the index is.
export default function SmartSearchStatusCard() {
  // Poll: the worker sends no SSE as it indexes, so the indexed / to do /
  // failed counts would otherwise stand still for a whole (re)index.
  const { data: status, isLoading, isError } = useSmartSearchStatus({ refetchInterval: 5_000 });

  let engine = "Off";
  let engineClass = "text-neutral-400";
  if (status?.enabled) {
    if (!status.configured) {
      engine = "Not configured (no ML service URL)";
      engineClass = "text-amber-300";
    } else if (status.reachable) {
      engine = "Reachable";
      engineClass = "text-emerald-300";
    } else {
      engine = "Unreachable";
      engineClass = "text-red-300";
    }
  }

  return (
    <section
      className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4"
      aria-labelledby="smart-search-status-heading"
    >
      <h3 id="smart-search-status-heading" className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">
        Smart search status
      </h3>
      {isLoading ? (
        <p className="text-sm text-neutral-400">Loading…</p>
      ) : isError || !status ? (
        <p role="alert" className="text-sm text-red-400">
          Could not load the smart search status.
        </p>
      ) : (
        <div className="space-y-3 text-sm">
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">
            <dt className="text-neutral-400">Enabled</dt>
            <dd className="text-neutral-200">{status.enabled ? "Yes" : "No"}</dd>
            <dt className="text-neutral-400">Engine</dt>
            <dd className={engineClass}>{engine}</dd>
            <dt className="text-neutral-400">Model</dt>
            <dd className="text-neutral-200">{status.model || "—"}</dd>
            <dt className="text-neutral-400">Index</dt>
            <dd className="text-neutral-200">
              {status.indexed} indexed · {status.backlog} to do · {status.failed} failed · {status.skipped} skipped
            </dd>
          </dl>
          {status.enabled && status.configured && status.reindexing && (
            <p role="status" className="rounded border border-amber-800 bg-amber-950 px-3 py-2 text-xs text-amber-300">
              Loading the index for this model. Searches answer once it is loaded.
            </p>
          )}
        </div>
      )}
    </section>
  );
}
