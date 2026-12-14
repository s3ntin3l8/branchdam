import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api/client";
import type { Asset, AssetFrame } from "../api/types";
import { useReducedMotion } from "../lib/useReducedMotion";

// The most frames the peek loads of one set (docs/asset-list.md, "Peek").
export const PEEK_FRAMES = 60;
// The frames endpoint's largest page.
const PAGE_SIZE = 500;

const INTERVAL_MS = {
  timelapse: 100,
  // Overlapping views, not a time sequence.
  panorama: 250,
};

// sampleIndices picks at most PEEK_FRAMES of total frames, evenly spaced and
// with the first and the last.
export function sampleIndices(total: number): number[] {
  const count = Math.min(total, PEEK_FRAMES);
  return Array.from({ length: count }, (_, i) => (count === 1 ? 0 : Math.round((i * (total - 1)) / (count - 1))));
}

async function fetchSample(id: number, signal: AbortSignal): Promise<AssetFrame[]> {
  const frames: AssetFrame[] = [];
  let total: number;
  do {
    // Closing the peek stops the paging.
    signal.throwIfAborted();
    const page = await api.listAssetFrames(id, { limit: PAGE_SIZE, offset: frames.length });
    if (page.frames.length === 0) break;
    frames.push(...page.frames);
    total = page.total;
  } while (frames.length < total);
  return sampleIndices(frames.length).map((i) => frames[i]);
}

export interface FrameFlip {
  // The sampled frames; empty until listed, and for an asset that is no set.
  frames: AssetFrame[];
  // The frame to show, once its image has loaded.
  current?: AssetFrame;
  // How many of the frames' images have loaded or failed.
  settledCount: number;
  loading: boolean;
  // With reduced motion nothing plays, and step moves through the frames.
  manual: boolean;
  canStep: boolean;
  step: (by: 1 | -1) => void;
  settle: (url: string, ok: boolean) => void;
}

// useFrameFlip loads a frame set's sample and flips through it once every
// image has loaded.
export function useFrameFlip(asset: Asset): FrameFlip {
  const kind = asset.frameSet?.kind;
  // Fixed once listed, so a live update doesn't restart the loading.
  const [sample, setSample] = useState<AssetFrame[]>();
  const list = useQuery({
    // Under "asset-frames", so live updates refresh it; apart from the asset
    // page's paged query.
    queryKey: ["asset-frames", asset.id, "peek"],
    queryFn: ({ signal }) => fetchSample(asset.id, signal),
    enabled: kind !== undefined && !sample,
    // Reopening the peek starts from the cache instead of listing every page again.
    staleTime: 60_000,
  });
  const manual = useReducedMotion();
  // Each image's URL, and whether it loaded.
  const [settled, setSettled] = useState<ReadonlyMap<string, boolean>>(new Map());
  const [at, setAt] = useState(0);

  if (!sample && list.data && !list.isFetching) setSample(list.data);
  const frames = sample ?? [];
  const settledCount = frames.filter((f) => settled.has(f.thumbnailUrl)).length;
  // A thumbnail that failed to load is left out.
  const playable = frames.filter((f) => settled.get(f.thumbnailUrl) !== false);
  const current = playable.length > 0 ? playable[((at % playable.length) + playable.length) % playable.length] : undefined;
  const loading = kind !== undefined && (sample ? settledCount < frames.length : !list.isError);
  // Not before every image has settled: an unloaded frame can't be shown.
  const canStep = kind !== undefined && !loading && playable.length > 1;
  // Stepping by hand holds the frame it went to.
  const [held, setHeld] = useState(false);
  const playing = !manual && canStep && !held;

  useEffect(() => {
    if (!playing) return;
    const timer = window.setInterval(() => setAt((i) => i + 1), INTERVAL_MS[kind!]);
    return () => window.clearInterval(timer);
  }, [playing, kind]);

  return {
    frames,
    current: current && settled.get(current.thumbnailUrl) ? current : undefined,
    settledCount,
    loading,
    manual,
    canStep,
    step: (by) => {
      if (!canStep) return;
      setHeld(true);
      setAt((i) => i + by);
    },
    settle: (url, ok) => setSettled((s) => new Map(s).set(url, ok)),
  };
}
