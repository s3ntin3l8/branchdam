import { useState } from "react";
import { Link, useNavigate } from "react-router";
import type { FaceCluster } from "../api/types";
import ConfirmDialog from "../components/ConfirmDialog";
import { FaceCrop, NameEditor, PersonPickerDialog, Toast } from "../components/faces";
import { personLabel } from "../lib/faceFormat";
import {
  useFaceClusters,
  useForgetFaceCluster,
  useMergeFaceCluster,
  useNameFaceCluster,
  useSetFaceClusterHidden,
} from "../hooks/queries";
import { errorMessage } from "../lib/errorMessage";

// The People page (docs/people.md): everyone face recognition has grouped,
// named people first (by name), then unnamed groups by size. Unnamed groups
// with a single face are left out server-side (minAppearances, default 2)
// unless "Show people seen once" is on; the server counts the ones it left
// out (belowMinAppearances) so the page never looks empty while faces exist.
export default function PeoplePage() {
  const [showHidden, setShowHidden] = useState(false);
  const [showSeenOnce, setShowSeenOnce] = useState(false);
  const visible = useFaceClusters(showSeenOnce ? { minAppearances: 1, limit: 200 } : { limit: 200 });
  // hidden=true lists only the hidden people, so they are a second list.
  // The hidden list follows the same threshold, so a person seen once who was
  // hidden while "Show people seen once" was on can be found and unhidden.
  const hidden = useFaceClusters(
    showSeenOnce ? { hidden: true, minAppearances: 1, limit: 200 } : { hidden: true, limit: 200 },
    { enabled: showHidden },
  );
  const named = useFaceClusters({ named: "yes", minAppearances: 0, limit: 200 });
  const [toast, setToast] = useState<PeopleToast | null>(null);
  const unhide = useSetFaceClusterHidden();
  const showToast = (message: string) => setToast({ message });
  // The status line's "Unhide" undoes the hide it reports.
  const undoHide = (id: number) =>
    unhide.mutate(
      { id, hidden: false },
      {
        onSuccess: () => setToast(null),
        onError: (err) => setToast({ message: `Could not unhide: ${errorMessage(err)}`, tone: "error" }),
      },
    );

  const clusters = [...(visible.data?.clusters ?? []), ...(showHidden ? (hidden.data?.clusters ?? []) : [])];
  // People seen once that the lists leave out; hidden ones count once "Show
  // hidden" is on, so a hidden person seen once can always be reached.
  const seenOnce = visible.data?.belowMinAppearances ?? 0;
  const seenOnceAll = seenOnce + (showHidden ? (hidden.data?.belowMinAppearances ?? 0) : 0);
  const loading = visible.isLoading || (showHidden && hidden.isLoading);
  const hiddenFailed = showHidden && hidden.isError;

  return (
    <div className="p-6 space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold text-neutral-100">People</h1>
          <p className="text-sm text-neutral-400">Faces recognised in your footage, grouped by person.</p>
        </div>
        <div className="flex flex-wrap items-center gap-4">
          {(showSeenOnce || seenOnceAll > 0) && (
            <label className="flex items-center gap-2 text-sm text-neutral-300">
              <input
                type="checkbox"
                checked={showSeenOnce}
                onChange={(e) => setShowSeenOnce(e.target.checked)}
                className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
              />
              Show people seen once{!showSeenOnce && ` (${seenOnceAll})`}
            </label>
          )}
          <label className="flex items-center gap-2 text-sm text-neutral-300">
            <input
              type="checkbox"
              checked={showHidden}
              onChange={(e) => setShowHidden(e.target.checked)}
              className="rounded border-neutral-700 bg-neutral-800 text-indigo-500 focus:ring-0"
            />
            Show hidden
          </label>
        </div>
      </div>

      {toast && (
        <Toast
          message={toast.message}
          tone={toast.tone}
          onDismiss={() => setToast(null)}
          action={
            toast.hiddenId
              ? { label: "Unhide", disabled: unhide.isPending, onClick: () => undoHide(toast.hiddenId!) }
              : undefined
          }
        />
      )}

      {hiddenFailed && (
        <p role="alert" className="text-red-400">
          Could not load hidden people.
        </p>
      )}

      {loading ? (
        <p className="text-neutral-400">Loading people…</p>
      ) : visible.isError ? (
        <p role="alert" className="text-red-400">
          Could not load people.
        </p>
      ) : clusters.length === 0 && seenOnceAll > 0 ? (
        <p className="text-neutral-400">
          No people to show yet. {seenOnceAll === 1 ? "1 person" : `${seenOnceAll} people`} seen only once{" "}
          {seenOnceAll === 1 ? "isn't" : "aren't"} listed.{" "}
          <button type="button" onClick={() => setShowSeenOnce(true)} className="text-indigo-400 hover:underline">
            Show them
          </button>
        </p>
      ) : clusters.length === 0 ? (
        <p className="text-neutral-400">No people yet. Faces appear here once footage has been scanned.</p>
      ) : (
        <ul className="grid grid-cols-[repeat(auto-fill,minmax(11rem,1fr))] gap-4">
          {clusters.map((c) => (
            <PersonCard
              key={c.id}
              cluster={c}
              named={named.data?.clusters ?? []}
              onToast={showToast}
              onHidden={(id, collected) => setToast({ message: hiddenMessage(collected), hiddenId: id })}
              onUnhidden={(id) => setToast((t) => (t?.hiddenId === id ? null : t))}
            />
          ))}
        </ul>
      )}
    </div>
  );
}

interface PeopleToast {
  message: string;
  tone?: "error";
  hiddenId?: number;
}

