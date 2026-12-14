// What an expanded tile of the grid shows (docs/asset-list.md, "Expanded
// tile"): the media at the tile's size and a strip below it.
import { useEffect, useState, type RefObject } from "react";
import { Link } from "react-router";
import { api } from "../api/client";
import type { Asset } from "../api/types";
import { useAssetLink } from "../hooks/useAssetLink";
import { useFrameFlip } from "../hooks/useFrameFlip";
import { formatCamera } from "../lib/assetColumns";
import { matchStartMs, previewSource } from "../lib/peek";
import { thumbnailVersion } from "../lib/thumbnailVersion";
import { PeekVideo } from "./AssetPeek";
import PeekFrames from "./PeekFrames";
import Thumbnail from "./Thumbnail";

export type FrameStepRef = RefObject<((by: 1 | -1) => void) | null>;

export function ExpandedMedia({ asset, stepRef }: { asset: Asset; stepRef: FrameStepRef }) {
  const [videoFailed, setVideoFailed] = useState(false);
  // Fixed at open, so a refreshed row doesn't restart the download.
  const [source] = useState(() => previewSource(asset));
  const [startMs] = useState(() => (source.kind === "video" && source.clip ? 0 : matchStartMs(asset)));
  const flip = useFrameFlip(asset);
  const poster = asset.thumbState === "READY" ? api.thumbnailUrl(asset.id, thumbnailVersion(asset)) : undefined;

  // The keys that step are pressed on the cell, which is outside this.
  useEffect(() => {
    stepRef.current = flip.step;
    return () => {
      stepRef.current = null;
    };
  });

  const thumbnail = (
    <Thumbnail
      assetId={asset.id}
      thumbState={asset.thumbState}
      alt=""
      version={thumbnailVersion(asset)}
      className="h-full w-full object-contain"
    />
  );

  return (
    <div data-testid="asset-expanded" data-expanded-control className="absolute inset-0 bg-neutral-950">
      {asset.frameSet ? (
        <PeekFrames flip={flip}>{thumbnail}</PeekFrames>
      ) : source.kind === "video" && !videoFailed ? (
        <PeekVideo src={source.url} poster={poster} startMs={startMs} onError={() => setVideoFailed(true)} />
      ) : (
        thumbnail
      )}
    </div>
  );
}

interface ExpandedStripProps {
  asset: Asset;
  onClose: () => void;
  beforeNavigate: () => void;
}

export function ExpandedStrip({ asset: a, onClose, beforeNavigate }: ExpandedStripProps) {
  const assetLink = useAssetLink();
  const capturedAt = a.capturedAtUnix === undefined ? undefined : new Date(a.capturedAtUnix * 1000).toLocaleString();
  const camera = a.cameraMake || a.cameraModel ? formatCamera(a.cameraMake, a.cameraModel) : undefined;
  const details = [capturedAt, camera].filter(Boolean).join(" · ");

  return (
    <div
      data-testid="asset-expanded-strip"
      data-expanded-control
      className="absolute inset-x-0 bottom-0 flex flex-wrap items-center gap-x-2 gap-y-0.5 bg-neutral-900/90 px-2 py-1 text-[11px] text-neutral-100"
    >
      <div className="min-w-0 grow basis-32">
        <p className="truncate font-medium" title={a.fileName}>
          {a.fileName}
        </p>
        {details && (
          <p className="truncate text-neutral-300" title={details}>
            {details}
          </p>
        )}
      </div>
      <div className="ml-auto flex shrink-0 items-center gap-2">
        <Link {...assetLink(a.id)} onClick={beforeNavigate} className="text-sky-400 hover:underline">
          Open details
        </Link>
        <button
          type="button"
          aria-label="Close preview"
          title="Close (Esc)"
          onClick={onClose}
          className="flex h-5 w-5 items-center justify-center rounded bg-neutral-800 hover:bg-neutral-700"
        >
          <span aria-hidden="true">✕</span>
        </button>
      </div>
    </div>
  );
}
