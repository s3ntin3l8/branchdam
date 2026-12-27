import { useRef, useState } from "react";
import { Link, useLocation, useNavigate, useParams } from "react-router";
import type { FaceAppearance } from "../api/types";
import { FaceCrop, NameEditor, PersonPickerDialog, Toast } from "../components/faces";
import { faceTimeRange, personLabel } from "../lib/faceFormat";
import { useConfirmFace, useFaceCluster, useFaceClusters, useMoveFace, useNameFaceCluster, useRejectFace, useReviewFacesBulk } from "../hooks/queries";
import { useListScroll } from "../hooks/useListScroll";
import { usePageParam } from "../hooks/usePageParam";
import { errorMessage } from "../lib/errorMessage";

// One person's faces (/people/:id): each clip they appear in, with what to
// do when face recognition got it wrong.
// The most faces the API returns per request.
export const APPEARANCES_PAGE_SIZE = 200;

export default function PersonPage() {
  const id = Number(useParams().id);
  const location = useLocation();
  const navigate = useNavigate();
  // The page is in the URL, so Back from an asset returns to it. A merge
  // navigates to the surviving id without it: that starts on the first page.
  const [page, setPage] = usePageParam();
  const offset = (page - 1) * APPEARANCES_PAGE_SIZE;
  const { data: fetched, isLoading, isError, error, isFetching, isPlaceholderData } = useFaceCluster(id, APPEARANCES_PAGE_SIZE, offset);
  // keepPreviousData holds the last page while the next loads; never show
  // another person's faces under this one's id.
  const data = fetched?.cluster.id === id ? fetched : undefined;
  const named = useFaceClusters({ named: "yes", minAppearances: 0, limit: 200 });
  const rename = useNameFaceCluster();
  const bulk = useReviewFacesBulk();
  const [editing, setEditing] = useState(false);
  // A merge from the People page lands here with its toast in the router state.
  const [toast, setToast] = useState<string>(() => (location.state as { toast?: string } | null)?.toast ?? "");
  const pageRef = useRef<HTMLDivElement>(null);
  // Not while the previous page's faces stand in for the ones being loaded.
  useListScroll(pageRef, { grid: false, ready: !!data?.appearances.length && !isPlaceholderData });

  if (isLoading || (!data && !isError && isFetching)) return <div className="p-6 text-neutral-400">Loading person…</div>;
  if (isError || !data) {
    return (
      <div className="space-y-2 p-6">
        {(error as { status?: number } | null)?.status === 404 ? (
          // Rejecting or moving a person's last face removes them.
          <p className="text-neutral-400">This person no longer exists: they have no faces left, or were forgotten.</p>
        ) : (
          <p role="alert" className="text-red-400">
            Could not load this person.
          </p>
        )}
        <Link to="/people" className="text-sm text-indigo-400 hover:underline">
          Back to People
        </Link>
      </div>
    );
  }
  const { cluster, appearances } = data;
  const proposedIds =
    cluster.review > 0 ? appearances.filter((a) => a.state === "NEEDS_REVIEW").map((a) => a.id) : [];
  const label = personLabel(cluster.name);
  // Every listed face: the assigned ones (count) and the proposals (review).
  const total = cluster.count + cluster.review;
  // Paged against the real total, not a full-page guess: a person with
  // exactly one page plus one face would otherwise offer a Next that lands on
  // an empty page. The range end is clamped because keepPreviousData can hold
  // the previous page's rows while `offset` already points at the next one.
  const hasMore = offset + appearances.length < total;
  const shownEnd = Math.min(total, offset + appearances.length);

  const save = (name: string) => {
    rename.mutate(
      { id: cluster.id, name },
      {
        onSuccess: (res) => {
          setEditing(false);
          if (res && res.id !== cluster.id) {
            setToast(`Merged into ${name}`);
            void navigate(`/people/${res.id}`, { replace: true, state: { toast: `Merged into ${name}` } });
          }
        },
      },
    );
  };

  const confirmAllProposed = () => {
    bulk.mutate(
      { ids: proposedIds, action: "confirm" },
      {
        onSuccess: (res) => {
          const skipped = res?.skipped?.length ?? 0;
          setToast(
            `${res?.done ?? 0} confirmed` +
              (skipped > 0 ? `, ${skipped} skipped (no longer awaiting review)` : ""),
          );
        },
      },
    );
  };

  return (
    <div ref={pageRef} className="p-6 space-y-6">
      <Link to="/people" className="text-sm text-indigo-400 hover:underline">
        ← People
      </Link>
      <div className="flex flex-wrap items-center gap-4">
        <FaceCrop appearanceId={cluster.coverAppearanceId} className="h-16 w-16" />
        <div className="min-w-44 flex-1 space-y-1">
          {editing ? (
            <NameEditor
              label={`Name for ${label}`}
              current={cluster.name}
              pending={rename.isPending}
              onSave={save}
              onCancel={() => setEditing(false)}
            />
          ) : (
            <div className="flex items-center gap-2">
              <h1 className={`truncate text-xl font-semibold ${cluster.name ? "text-neutral-100" : "text-neutral-400 italic"}`}>
                {label}
              </h1>
              <button
                type="button"
                onClick={() => setEditing(true)}
                className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-xs text-neutral-300 hover:bg-neutral-700"
              >
                Rename
              </button>
            </div>
          )}
          <p className="text-sm text-neutral-400">
            {cluster.count} face{cluster.count === 1 ? "" : "s"}
            {cluster.review > 0 && ` · ${cluster.review} to review`}
            {cluster.hidden && " · Hidden"}
          </p>
          {rename.isError && (
            <p role="alert" className="text-xs text-red-400">
              Could not rename: {errorMessage(rename.error)}
            </p>
          )}
          {bulk.isError && (
            <p role="alert" className="text-xs text-red-400">
              Could not confirm proposed faces: {errorMessage(bulk.error)}
            </p>
          )}
        </div>
        {proposedIds.length > 0 && (
          <button
            type="button"
            disabled={bulk.isPending}
            onClick={confirmAllProposed}
            className="rounded bg-emerald-700 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-600 disabled:opacity-50"
          >
            Confirm all proposed ({proposedIds.length})
          </button>
        )}
      </div>

      {toast && <Toast message={toast} onDismiss={() => setToast("")} />}

      {appearances.length === 0 && offset > 0 ? (
        // Faces rejected or moved off the last page leave it empty while the
        // earlier pages still hold this person's faces.
        <p className="text-neutral-400">No faces on this page. Go back to the previous page.</p>
      ) : appearances.length === 0 ? (
        <p className="text-neutral-400">No faces left for this person.</p>
      ) : (
        <ul className={`grid grid-cols-[repeat(auto-fill,minmax(11rem,1fr))] gap-4 ${isFetching && isPlaceholderData ? "opacity-70" : ""}`}>
          {appearances.map((a) => (
            <AppearanceCard
              key={a.id}
              appearance={a}
              clusterId={cluster.id}
              named={named.data?.clusters ?? []}
            />
          ))}
        </ul>
      )}

      {(offset > 0 || hasMore) && (
        <div className="flex items-center justify-between border-t border-neutral-800 pt-4 text-xs text-neutral-400">
          <div>
            {shownEnd > offset ? `Showing ${offset + 1}–${shownEnd} of ${total}` : `${total} face${total === 1 ? "" : "s"} in all`}
          </div>
          <div className="flex items-center space-x-2">
            <button
              type="button"
              aria-label="Previous page"
              disabled={offset === 0 || (isFetching && isPlaceholderData)}
              onClick={() => setPage(page - 1)}
              className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800"
            >
              Previous
            </button>
            <button
              type="button"
              aria-label="Next page"
              disabled={!hasMore || (isFetching && isPlaceholderData)}
              onClick={() => setPage(page + 1)}
              className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800"
            >
              Next
            </button>
          </div>
        </div>
      )}
    </div>
  );
}

