import { useEffect, useRef, useState, type Ref, type RefObject } from "react";
import { createPortal } from "react-dom";
import { Link } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api/client";
import type { Asset, AssetFrame, FrameSet } from "../api/types";
import { useAssetPeople } from "../hooks/queries";
import { useAssetLink } from "../hooks/useAssetLink";
import { useFrameFlip } from "../hooks/useFrameFlip";
import { formatCamera } from "../lib/assetColumns";
import { formatBytes } from "../lib/formatBytes";
import { DETAILS_HEIGHT, matchStartMs, peekSize, placePeek, previewSource } from "../lib/peek";
import { thumbnailVersion } from "../lib/thumbnailVersion";
import { formatMediaTime } from "../lib/videoMetadata";
import PeekFrames from "./PeekFrames";
import Thumbnail from "./Thumbnail";

const SHOWN_TAGS = 5;

interface AssetPeekProps {
  ref: Ref<HTMLDivElement> & RefObject<HTMLDivElement | null>;
  // The list row; fields it lacks come from the asset itself.
  asset: Asset;
  anchor: HTMLElement;
  // Opened by button or key, so it takes the focus.
  pinned: boolean;
  onClose: () => void;
  onPointerEnter: () => void;
  onPointerLeave: () => void;
}

// PeekVideo plays muted and looping. The source is set and removed here, so
// that closing really ends the download.
function PeekVideo({ src, poster, startMs, onError }: { src: string; poster?: string; startMs?: number; onError: () => void }) {
  const ref = useRef<HTMLVideoElement>(null);
  useEffect(() => {
    const video = ref.current!;
    video.muted = true;
    video.src = src;
    return () => {
      video.removeAttribute("src");
      video.load();
    };
  }, [src]);

  return (
    <video
      ref={ref}
      muted
      loop
      playsInline
      preload="metadata"
      poster={poster}
      aria-label="Video preview"
      className="h-full w-full object-contain"
      onError={onError}
      onLoadedMetadata={(e) => {
        const video = e.currentTarget;
        if (startMs !== undefined) video.currentTime = startMs / 1000;
        else if (Number.isFinite(video.duration)) video.currentTime = video.duration * 0.1;
        // Refused autoplay leaves the frame showing.
        void video.play()?.catch(() => {});
      }}
    />
  );
}

const join = (parts: (string | false | undefined)[]) => parts.filter(Boolean).join(" · ");

// "Timelapse · 240 frames · spanning 20:00", without the span when the first or
// the last frame has no capture time.
function frameSetSummary(set: FrameSet, frames: AssetFrame[]): string {
  const first = frames[0]?.capturedAtUnix;
  const last = frames.at(-1)?.capturedAtUnix;
  return join([
    set.kind === "panorama" ? "Panorama" : "Timelapse",
    `${set.frameCount} frames`,
    first !== undefined && last !== undefined && `spanning ${formatMediaTime((last - first) * 1000)}`,
  ]);
}

function PeekDetails({ asset, frames }: { asset: Asset; frames: AssetFrame[] }) {
  const detail = useQuery({ queryKey: ["asset", asset.id], queryFn: () => api.getAsset(asset.id), staleTime: 60_000 });
  const people = useAssetPeople(asset.id);
  const assetLink = useAssetLink();
  const a: Asset = { ...detail.data, ...asset };

  const capturedAt = a.capturedAtUnix === undefined ? undefined : new Date(a.capturedAtUnix * 1000).toLocaleString();
  const camera = a.cameraMake || a.cameraModel ? formatCamera(a.cameraMake, a.cameraModel) : undefined;
  const tags = a.tags ?? [];
  const names = [...new Set((people.data?.people ?? []).map((p) => p.name))];
  const lineage =
    a.lifecycleState === "MISSING"
      ? "Missing"
      : a.graphStatus === "NEEDS_REVIEW"
        ? "Needs review"
        : a.graphStatus === "LINKED"
          ? "Linked"
          : undefined;
  // A set's frames are companions too; the frame set summary counts those.
  const companions = (a.companionCount ?? 0) - (a.frameSet?.foldedCount ?? 0);
  const media = join([
    a.frameSet && frameSetSummary(a.frameSet, frames),
    camera,
    a.lensModel,
    a.displayWidth && a.displayHeight ? `${a.displayWidth}×${a.displayHeight}` : undefined,
    a.durationSec !== undefined && formatMediaTime(a.durationSec * 1000),
    a.fps !== undefined && `${a.fps} fps`,
    formatBytes(a.sizeBytes),
  ]);
  const organised = join([
    a.rating && (a.rating === "-1" ? "Rejected" : `★ ${a.rating}`),
    a.label,
    a.qualityScore !== undefined && `Quality ${Math.round(a.qualityScore)}/100`,
    names.join(", "),
    tags.length > 0 &&
      tags.slice(0, SHOWN_TAGS).join(", ") + (tags.length > SHOWN_TAGS ? ` +${tags.length - SHOWN_TAGS}` : ""),
    lineage,
    companions > 0 && `${companions} companion${companions === 1 ? "" : "s"}`,
  ]);

  return (
    <div className="space-y-0.5 overflow-hidden px-3 py-2 text-xs text-neutral-300" style={{ height: DETAILS_HEIGHT }}>
      <p className="truncate">
        <span className="font-medium text-neutral-100">{a.fileName}</span>
        {(capturedAt || a.place) && ` · ${join([capturedAt, a.place])}`}
      </p>
      <p className="truncate">{media}</p>
      <div className="flex items-baseline gap-2">
        <p className="min-w-0 flex-1 truncate" title={organised || undefined}>
          {organised}
        </p>
        <Link {...assetLink(a.id)} className="shrink-0 text-sky-400 hover:underline">
          Open
        </Link>
      </div>
    </div>
  );
}

