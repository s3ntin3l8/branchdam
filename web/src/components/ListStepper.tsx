import { useCallback, useEffect, useMemo, useState } from "react";
import { Link, useLocation, useNavigate, useSearchParams } from "react-router";
import { useQueryClient } from "@tanstack/react-query";
import { api } from "../api/client";
import type { Asset } from "../api/types";
import { useAssets, useSetAssetField } from "../hooks/queries";
import { encodeListContext, LIST_CONTEXT_PARAM, LIST_PAGE_SIZE, parseListContext, type ListContext } from "../lib/listContext";
import { REVEAL_STATE_KEY } from "../hooks/useReveal";
import { thumbnailVersion } from "../lib/thumbnailVersion";
import { Toast } from "./faces";

const TOAST_MS = 2500;

// Keys typed here belong to the field.
const TEXT_ENTRY = 'input, textarea, select, [contenteditable]:not([contenteditable="false"])';
// These use the arrow keys themselves: a player seeks, the graph moves nodes,
// the map pans.
const ARROW_USERS = "video, audio, .react-flow, .leaflet-container";

const buttonClass =
  "rounded border border-neutral-700 bg-neutral-800 px-3 py-1 text-xs text-neutral-300 hover:bg-neutral-700 disabled:opacity-40 disabled:hover:bg-neutral-800";

// ListStepper steps through the asset list an asset was opened from. It
// renders nothing without that context. It sits outside the per-asset remount,
// so its buttons keep focus and its toast survives a step.
export default function ListStepper({ assetId }: { assetId: number | undefined }) {
  const location = useLocation();
  const [searchParams] = useSearchParams();
  const raw = (location.state as { listContext?: unknown } | null)?.listContext ?? searchParams.get(LIST_CONTEXT_PARAM);
  const context = useMemo(() => parseListContext(raw), [raw]);
  if (!context || assetId === undefined) return null;
  return <Stepper assetId={assetId} context={context} />;
}

// useStepTargets finds the current asset in its list and its two neighbours.
// The list is read by id first: a rating or an ingest can move the asset, or
// drop it from a filtered list, after the context was made.
function useStepTargets(assetId: number, { params, pos: contextPos }: ListContext) {
  // Where the asset was last found, so that if it then leaves the list its
  // neighbours are taken from there.
  const [seen, setSeen] = useState<{ assetId: number; pos: number }>();
  const pos = seen?.assetId === assetId ? seen.pos : contextPos;
  const pageStart = pos - (pos % LIST_PAGE_SIZE);
  const page = useAssets({ ...params, limit: LIST_PAGE_SIZE, offset: pageStart });
  const total = page.data?.total;
  const onPage = page.data?.assets.findIndex((a) => a.id === assetId) ?? -1;
  const anchor = onPage < 0 ? pos : pageStart + onPage;

  // The neighbouring pages, when a neighbour is on one, or when the asset has
  // moved off its own page.
  const moved = page.data !== undefined && onPage < 0;
  const needPrevious = pageStart > 0 && (moved || anchor === pageStart);
  const needNext =
    total !== undefined && total > pageStart + LIST_PAGE_SIZE && (moved || anchor === pageStart + LIST_PAGE_SIZE - 1);
  const previousPage = useAssets(
    { ...params, limit: LIST_PAGE_SIZE, offset: pageStart - LIST_PAGE_SIZE },
    { enabled: needPrevious },
  );
  const nextPage = useAssets({ ...params, limit: LIST_PAGE_SIZE, offset: pageStart + LIST_PAGE_SIZE }, { enabled: needNext });

  const loaded = new Map<number, Asset>();
  const add = (assets: Asset[] | undefined, start: number) => assets?.forEach((a, i) => loaded.set(start + i, a));
  if (needPrevious) add(previousPage.data?.assets, pageStart - LIST_PAGE_SIZE);
  add(page.data?.assets, pageStart);
  if (needNext) add(nextPage.data?.assets, pageStart + LIST_PAGE_SIZE);

  const found = onPage < 0 ? [...loaded].find(([, a]) => a.id === assetId)?.[0] : anchor;
  if (found !== undefined && (seen?.assetId !== assetId || seen.pos !== found)) setSeen({ assetId, pos: found });
  const here = found ?? pos;
  // An asset no longer listed left its position to the one after it.
  const nextPos = found === undefined ? here : here + 1;
  return {
    total,
    failed: page.isError,
    here,
    current: found === undefined ? undefined : loaded.get(found),
    previous: loaded.get(here - 1),
    previousPos: here - 1,
    next: loaded.get(nextPos),
    nextPos,
  };
}