function AppearanceCard({
  appearance: a,
  clusterId,
  named,
}: {
  appearance: FaceAppearance;
  clusterId: number;
  named: import("../api/types").FaceCluster[];
}) {
  const confirm = useConfirmFace();
  const reject = useRejectFace();
  const move = useMoveFace();
  const [moving, setMoving] = useState(false);
  const pending = confirm.isPending || reject.isPending;
  const range = faceTimeRange(a.firstMs, a.lastMs);
  // The player has no start-time parameter, so the link opens the asset.
  const href = `/assets/${a.assetId}`;
  return (
    <li className="flex flex-col gap-2 rounded-lg border border-neutral-800 bg-neutral-900 p-3" data-testid={`appearance-${a.id}`}>
      <Link to={href} aria-label={`Open ${a.fileName}`}>
        <FaceCrop appearanceId={a.id} className="aspect-square h-auto w-full" />
      </Link>
      <Link to={href} className="truncate text-sm text-indigo-400 hover:underline" title={a.fileName}>
        {a.fileName}
      </Link>
      <p className="text-xs text-neutral-400">
        {range && <span>{range}</span>}
        {range && a.state === "NEEDS_REVIEW" && " · "}
        {a.state === "NEEDS_REVIEW" && <span className="text-amber-300">Proposed ({Math.round(a.similarity * 100)}%)</span>}
      </p>
      <div className="mt-auto flex flex-wrap gap-1.5 text-xs">
        {a.state === "NEEDS_REVIEW" && (
          <button
            type="button"
            disabled={pending}
            onClick={() => confirm.mutate(a.id)}
            aria-label={`Confirm (${a.fileName})`}
            className="rounded bg-emerald-700 px-2 py-1 text-white hover:bg-emerald-600 disabled:opacity-50"
          >
            Confirm
          </button>
        )}
        <button
          type="button"
          disabled={pending}
          onClick={() => reject.mutate(a.id)}
          aria-label={`Not this person (${a.fileName})`}
          className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
        >
          Not this person
        </button>
        <button
          type="button"
          onClick={() => setMoving(true)}
          aria-label={`Move to… (${a.fileName})`}
          className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-neutral-300 hover:bg-neutral-700"
        >
          Move to…
        </button>
      </div>
      {(confirm.isError || reject.isError || move.isError) && (
        <p role="alert" className="text-xs text-red-400">
          {errorMessage(confirm.error ?? reject.error ?? move.error)}
        </p>
      )}
      {moving && (
        <PersonPickerDialog
          title="Move this face to…"
          people={named}
          exclude={clusterId}
          confirmLabel="Move"
          pending={move.isPending}
          error={move.isError ? move.error : undefined}
          onClose={() => setMoving(false)}
          onPick={(target) => move.mutate({ id: a.id, clusterId: target.id }, { onSuccess: () => setMoving(false) })}
        />
      )}
    </li>
  );
}
