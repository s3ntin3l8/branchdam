import { Link } from "react-router";
import { useMutation } from "@tanstack/react-query";
import { api } from "../../api/client";


export function CaptureTimezoneBackfillCard() {
  const run = useMutation({ mutationFn: () => api.runCaptureTimezoneBackfill() });
  return (
    <div className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4">
      <h3 className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">Capture-time zone backfill</h3>
      <p className="mb-3 text-xs text-neutral-500">
        Re-read every capture time that carries no zone in the zone it was taken in: the asset&apos;s own GPS position
        first, then its camera&apos;s time zone, then the zone of geotagged files shot around the same time, then the default time zone. Runs in the background and is listed under
        Ingest Jobs; running it again changes nothing that is already right.
      </p>
      <button
        type="button"
        onClick={() => run.mutate()}
        disabled={run.isPending}
        className="rounded border border-neutral-700 px-3 py-1.5 text-xs text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
      >
        {run.isPending ? "Starting backfill…" : "Run capture-time backfill"}
      </button>
      <div aria-live="polite" aria-atomic="true" className="text-sm text-neutral-300">
        {run.data && (
          <p className="mt-3">
            Started job #{run.data.jobId}.{" "}
            <Link to="/jobs" className="text-indigo-400 hover:text-indigo-300">
              Open Ingest Jobs
            </Link>
          </p>
        )}
      </div>
      {run.isError && <p role="alert" className="mt-3 text-sm text-red-400">{run.error.message}</p>}
    </div>
  );
}
