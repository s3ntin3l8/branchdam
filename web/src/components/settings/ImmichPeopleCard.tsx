import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "../../api/client";
import type { ImmichPeopleStatus } from "../../api/types";
import { useMe } from "../../hooks/queries/users";

const QUERY_KEY = ["immich-people-status"];

function LastResult({ status }: { status: ImmichPeopleStatus }) {
  if (status.running) return <p className="text-neutral-300">Sync running…</p>;
  if (status.lastError) return <p className="break-words text-red-400">{status.lastError}</p>;
  if (!status.lastFinishedAt) return <p className="text-neutral-300">Never synced</p>;
  return (
    <p className="text-neutral-300">
      Last synced {new Date(status.lastFinishedAt * 1000).toLocaleString()}: {status.imported}{" "}
      {status.imported === 1 ? "person" : "people"}, {status.unmatched} unmatched
    </p>
  );
}

// ImmichPeopleCard shows the last Immich people import and starts one. Both
// routes are admin-only, so it renders nothing for anyone else.
export function ImmichPeopleCard() {
  const isAdmin = Boolean(useMe().data?.isAdmin);
  const queryClient = useQueryClient();
  const status = useQuery({ queryKey: QUERY_KEY, queryFn: api.immichPeopleStatus, enabled: isAdmin });
  const sync = useMutation({
    mutationFn: () => api.syncImmichPeople(),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: QUERY_KEY }),
  });
  if (!isAdmin) return null;

  const { data } = status;
  return (
    <section
      aria-labelledby="immich-people-heading"
      className="mb-4 rounded-lg border border-neutral-800 bg-neutral-900/50 p-4"
    >
      <h3 id="immich-people-heading" className="mb-2 text-sm font-semibold uppercase tracking-wider text-neutral-400">
        Immich people
      </h3>
      <p className="mb-3 text-xs text-neutral-500">
        Names of recognised people are imported from Immich every six hours.
      </p>
      <div aria-live="polite" aria-atomic="true" className="mb-3 text-sm">
        {status.isPending && (
          <p data-testid="immich-people-loading" className="text-neutral-500">
            Loading status…
          </p>
        )}
        {data && <LastResult status={data} />}
        {data && !data.configured && <p className="mt-1 text-neutral-500">Immich is not configured</p>}
        {status.isError && <p className="text-red-400">{status.error.message}</p>}
      </div>
      <button
        type="button"
        onClick={() => sync.mutate()}
        disabled={!data?.configured || data.running || sync.isPending}
        className="rounded border border-neutral-700 px-3 py-1.5 text-xs text-neutral-300 hover:border-neutral-500 disabled:opacity-50"
      >
        Sync people now
      </button>
      {sync.isError && (
        <p role="alert" className="mt-3 text-sm text-red-400">
          {sync.error instanceof ApiError && sync.error.status === 503
            ? "Immich is not configured"
            : sync.error.message}
        </p>
      )}
    </section>
  );
}