// AssetPeek is the popover showing an asset's preview and key details
// (docs/asset-list.md, "Peek"). Its place and size are fixed when it opens.
export default function AssetPeek({ ref, asset, anchor, pinned, onClose, onPointerEnter, onPointerLeave }: AssetPeekProps) {
  const [{ size, place }] = useState(() => {
    const size = peekSize(asset, window.innerWidth, window.innerHeight);
    const rect = anchor.getBoundingClientRect();
    const list = anchor.closest("[data-peek-list]")?.getBoundingClientRect() ?? rect;
    return { size, place: placePeek(rect, size, { width: window.innerWidth, height: window.innerHeight }, list) };
  });
  const [videoFailed, setVideoFailed] = useState(false);
  // Fixed at open, so a refreshed row doesn't restart the download.
  const [source] = useState(() => previewSource(asset));
  // A preview clip is played from its start: match times and the 10 % seek
  // are on the original's timeline.
  const [startMs] = useState(() => (source.kind === "video" && source.clip ? 0 : matchStartMs(asset)));
  const flip = useFrameFlip(asset);
  const poster = asset.thumbState === "READY" ? api.thumbnailUrl(asset.id, thumbnailVersion(asset)) : undefined;

  useEffect(() => {
    if (pinned) ref.current?.focus({ preventScroll: true });
  }, [pinned, ref]);

  const thumbnail = (
    <Thumbnail
      assetId={asset.id}
      thumbState={asset.thumbState}
      alt={asset.fileName}
      version={thumbnailVersion(asset)}
      className="h-full w-full object-contain"
    />
  );

  return createPortal(
    <div
      ref={ref}
      role="dialog"
      aria-label={`Preview of ${asset.fileName}`}
      data-testid="asset-peek"
      tabIndex={-1}
      className="fixed z-50 overflow-hidden rounded-lg border border-neutral-700 bg-panel shadow-2xl"
      style={{ left: place.left, top: place.top, width: size.width, height: size.height }}
      onPointerEnter={onPointerEnter}
      onPointerLeave={onPointerLeave}
      onKeyDown={(e) => {
        if (flip.manual && asset.frameSet && (e.key === "ArrowLeft" || e.key === "ArrowRight")) {
          if (e.ctrlKey || e.metaKey || e.altKey) return;
          // Scrolling the page would close the peek.
          e.preventDefault();
          flip.step(e.key === "ArrowRight" ? 1 : -1);
          return;
        }
        if (e.key.toLowerCase() !== "p" || e.ctrlKey || e.metaKey || e.altKey || e.repeat) return;
        e.preventDefault();
        onClose();
      }}
    >
      <div className="flex justify-center bg-neutral-950">
        <div data-testid="asset-peek-media" style={{ width: size.mediaWidth, height: size.mediaHeight }}>
          {asset.frameSet ? (
            <PeekFrames flip={flip}>{thumbnail}</PeekFrames>
          ) : source.kind === "video" && !videoFailed ? (
            <PeekVideo src={source.url} poster={poster} startMs={startMs} onError={() => setVideoFailed(true)} />
          ) : (
            thumbnail
          )}
        </div>
      </div>
      <PeekDetails asset={asset} frames={flip.frames} />
    </div>,
    document.body,
  );
}
