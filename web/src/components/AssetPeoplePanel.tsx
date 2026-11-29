import { Link } from "react-router";
import type { AssetPerson } from "../api/types";
import { useAssetFaces, useAssetPeople, useDeleteAssetPerson } from "../hooks/queries";
import { FaceCrop } from "./faces";
import { faceTimeRange, personLabel } from "../lib/faceFormat";

function sourceTitle(person: AssetPerson): string {
  switch (person.source) {
    case "lineage":
      return `From export #${person.sourceNodeId}`;
    case "immich":
      return "From Immich";
    case "faces":
      return "Recognised by face recognition";
    case "faces_proxy":
      return "Recognised by face recognition in a proxy of this asset";
    default:
      return "From a person";
  }
}

// Marks a tag face recognition added, like the AI badge on assistant tags.
function RecognisedBadge({ source }: { source: AssetPerson["source"] }) {
  if (source !== "faces" && source !== "faces_proxy") return null;
  return (
    <span className="rounded border border-violet-800 bg-violet-950 px-1.5 py-0.5 text-[10px] font-medium uppercase tracking-wide text-violet-200">
      Recognised
    </span>
  );
}

export default function AssetPeoplePanel({ assetId }: { assetId: number }) {
  const { data, isLoading, isError, refetch } = useAssetPeople(assetId);
  const remove = useDeleteAssetPerson(assetId);
  return (
    <section className="bg-neutral-900 border border-neutral-800 rounded-lg p-4" aria-labelledby="asset-people-heading">
      <h2 id="asset-people-heading" className="text-sm font-semibold text-neutral-300 mb-3">People</h2>
      {isLoading ? <p className="text-sm text-neutral-400">Loading people…</p> : isError ? (
        <p role="alert" className="text-sm text-red-400">Could not load people. <button type="button" className="underline" onClick={() => void refetch()}>Retry</button></p>
      ) : data?.people.length ? (
        <ul className="flex flex-wrap gap-2">
          {data.people.map((person) => (
            <li key={person.name} className="inline-flex max-w-full items-center gap-2 rounded-full border border-neutral-700 px-3 py-1 text-sm">
              <Link to={`/assets?person=${encodeURIComponent(person.name)}`} className="min-w-0 text-indigo-400 [overflow-wrap:anywhere] hover:underline" title={sourceTitle(person)}>{person.name}</Link>
              <RecognisedBadge source={person.source} />
              <button type="button" aria-label={`Remove ${person.name} from this asset`} disabled={remove.isPending}
                className="inline-flex min-h-6 min-w-6 shrink-0 items-center justify-center rounded-full text-neutral-400 hover:text-neutral-200 disabled:opacity-50" onClick={() => remove.mutate(person.name)}>
                <svg viewBox="0 0 16 16" className="w-3 h-3" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true"><path d="m4 4 8 8M12 4l-8 8" /></svg>
              </button>
            </li>
          ))}
        </ul>
      ) : <p className="text-sm text-neutral-400">No recognised people.</p>}
      {remove.isError && <p role="alert" className="mt-2 text-sm text-red-400">Could not remove this person. Try again.</p>}
      <AssetFaceStrip assetId={assetId} />
    </section>
  );
}

// The faces face recognition found in this asset, each linking to its
// person. Rejected faces are left out; nothing shows before a scan.
function AssetFaceStrip({ assetId }: { assetId: number }) {
  const { data } = useAssetFaces(assetId);
  const faces = (data?.faces ?? []).filter((f) => f.state !== "REJECTED");
  if (faces.length === 0) return null;
  return (
    <div className="mt-4 border-t border-neutral-800 pt-3">
      <h3 className="mb-2 text-xs font-semibold uppercase tracking-wider text-neutral-400">Faces</h3>
      <ul className="flex flex-wrap gap-3" aria-label="Faces in this asset">
        {faces.map((face) => {
          const label = personLabel(face.name);
          const range = faceTimeRange(face.firstMs, face.lastMs);
          const body = (
            <>
              <FaceCrop appearanceId={face.id} className="h-16 w-16" />
              <span className={`max-w-16 truncate text-xs ${face.name ? "text-neutral-200" : "italic text-neutral-400"}`}>
                {label}
                {face.state === "NEEDS_REVIEW" && "?"}
              </span>
              {range && <span className="text-[10px] text-neutral-400">{range}</span>}
            </>
          );
          return (
            <li key={face.id} data-testid={`asset-face-${face.id}`}>
              {face.clusterId ? (
                <Link
                  to={`/people/${face.clusterId}`}
                  title={face.state === "NEEDS_REVIEW" ? `Maybe ${label}: awaiting review` : label}
                  className="flex flex-col items-center gap-1 hover:opacity-80"
                >
                  {body}
                </Link>
              ) : (
                <div className="flex flex-col items-center gap-1">{body}</div>
              )}
            </li>
          );
        })}
      </ul>
    </div>
  );
}
