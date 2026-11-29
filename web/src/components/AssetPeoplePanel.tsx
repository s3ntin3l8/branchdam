import { Link } from "react-router";
import { useAssetPeople, useDeleteAssetPerson } from "../hooks/queries";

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
              <Link to={`/assets?person=${encodeURIComponent(person.name)}`} className="min-w-0 text-indigo-400 [overflow-wrap:anywhere] hover:underline" title={person.source === "lineage" ? `From export #${person.sourceNodeId}` : `From ${person.source === "immich" ? "Immich" : "a person"}`}>{person.name}</Link>
              <button type="button" aria-label={`Remove ${person.name} from this asset`} disabled={remove.isPending}
                className="inline-flex min-h-6 min-w-6 shrink-0 items-center justify-center rounded-full text-neutral-400 hover:text-neutral-200 disabled:opacity-50" onClick={() => remove.mutate(person.name)}>
                <svg viewBox="0 0 16 16" className="w-3 h-3" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true"><path d="m4 4 8 8M12 4l-8 8" /></svg>
              </button>
            </li>
          ))}
        </ul>
      ) : <p className="text-sm text-neutral-400">No recognised people.</p>}
      {remove.isError && <p role="alert" className="mt-2 text-sm text-red-400">Could not remove this person. Try again.</p>}
    </section>
  );
}
