import { useEffect, useLayoutEffect, useRef } from "react";
import { Link } from "react-router";
import type { FaceCluster, FaceSamePersonPair } from "../api/types";
import Pagination from "../components/Pagination";
import { FaceCrop } from "../components/faces";
import { personLabel } from "../lib/faceFormat";
import { useDismissFaceSamePerson, useFaceSamePerson, useMergeFaceCluster } from "../hooks/queries";
import { useListScroll } from "../hooks/useListScroll";
import { usePageParam } from "../hooks/usePageParam";
import { errorMessage } from "../lib/errorMessage";

// Unnamed groups that are probably the same person (/people/same,
// docs/people.md), most similar first. Both answers act at once, and the list
// is fetched again afterwards: a merge changes other pairs too.
const PAGE_SIZE = 50;

const pairKey = (p: FaceSamePersonPair) => `${p.first.id}-${p.second.id}`;

// Pairs are of unnamed groups: only the id tells them apart in a control's name.
const groupLabel = (c: FaceCluster) => `${personLabel(c.name)} group ${c.id}`;

export default function SamePersonPage() {
  const [page, setPage] = usePageParam();
  const list = useFaceSamePerson(PAGE_SIZE, (page - 1) * PAGE_SIZE);
  const pairs = list.data?.pairs ?? [];
  const pageCount = Math.ceil((list.data?.total ?? 0) / PAGE_SIZE);
  // An answer can empty the last page: go to the new one.
  const pastEnd = !list.isFetching && !!list.data && pairs.length === 0 && page > 1 && page > pageCount;
  useEffect(() => {
    if (pastEnd) setPage(Math.max(pageCount, 1), { replace: true });
  }, [pastEnd, pageCount, setPage]);
  const loading = list.isLoading || pastEnd || (list.isPlaceholderData && pairs.length === 0);

  const pageRef = useRef<HTMLDivElement>(null);
  useListScroll(pageRef, { grid: false, ready: !!list.data && !list.isPlaceholderData });

  // The row being answered, and the ones after it: once it has left the list,
  // focus goes to the first of those still there, else to whatever took its
  // place (the last row, if its page was emptied).
  const answered = useRef<{ key: string; after: string[]; index: number; page: number } | null>(null);
  const rows = useRef(new Map<string, HTMLLIElement>());
  const emptyRef = useRef<HTMLParagraphElement>(null);
  const answering = (index: number) => {
    answered.current = { key: pairKey(pairs[index]), after: pairs.slice(index + 1).map(pairKey), index, page };
  };
  useLayoutEffect(() => {
    const from = answered.current;
    if (!from || loading || !list.data || list.data.pairs.some((p) => pairKey(p) === from.key)) return;
    answered.current = null;
    // The row took the focus with it, unless the user has since moved on.
    if (document.activeElement && document.activeElement !== document.body) return;
    const keys = list.data.pairs.map(pairKey);
    const place = page < from.page ? keys.length - 1 : Math.min(from.index, keys.length - 1);
    const next = from.after.find((k) => keys.includes(k)) ?? keys[place];
    (next ? rows.current.get(next) : emptyRef.current)?.focus();
  }, [list.data, loading, page]);

  return (
    <div ref={pageRef} className="p-6 space-y-6">
      <div>
        <Link to="/people" className="text-sm text-indigo-400 hover:underline">
          ← People
        </Link>
        <h1 className="mt-1 text-xl font-semibold text-neutral-100">Same person?</h1>
        <p className="text-sm text-neutral-400">Unnamed groups that look alike, most similar first.</p>
      </div>

      {loading ? (
        <p className="text-neutral-400">Loading pairs…</p>
      ) : !list.data ? (
        <p role="alert" className="text-red-400">
          Could not load the pairs.
        </p>
      ) : pairs.length === 0 ? (
        <p ref={emptyRef} tabIndex={-1} className="text-neutral-400">
          No groups look alike.
        </p>
      ) : (
        <ul className={`max-w-3xl space-y-3 ${list.isPlaceholderData ? "opacity-70" : ""}`}>
          {pairs.map((pair, i) => (
            <PairRow
              key={pairKey(pair)}
              pair={pair}
              onAnswer={() => answering(i)}
              onAnswerError={() => {
                if (answered.current?.key === pairKey(pair)) answered.current = null;
              }}
              rowRef={(el) => {
                if (el) rows.current.set(pairKey(pair), el);
                else rows.current.delete(pairKey(pair));
              }}
            />
          ))}
        </ul>
      )}

      {pageCount > 1 && (
        <div className="flex justify-end text-xs">
          <Pagination page={page} pageCount={pageCount} onPage={setPage} disabled={list.isPlaceholderData} />
        </div>
      )}
    </div>
  );
}