function hiddenMessage(collected: number): string {
  const message = "Hidden. New faces of this person will be hidden too.";
  if (collected === 0) return message;
  return `${message} ${collected} similar face${collected === 1 ? "" : "s"} seen once ${collected === 1 ? "was" : "were"} hidden as well.`;
}

function PersonCard({
  cluster,
  named,
  onToast,
  onHidden,
  onUnhidden,
}: {
  cluster: FaceCluster;
  named: FaceCluster[];
  onToast: (message: string) => void;
  onHidden: (id: number, collected: number) => void;
  onUnhidden: (id: number) => void;
}) {
  const navigate = useNavigate();
  const rename = useNameFaceCluster();
  const merge = useMergeFaceCluster();
  const setHidden = useSetFaceClusterHidden();
  const forget = useForgetFaceCluster();
  const [editing, setEditing] = useState(false);
  const [merging, setMerging] = useState(false);
  const [forgetting, setForgetting] = useState(false);
  const label = personLabel(cluster.name);

  // mutateAsync: the card leaves the list when the refetch lands, which can be
  // before the response, and mutate's callbacks are dropped on unmount.
  const toggleHidden = () => {
    const hide = !cluster.hidden;
    setHidden.mutateAsync({ id: cluster.id, hidden: hide }).then(
      (res) => {
        if (hide) onHidden(cluster.id, res.collected ?? 0);
        else onUnhidden(cluster.id);
      },
      () => {},
    );
  };

  const save = (name: string) => {
    rename.mutate(
      { id: cluster.id, name },
      {
        onSuccess: (res) => {
          setEditing(false);
          // Naming someone with an existing name merges them into that
          // person; the surviving id is the one to show.
          if (res && res.id !== cluster.id) {
            void navigate(`/people/${res.id}`, { state: { toast: `Merged into ${name}` } });
          }
        },
      },
    );
  };

  return (
    <li className="flex flex-col gap-2 rounded-lg border border-neutral-800 bg-neutral-900 p-3" data-testid={`person-${cluster.id}`}>
      <Link to={`/people/${cluster.id}`} className="relative block" aria-label={cluster.review > 0 ? `Open ${label}, ${cluster.review} to review` : `Open ${label}`}>
        <FaceCrop appearanceId={cluster.coverAppearanceId} className="aspect-square h-auto w-full" />
        {cluster.review > 0 && (
          <span
            className="absolute right-1 top-1 rounded bg-amber-900 px-1.5 py-0.5 text-xs text-amber-200"
            title={`${cluster.review} face${cluster.review === 1 ? "" : "s"} to review`}
          >
            {cluster.review} to review
          </span>
        )}
      </Link>
      {editing ? (
        <NameEditor
          label={`Name for ${label}`}
          current={cluster.name}
          pending={rename.isPending}
          onSave={save}
          onCancel={() => setEditing(false)}
        />
      ) : (
        <button
          type="button"
          onClick={() => setEditing(true)}
          title="Rename"
          className={`truncate text-left text-sm font-medium hover:underline ${cluster.name ? "text-neutral-100" : "text-neutral-400 italic"}`}
        >
          {label}
        </button>
      )}
      {rename.isError && (
        <p role="alert" className="text-xs text-red-400">
          Could not rename: {errorMessage(rename.error)}
        </p>
      )}
      <p className="text-xs text-neutral-400">
        {cluster.count} face{cluster.count === 1 ? "" : "s"}
        {cluster.hidden && " · Hidden"}
      </p>
      <div className="mt-auto flex flex-wrap gap-1.5 text-xs">
        <button
          type="button"
          onClick={() => setMerging(true)}
          aria-label={`Merge into… (${label})`}
          className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-neutral-300 hover:bg-neutral-700"
        >
          Merge into…
        </button>
        <button
          type="button"
          disabled={setHidden.isPending}
          onClick={toggleHidden}
          aria-label={`${cluster.hidden ? "Unhide" : "Hide"} ${label}`}
          className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
        >
          {cluster.hidden ? "Unhide" : "Hide"}
        </button>
        <button
          type="button"
          onClick={() => setForgetting(true)}
          aria-label={`Forget ${label}`}
          className="rounded border border-red-900/60 bg-neutral-800 px-2 py-1 text-red-300 hover:bg-neutral-700"
        >
          Forget
        </button>
      </div>

      {merging && (
        <PersonPickerDialog
          title={`Merge ${label} into…`}
          people={named}
          exclude={cluster.id}
          confirmLabel="Merge"
          pending={merge.isPending}
          error={merge.isError ? merge.error : undefined}
          onClose={() => setMerging(false)}
          onPick={(target) =>
            merge.mutate(
              { id: cluster.id, into: target.id },
              {
                onSuccess: () => {
                  setMerging(false);
                  onToast(`Merged into ${personLabel(target.name)}`);
                },
              },
            )
          }
        />
      )}

      {forgetting && (
        <ConfirmDialog
          title={`Forget ${label}`}
          body={
            <>
              Delete all face data of <strong className="text-neutral-100">{label}</strong>: their{" "}
              {cluster.count} face{cluster.count === 1 ? "" : "s"}, crops and fingerprint, and the people tags face
              recognition added. Their footage is not touched. This cannot be undone. If they appear in new footage, they
              show up again as a new person. To stop seeing them, use Hide instead.
            </>
          }
          confirmLabel="Forget"
          pendingLabel="Forgetting…"
          isPending={forget.isPending}
          error={forget.isError ? forget.error : undefined}
          errorLabel="Could not forget this person"
          onConfirm={() => forget.mutate(cluster.id, { onSuccess: () => setForgetting(false) })}
          onCancel={() => setForgetting(false)}
        />
      )}
    </li>
  );
}
