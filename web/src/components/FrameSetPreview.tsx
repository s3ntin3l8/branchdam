import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { useAssetFrames } from "../hooks/queries";
import { useReducedMotion } from "../lib/useReducedMotion";
import type { Asset, AssetFrame, LineageResponse } from "../api/types";
import AssetMediaPreview from "./AssetMediaPreview";

const PLAY_INTERVAL_MS = 100; // 10 frames per second
// The next page is requested when the selection gets this close to the end of
// the loaded frames.
const PREFETCH_FRAMES = 10;

interface Props {
  asset: Asset;
  lineage?: LineageResponse;
  startMs?: number;
  onTimeUpdate?: (ms: number) => void;
  onRegisterSeek?: (seek: ((ms: number) => void) | null) => void;
}

function StripThumbnail({ frame }: { frame: AssetFrame }) {
  const [failed, setFailed] = useState(false);
  return failed ? (
    <span className="block h-full w-full bg-neutral-800" />
  ) : (
    <img
      src={frame.thumbnailUrl}
      alt=""
      loading="lazy"
      onError={() => setFailed(true)}
      className="h-full w-full object-cover"
    />
  );
}

// FrameSetPreview is the preview of a set's first frame: the media preview,
// and under it a strip that picks, steps through and plays the set's frames.
export default function FrameSetPreview({
  asset,
  lineage,
  startMs,
  onTimeUpdate,
  onRegisterSeek,
}: Props) {
  const { data, isError, hasNextPage, isFetchingNextPage, isFetchNextPageError, fetchNextPage } = useAssetFrames(asset.id);
  const frames = data?.pages.flatMap((p) => p.frames) ?? [];
  const total = data?.pages.at(-1)?.total ?? 0;
  const [picked, setPicked] = useState<number | null>(null);
  const [wantsPlay, setWantsPlay] = useState(false);
  const reducedMotion = useReducedMotion();
  const playing = wantsPlay && !reducedMotion;
  const stripRef = useRef<HTMLDivElement>(null);

  // A refetch can shorten the set under the selection.
  const selected = picked === null || frames.length === 0 ? null : Math.min(picked, frames.length - 1);
  const loaded = frames.length;

  useEffect(() => {
    if (selected === null || selected < loaded - PREFETCH_FRAMES) return;
    if (hasNextPage && !isFetchingNextPage && !isFetchNextPageError) void fetchNextPage();
  }, [selected, loaded, hasNextPage, isFetchingNextPage, isFetchNextPageError, fetchNextPage]);

  useEffect(() => {
    if (!playing || loaded === 0) return;
    const timer = window.setInterval(() => {
      setPicked((current) => {
        const at = current ?? 0;
        if (at + 1 < loaded) return at + 1;
        // Wait for the next page; loop once the whole set has played.
        return hasNextPage ? at : 0;
      });
    }, PLAY_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [playing, loaded, hasNextPage]);

  // Keep the selected frame visible without scrolling the page.
  useEffect(() => {
    const strip = stripRef.current;
    const button = selected === null ? null : strip?.querySelectorAll("button")[selected];
    if (!strip || !button) return;
    if (button.offsetLeft < strip.scrollLeft) strip.scrollLeft = button.offsetLeft;
    else if (button.offsetLeft + button.offsetWidth > strip.scrollLeft + strip.clientWidth) {
      strip.scrollLeft = button.offsetLeft + button.offsetWidth - strip.clientWidth;
    }
  }, [selected]);

  const pick = (index: number) => {
    setWantsPlay(false);
    setPicked(index);
  };

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    if (e.altKey || e.ctrlKey || e.metaKey || loaded === 0) return;
    e.preventDefault();
    const next = Math.max(0, Math.min(loaded - 1, (selected ?? 0) + (e.key === "ArrowRight" ? 1 : -1)));
    pick(next);
    stripRef.current?.querySelectorAll("button")[next]?.focus({ preventScroll: true });
  };

  return (
    <div className="space-y-3" data-testid="frame-set-preview">
      <AssetMediaPreview
        asset={asset}
        lineage={lineage}
        startMs={startMs}
        frame={selected === null ? undefined : frames[selected]}
        onTimeUpdate={onTimeUpdate}
        onRegisterSeek={onRegisterSeek}
      />
      <section aria-labelledby="asset-frames-heading">
        <div className="mb-2 flex items-center justify-between gap-3">
          <h3 id="asset-frames-heading" className="text-sm font-medium text-neutral-400">
            Frames
          </h3>
          <div className="flex items-center gap-3 text-xs text-neutral-400">
            {total > 0 && (
              <span>
                {(selected ?? 0) + 1} of {total}
              </span>
            )}
            {!reducedMotion && total > 1 && (
              <button
                type="button"
                aria-pressed={playing}
                onClick={() => {
                  if (!playing && selected === null) setPicked(0);
                  setWantsPlay(!playing);
                }}
                className="rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-neutral-200 hover:bg-neutral-700"
              >
                Play
              </button>
            )}
          </div>
        </div>
        {isError && frames.length === 0 ? (
          <p className="text-sm text-red-400">Couldn't load the frames.</p>
        ) : frames.length === 0 ? (
          <p className="text-sm text-neutral-500">Loading frames…</p>
        ) : (
          <div
            ref={stripRef}
            role="group"
            aria-label="Frame strip"
            onKeyDown={onKeyDown}
            onScroll={(e) => {
              const strip = e.currentTarget;
              const nearEnd = strip.scrollLeft + strip.clientWidth >= strip.scrollWidth - strip.clientWidth;
              if (nearEnd && hasNextPage && !isFetchingNextPage && !isFetchNextPageError) void fetchNextPage();
            }}
            className="relative flex gap-1 overflow-x-auto rounded border border-neutral-800 p-1"
          >
            {frames.map((frame, i) => (
              <button
                key={frame.id}
                type="button"
                aria-label={`Frame ${i + 1}: ${frame.fileName}`}
                aria-current={i === (selected ?? 0) ? "true" : undefined}
                tabIndex={i === (selected ?? 0) ? 0 : -1}
                onClick={() => pick(i)}
                className={`h-14 w-20 shrink-0 overflow-hidden rounded border-2 ${
                  i === (selected ?? 0) ? "border-indigo-500" : "border-transparent"
                }`}
              >
                <StripThumbnail key={frame.thumbnailUrl} frame={frame} />
              </button>
            ))}
          </div>
        )}
        {hasNextPage && (
          <button
            type="button"
            onClick={() => void fetchNextPage()}
            disabled={isFetchingNextPage}
            className="mt-2 rounded border border-neutral-700 bg-neutral-800 px-2.5 py-1 text-xs text-neutral-200 hover:bg-neutral-700 disabled:opacity-50"
          >
            {isFetchingNextPage ? "Loading…" : "Load more frames"}
          </button>
        )}
      </section>
    </div>
  );
}
