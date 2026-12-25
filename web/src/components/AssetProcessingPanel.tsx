import { useAssetProcessingFailures, useMe, useRetryProcessing } from "../hooks/queries";
import { PROCESSING_WORKER_LABELS } from "../lib/processing";
import { errorMessage } from "../lib/errorMessage";

// This asset's failed background steps, with a retry for each. Admin only
// (as are the routes), and absent when nothing failed.
export default function AssetProcessingPanel({ assetId }: { assetId: number }) {
  const { data: me } = useMe();
  const isAdmin = Boolean(me?.isAdmin);
  const { data, isError } = useAssetProcessingFailures(assetId, isAdmin);
  const retry = useRetryProcessing();

  if (!isAdmin) return null;
  const items = data?.items ?? [];
  // The confirmation outlives the last row (a retried thumbnail leaves the list).
  if (!isError && items.length === 0 && !retry.isSuccess) return null;

  return (
    <section aria-labelledby="asset-processing-heading">
      <h2 id="asset-processing-heading" className="mb-2 text-sm font-medium text-neutral-400">
        Failed processing steps
      </h2>
      {isError && items.length === 0 && (
        <p role="alert" className="text-sm text-red-400">
          Couldn't load processing failures.
        </p>
      )}
      {items.length > 0 && (
        <ul className="divide-y divide-neutral-800 rounded border border-neutral-800 px-3 text-sm">
          {items.map((item) => (
            <li key={item.worker} className="flex items-start justify-between gap-4 py-2">
              <div className="min-w-0">
                <p className="font-medium text-neutral-200">{PROCESSING_WORKER_LABELS[item.worker]}</p>
                <p className="break-words text-xs text-red-400">{item.error}</p>
                <p className="text-xs text-neutral-400">
                  {item.attempts === 0 ? "Queued" : `Attempts: ${item.attempts}`}
                  {item.lastAttemptAt !== null && ` · Last attempt: ${new Date(item.lastAttemptAt * 1000).toLocaleString()}`}
                </p>
              </div>
              <button
                type="button"
                aria-label={`Retry ${PROCESSING_WORKER_LABELS[item.worker]}`}
                onClick={() => retry.mutate({ worker: item.worker, assetId })}
                disabled={retry.isPending}
                className="shrink-0 rounded border border-neutral-700 bg-neutral-900 px-3 py-1 text-xs text-neutral-200 hover:bg-neutral-800 disabled:opacity-50"
              >
                {retry.isPending && retry.variables?.worker === item.worker ? "Retrying…" : "Retry"}
              </button>
            </li>
          ))}
        </ul>
      )}
      {retry.isSuccess && (
        <p role="status" className="mt-2 text-xs text-neutral-400">
          Re-queued {retry.data.requeued} item{retry.data.requeued === 1 ? "" : "s"}.
        </p>
      )}
      {retry.isError && (
        <p role="alert" className="mt-2 text-xs text-red-400">
          Retry failed: {errorMessage(retry.error)}
        </p>
      )}
    </section>
  );
}
