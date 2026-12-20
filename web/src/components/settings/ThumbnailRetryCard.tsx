import { useMutation } from "@tanstack/react-query";
import { api } from "../../api/client";


export function ThumbnailRetryCard() {
  const retry = useMutation({ mutationFn: () => api.retryFailedThumbnails() });
  const requeued = retry.data?.requeued;

  return (
    <div className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4">
      <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">Thumbnail recovery</h3>
      <p className="mb-3 text-xs text-neutral-500">
        Queue failed and unsupported thumbnails for another generation attempt.
      </p>
      <button
        type="button"
        onClick={() => retry.mutate()}
        disabled={retry.isPending}
        className="rounded border border-neutral-700 px-3 py-1.5 text-xs text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
      >
        {retry.isPending ? "Queueing thumbnails…" : "Retry failed thumbnails"}
      </button>
      <div aria-live="polite" aria-atomic="true" className="text-sm text-neutral-300">
        {requeued !== undefined && (
          <p className="mt-3">
            {requeued === 0
              ? "No thumbnails eligible for retry."
              : `Queued ${requeued} ${requeued === 1 ? "thumbnail" : "thumbnails"} for retry.`}
          </p>
        )}
      </div>
      {retry.isError && <p role="alert" className="mt-3 text-sm text-red-400">{retry.error.message}</p>}
    </div>
  );
}
