import { useState } from "react";
import { Link, useLocation, useNavigate, useParams } from "react-router";
import type { FaceAppearance } from "../api/types";
import { FaceCrop, NameEditor, PersonPickerDialog, Toast } from "../components/faces";
import { faceTimeRange, personLabel } from "../lib/faceFormat";
import { useFaceCluster, useFaceClusters, useMoveFace, useNameFaceCluster, useRejectFace } from "../hooks/queries";

// One person's faces (/people/:id): each clip they appear in, with what to
// do when face recognition got it wrong.
export default function PersonPage() {
  const id = Number(useParams().id);
  const location = useLocation();
  const navigate = useNavigate();
  const { data, isLoading, isError, error } = useFaceCluster(id);
  const named = useFaceClusters({ named: "yes", minAppearances: 0, limit: 200 });
  const rename = useNameFaceCluster();
  const [editing, setEditing] = useState(false);
  // A merge from the People page lands here with its toast in the router state.
  const [toast, setToast] = useState<string>(() => (location.state as { toast?: string } | null)?.toast ?? "");

  if (isLoading) return <div className="p-6 text-neutral-400">Loading person…</div>;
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
  const label = personLabel(cluster.name);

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

  return (
    <div className="mx-auto max-w-6xl space-y-6 p-6">
      <Link to="/people" className="text-sm text-indigo-400 hover:underline">
        ← People
      </Link>
      <div className="flex flex-wrap items-center gap-4">
        <FaceCrop appearanceId={cluster.coverAppearanceId} className="h-16 w-16" />
        <div className="min-w-0 flex-1 space-y-1">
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
              Could not rename: {String(rename.error)}
            </p>
          )}
        </div>
      </div>

      {toast && <Toast message={toast} onDismiss={() => setToast("")} />}

      {appearances.length === 0 ? (
        <p className="text-neutral-400">No faces left for this person.</p>
      ) : (
        <ul className="grid grid-cols-[repeat(auto-fill,minmax(11rem,1fr))] gap-4">
          {appearances.map((a) => (
            <AppearanceCard
              key={a.id}
              appearance={a}
              clusterId={cluster.id}
              personName={label}
              named={named.data?.clusters ?? []}
            />
          ))}
        </ul>
      )}
    </div>
  );
}

function AppearanceCard({
  appearance: a,
  clusterId,
  personName,
  named,
}: {
  appearance: FaceAppearance;
  clusterId: number;
  personName: string;
  named: import("../api/types").FaceCluster[];
}) {
  const reject = useRejectFace();
  const move = useMoveFace();
  const [moving, setMoving] = useState(false);
  const range = faceTimeRange(a.firstMs, a.lastMs);
  // The player has no start-time parameter, so the link opens the asset.
  const href = `/assets/${a.assetId}`;
  return (
    <li className="flex flex-col gap-2 rounded-lg border border-neutral-800 bg-neutral-900 p-3" data-testid={`appearance-${a.id}`}>
      <Link to={href} aria-hidden="true" tabIndex={-1}>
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
        <button
          type="button"
          disabled={reject.isPending}
          onClick={() => reject.mutate(a.id)}
          aria-label={`Not ${personName} in ${a.fileName}`}
          className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
        >
          Not this person
        </button>
        <button
          type="button"
          onClick={() => setMoving(true)}
          aria-label={`Move the face in ${a.fileName} to…`}
          className="rounded border border-neutral-700 bg-neutral-800 px-2 py-1 text-neutral-300 hover:bg-neutral-700"
        >
          Move to…
        </button>
      </div>
      {(reject.isError || move.isError) && (
        <p role="alert" className="text-xs text-red-400">
          {String(reject.error ?? move.error)}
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