function PairRow({
  pair,
  onAnswer,
  onAnswerError,
  rowRef,
}: {
  pair: FaceSamePersonPair;
  onAnswer: () => void;
  onAnswerError: () => void;
  rowRef: (el: HTMLLIElement | null) => void;
}) {
  const merge = useMergeFaceCluster();
  const dismiss = useDismissFaceSamePerson();
  const { first, second } = pair;
  const names = `${groupLabel(first)} and ${groupLabel(second)}`;
  // Answered rows stay until the list is back, so they stay disabled too.
  const busy = merge.isPending || merge.isSuccess || dismiss.isPending || dismiss.isSuccess;
  const error = merge.error ?? dismiss.error;

  const same = () => {
    onAnswer();
    dismiss.reset();
    // The larger group survives (the server keeps a hidden one regardless).
    const [from, into] = first.count < second.count ? [first, second] : [second, first];
    merge.mutate({ id: from.id, into: into.id }, { onError: onAnswerError });
  };
  const notSame = () => {
    onAnswer();
    merge.reset();
    dismiss.mutate({ clusterId: first.id, otherClusterId: second.id }, { onError: onAnswerError });
  };

  return (
    <li
      ref={rowRef}
      tabIndex={-1}
      aria-label={names}
      data-testid={`same-person-${pairKey(pair)}`}
      className="space-y-2 rounded-lg border border-neutral-800 bg-neutral-900 p-3 focus-visible:outline focus-visible:outline-2 focus-visible:outline-indigo-500"
    >
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="flex gap-4">
          <Group cluster={first} />
          <Group cluster={second} />
        </div>
        <p className="text-sm text-neutral-300">{Math.round(pair.similarity * 100)}% similar</p>
        <div className="flex gap-2 text-sm">
          <button
            type="button"
            disabled={busy}
            onClick={same}
            aria-label={`Same person: ${names}`}
            className="rounded bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            Same person
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={notSame}
            aria-label={`Not the same: ${names}`}
            className="rounded border border-neutral-700 bg-neutral-800 px-3 py-1.5 text-neutral-300 hover:bg-neutral-700 disabled:opacity-50"
          >
            Not the same
          </button>
        </div>
      </div>
      {error && (
        <p role="alert" className="text-xs text-red-400">
          Could not {merge.error ? "merge" : "save this"}: {errorMessage(error)}
        </p>
      )}
    </li>
  );
}

function Group({ cluster }: { cluster: FaceCluster }) {
  return (
    <Link to={`/people/${cluster.id}`} className="flex w-28 flex-col gap-1 hover:underline">
      <FaceCrop appearanceId={cluster.coverAppearanceId} className="aspect-square h-auto w-full" />
      {/* No aria-label: the link's name has to keep its visible text (axe). */}
      <span className="truncate text-sm italic text-neutral-400">
        {personLabel(cluster.name)} <span className="sr-only">group {cluster.id}</span>
      </span>
      <span className="text-xs text-neutral-400">
        {cluster.count} face{cluster.count === 1 ? "" : "s"}
        {cluster.hidden && " · Hidden"}
      </span>
    </Link>
  );
}