function Stepper({ assetId, context }: { assetId: number; context: ListContext }) {
  const { total, failed, here, current, previous, previousPos, next, nextPos } = useStepTargets(assetId, context);
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const queryClient = useQueryClient();

  const step = useCallback(
    (target: Asset | undefined, pos: number) => {
      if (!target) return;
      const encoded = encodeListContext({ ...context, pos });
      const search = new URLSearchParams(searchParams);
      search.set(LIST_CONTEXT_PARAM, encoded);
      // A transcript match's start time belongs to the asset being left.
      search.delete("startMs");
      // Replaced, so Back returns to the list, not through every asset.
      void navigate(
        { pathname: `/assets/${target.id}`, search: `?${search}` },
        { replace: true, state: { listContext: encoded } },
      );
    },
    [context, navigate, searchParams],
  );

  const nextId = next?.id;
  const nextThumbnail =
    next?.thumbState === "READY" ? api.thumbnailUrl(next.id, thumbnailVersion(next)) : undefined;
  useEffect(() => {
    if (nextId === undefined) return;
    void queryClient.prefetchQuery({ queryKey: ["asset", nextId], queryFn: () => api.getAsset(nextId) });
    if (nextThumbnail) new Image().src = nextThumbnail;
  }, [nextId, nextThumbnail, queryClient]);

  const { mutateAsync: setField } = useSetAssetField(assetId);
  const [toast, setToast] = useState<{ message: string; tone: "success" | "error" } | null>(null);
  useEffect(() => {
    if (!toast) return;
    const timer = setTimeout(() => setToast(null), TOAST_MS);
    return () => clearTimeout(timer);
  }, [toast]);

  const fileName = current?.fileName;
  const rate = useCallback(
    (rating: string) => {
      const name = fileName ? `: ${fileName}` : "";
      // Awaited per call: mutate()'s own callbacks run only for the latest
      // rating, and the hook's follow the asset now shown.
      setField({ field: "rating", value: rating }).then(
        () => {
          void queryClient.invalidateQueries({ queryKey: ["asset-fields", assetId] });
          void queryClient.invalidateQueries({ queryKey: ["asset", assetId] });
          setToast({ message: `Rated ${rating} of 5 stars${name}`, tone: "success" });
        },
        () => setToast({ message: `Could not save the rating${name}`, tone: "error" }),
      );
    },
    [assetId, fileName, queryClient, setField],
  );

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      // Alt+Left is the browser's Back, Ctrl+digit switches tabs.
      if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return;
      const target = e.target instanceof Element ? e.target : document.body;
      if (target.closest(TEXT_ENTRY) || document.querySelector('[role="dialog"], [role="alertdialog"]')) return;
      if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
        if (target.closest(ARROW_USERS)) return;
        const to = e.key === "ArrowLeft" ? previous : next;
        // Nowhere to go (yet): leave the key to the browser.
        if (!to) return;
        e.preventDefault();
        step(to, e.key === "ArrowLeft" ? previousPos : nextPos);
      } else if (/^[0-5]$/.test(e.key) && !e.repeat) {
        e.preventDefault();
        rate(e.key);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [step, rate, previous, previousPos, next, nextPos]);

  const listSearch = new URLSearchParams(context.search);
  // The list may have shrunk under an asset that was last on its page.
  const listedPos = total === undefined ? here : Math.max(0, Math.min(here, total - 1));
  listSearch.set("page", String(Math.floor(listedPos / LIST_PAGE_SIZE) + 1));

  return (
    <nav aria-label="List navigation" className="flex flex-wrap items-center gap-3 px-6 pt-6">
      <Link
        to={`/assets?${listSearch}`}
        // Not in the URL: the grids have no pages, so they scroll to the asset.
        state={{ [REVEAL_STATE_KEY]: { id: assetId, pos: listedPos } }}
        className="text-sm text-sky-400 hover:underline"
      >
        Back to list
      </Link>
      <div className="flex items-center gap-2">
        <button type="button" disabled={!previous} onClick={() => step(previous, previousPos)} className={buttonClass}>
          ← Previous
        </button>
        {total !== undefined && total > 0 && (
          <span data-testid="list-position" className="px-1 font-mono text-xs text-neutral-300">
            {Math.min(here + 1, total)} of {total}
          </span>
        )}
        <button type="button" disabled={!next} onClick={() => step(next, nextPos)} className={buttonClass}>
          Next →
        </button>
      </div>
      {failed && <span className="text-xs text-red-400">Couldn't load the list.</span>}
      <p className="ml-auto text-xs text-neutral-400">
        Keyboard shortcuts: <kbd>←</kbd> <kbd>→</kbd> step · <kbd>0</kbd>–<kbd>5</kbd> rate
      </p>
      {toast && (
        <div className="fixed bottom-4 right-4 z-50">
          <Toast message={toast.message} tone={toast.tone} onDismiss={() => setToast(null)} />
        </div>
      )}
    </nav>
  );
}
