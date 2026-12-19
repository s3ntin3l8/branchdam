import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { api } from "../api/client";
import Dialog from "./Dialog";
import { thumbnailVersion } from "../lib/thumbnailVersion";
import Thumbnail from "./Thumbnail";
import { formatMediaTime, isPreviewableVideo } from "../lib/videoMetadata";
import type { Asset, AssetFrame, LineageResponse } from "../api/types";
import AssetTranscriptPanel from "./AssetTranscriptPanel";
import AssetOcrPanel from "./AssetOcrPanel";
import GradedVideo from "./GradedVideo";

interface AssetMediaPreviewProps {
  asset: Asset;
  lineage?: LineageResponse;
  startMs?: number;
  // A frame picked from the asset's frame strip, shown in place of the asset.
  frame?: AssetFrame;
  onTimeUpdate?: (ms: number) => void;
  onRegisterSeek?: (seek: ((ms: number) => void) | null) => void;
}

// FrameImage is keyed by its URL, so a failed thumbnail doesn't stick to the
// next frame. The box has a fixed height to keep playback from moving the page.
function FrameImage({ frame }: { frame: AssetFrame }) {
  const [failed, setFailed] = useState(false);
  return failed ? (
    <p className="text-sm text-neutral-400">No thumbnail for {frame.fileName} yet.</p>
  ) : (
    <img
      src={frame.thumbnailUrl}
      alt={frame.fileName}
      onError={() => setFailed(true)}
      className="h-full w-full object-contain"
    />
  );
}

const IMAGE_EXTENSIONS = new Set(["jpg", "jpeg", "png", "webp", "gif", "svg", "avif"]);
const AUDIO_EXTENSIONS = new Set(["mp3", "wav", "flac", "aac", "ogg", "m4a"]);
// Other transcribable formats (internal/mediatype) use the thumbnail preview.
const TRANSCRIPT_ONLY_EXTENSIONS = new Set([
  "avi", "wmv", "mts", "m2ts", "ts", "3gp", "flv", "mpg", "mpeg", "lrf",
  "braw", "r3d", "crm", "ari", "mxf", "oga", "opus", "wma", "aif", "aiff", "alac",
]);

function getVideoMimeType(ext: string): string {
  switch (ext.toLowerCase()) {
    case "mp4":
    case "m4v":
      return "video/mp4";
    case "webm":
      return "video/webm";
    case "mov":
      return "video/quicktime";
    case "ogv":
      return "video/ogg";
    case "mkv":
      return "video/x-matroska";
    default:
      return "video/mp4";
  }
}

function isFlightLog(ext: string): boolean {
  return ext.toLowerCase().replace(/^\./, "") === "srt";
}

export default function AssetMediaPreview({
  asset,
  lineage,
  startMs,
  frame,
  onTimeUpdate,
  onRegisterSeek,
}: AssetMediaPreviewProps) {
  const [selectedAssetId, setSelectedAssetId] = useState<number | null>(null);
  const [isLightboxOpen, setIsLightboxOpen] = useState(false);
  const [failedSource, setFailedSource] = useState<string>();
  const videoRef = useRef<HTMLVideoElement>(null);
  const audioRef = useRef<HTMLAudioElement>(null);

  // Find linked proxy / original from lineage
  let originalNode: Asset | undefined;
  let proxyNode: Asset | undefined;

  if (lineage) {
    for (const edge of lineage.edges) {
      if (edge.relationshipType === "PROXY_OF") {
        // A DJI .srt flight log is linked as a PROXY_OF child, but it is
        // telemetry, not a stream: skip its edge so it never offers a
        // "Proxy" source, whatever order the edges arrive in.
        if (edge.sourceNodeId === asset.id) {
          const target = lineage.nodes.find((n) => n.id === edge.targetNodeId);
          if (target && !isFlightLog(target.fileExt)) {
            proxyNode = target;
            originalNode = asset;
          }
        } else if (edge.targetNodeId === asset.id && !isFlightLog(asset.fileExt)) {
          originalNode = lineage.nodes.find((n) => n.id === edge.sourceNodeId);
          proxyNode = asset;
        }
      }
    }
  }

  const activeAsset =
    (selectedAssetId === originalNode?.id
      ? originalNode
      : selectedAssetId === proxyNode?.id
        ? proxyNode
        : null) ?? asset;

  const version = activeAsset.fullHash ?? activeAsset.fastHash;
  const ext = activeAsset.fileExt.toLowerCase().replace(/^\./, "");
  const isVideo = isPreviewableVideo(ext);
  const isImage = IMAGE_EXTENSIONS.has(ext);
  const isAudio = AUDIO_EXTENSIONS.has(ext);
  const assetExt = asset.fileExt.toLowerCase().replace(/^\./, "");
  const canInheritTranscript = lineage?.edges.some((edge) =>
    edge.targetNodeId === asset.id && edge.relationshipType === "PROXY_OF"
    && (edge.reviewState === "AUTO_ACCEPTED" || edge.reviewState === "CONFIRMED"),
  );
  const hasTranscriptFormat = isPreviewableVideo(assetExt) || AUDIO_EXTENSIONS.has(assetExt)
    || TRANSCRIPT_ONLY_EXTENSIONS.has(assetExt) || canInheritTranscript || startMs !== undefined;
  const mediaKey = `${activeAsset.id}:${version}:${startMs ?? ""}`;
  const canSeek = (isVideo || isAudio) && failedSource !== mediaKey;
  // The fragment applies the link's timestamp when the browser loads the
  // media. Segment clicks seek the current player without reloading it.
  const initialTime = startMs === undefined ? "" : `#t=${startMs / 1000}`;
  const seek = useCallback((ms: number) => {
    const player = videoRef.current ?? audioRef.current;
    if (player) player.currentTime = ms / 1000;
  }, []);
  useEffect(() => {
    if (!onRegisterSeek) return;
    onRegisterSeek(canSeek ? seek : null);
    return () => onRegisterSeek(null);
  }, [canSeek, onRegisterSeek, seek]);
  const handleLoadedMetadata = () => setFailedSource((failed) => failed === mediaKey ? undefined : failed);

  const hasProxyPair = Boolean(originalNode && proxyNode && originalNode.id !== proxyNode.id);
  // A log master and its proxy are graded with the same LUT, though only the
  // master may carry the camera name.
  const displayLut = isVideo
    ? (activeAsset.displayLut ?? (hasProxyPair ? (originalNode?.displayLut ?? asset.displayLut) : undefined))
    : undefined;
  const videoProps = {
    onErrorCapture: () => setFailedSource(mediaKey),
    onLoadedMetadata: handleLoadedMetadata,
    onTimeUpdate: (e: React.SyntheticEvent<HTMLVideoElement>) => onTimeUpdate?.(e.currentTarget.currentTime * 1000),
    controls: true,
    preload: "metadata" as const,
    poster: api.thumbnailUrl(activeAsset.id, thumbnailVersion(activeAsset)),
    "data-testid": "asset-video-player",
  };
  const videoSource = (
    <>
      <source src={api.streamUrl(activeAsset.id, version) + initialTime} type={getVideoMimeType(ext)} />
      Your browser does not support HTML5 video playback.
    </>
  );

  return (
    <div className="space-y-3">
      {/* Proxy / Original Switcher Pill */}
      {hasProxyPair && originalNode && proxyNode && (
        <div className="flex items-center gap-2">
          <span className="text-xs font-medium text-neutral-400">Stream Source:</span>
          <div className="inline-flex rounded-md border border-neutral-800 bg-neutral-900 p-0.5">
            <button
              type="button"
              onClick={() => setSelectedAssetId(originalNode.id)}
              className={`rounded px-2.5 py-1 text-xs font-medium transition ${
                activeAsset.id === originalNode.id
                  ? "bg-neutral-700 text-neutral-100 shadow"
                  : "text-neutral-400 hover:text-neutral-200"
              }`}
            >
              Original ({originalNode.fileExt.toUpperCase()})
            </button>
            <button
              type="button"
              onClick={() => setSelectedAssetId(proxyNode.id)}
              className={`rounded px-2.5 py-1 text-xs font-medium transition ${
                activeAsset.id === proxyNode.id
                  ? "bg-neutral-700 text-neutral-100 shadow"
                  : "text-neutral-400 hover:text-neutral-200"
              }`}
            >
              Proxy ({proxyNode.fileExt.toUpperCase()})
            </button>
          </div>
          {activeAsset.id !== asset.id && (
            <span className="text-xs italic text-amber-400/90">
              (Viewing linked {activeAsset.id === proxyNode.id ? "proxy" : "original"}: {activeAsset.fileName})
            </span>
          )}
        </div>
      )}

      {/* Main Media Preview Area */}
      {frame ? (
        <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-2" data-testid="asset-frame-preview">
          <div className="flex h-[440px] items-center justify-center">
            <FrameImage key={frame.thumbnailUrl} frame={frame} />
          </div>
          <p className="mt-2 text-center text-xs text-neutral-400">
            <Link to={`/assets/${frame.id}`} className="font-mono text-sky-400 hover:underline">
              {frame.fileName}
            </Link>
          </p>
        </div>
      ) : isVideo ? (
        <div className="relative flex items-center justify-center overflow-hidden rounded-lg border border-neutral-800 bg-black">
          {displayLut ? (
            <GradedVideo
              key={mediaKey}
              lut={displayLut}
              videoRef={videoRef}
              className="w-full"
              videoClassName="max-h-[500px] w-full object-contain"
              {...videoProps}
            >
              {videoSource}
            </GradedVideo>
          ) : (
            <video key={mediaKey} ref={videoRef} {...videoProps} className="max-h-[500px] w-full object-contain">
              {videoSource}
            </video>
          )}
        </div>
      ) : isImage ? (
        // The inline preview is the generated thumbnail, not the master:
        // a master can be tens of megabytes, and the detail page shouldn't
        // download it just to show a 500px-tall preview. The full file is
        // only streamed when the operator opens the lightbox.
        <div
          className="group relative flex max-h-[500px] min-h-[240px] items-center justify-center overflow-hidden rounded-lg border border-neutral-800 bg-neutral-900 p-2"
          data-testid="asset-image-preview"
        >
          <Thumbnail
            assetId={activeAsset.id}
            thumbState={activeAsset.thumbState}
            alt={activeAsset.fileName}
            version={thumbnailVersion(activeAsset)}
            className="max-h-[480px] min-h-[200px] max-w-full rounded object-contain"
          />
          <button
            type="button"
            onClick={() => setIsLightboxOpen(true)}
            className="absolute bottom-4 right-4 rounded-md border border-neutral-700 bg-neutral-900/80 px-3 py-1.5 text-xs text-neutral-200 shadow backdrop-blur transition hover:bg-neutral-800 sm:opacity-0 sm:group-hover:opacity-100 sm:focus:opacity-100"
          >
            View full resolution
          </button>
        </div>
      ) : isAudio ? (
        <div className="flex flex-col items-center justify-center gap-4 rounded-lg border border-neutral-800 bg-neutral-900 p-6">
          <div className="text-sm font-medium text-neutral-300">{activeAsset.fileName}</div>
          <audio
            key={mediaKey}
            ref={audioRef}
            controls
            preload="metadata"
            onError={() => setFailedSource(mediaKey)}
            onLoadedMetadata={handleLoadedMetadata}
            onTimeUpdate={(e) => onTimeUpdate?.(e.currentTarget.currentTime * 1000)}
            className="w-full max-w-md"
            data-testid="asset-audio-player"
            src={api.streamUrl(activeAsset.id, version) + initialTime}
          >
            Your browser does not support audio playback.
          </audio>
        </div>
      ) : (
        /* RAW or other format preview fallback */
        <div className="rounded-lg border border-neutral-800 bg-neutral-900 p-4">
          <div className="flex min-h-[220px] items-center justify-center">
            <Thumbnail
              assetId={activeAsset.id}
              thumbState={activeAsset.thumbState}
              alt={activeAsset.fileName}
              version={thumbnailVersion(activeAsset)}
              className="max-h-[400px] max-w-full rounded object-contain"
            />
          </div>
          <div className="mt-3 flex items-center justify-between border-t border-neutral-800/80 pt-2 text-xs text-neutral-400">
            <span className="flex items-center gap-1.5">
              <span className="inline-block h-2 w-2 rounded-full bg-amber-500/80" />
              Preview (Generated Thumbnail)
            </span>
            <span className="font-mono uppercase text-neutral-400">.{ext} format</span>
          </div>
        </div>
      )}

      {startMs !== undefined && !canSeek && (
        <p className="text-sm text-neutral-400">Transcript match at {formatMediaTime(startMs)}</p>
      )}
      {hasTranscriptFormat && <AssetTranscriptPanel assetId={asset.id} onSeek={canSeek ? seek : undefined} />}
      <AssetOcrPanel assetId={asset.id} onSeek={canSeek ? seek : undefined} />

      {/* Lightbox for full-resolution inspection: the only place the
          image master itself is streamed. */}
      {isLightboxOpen && isImage && (
        <Dialog
          title={activeAsset.fileName}
          onClose={() => setIsLightboxOpen(false)}
          overlayClassName="z-50 bg-black/90"
          panelClassName="flex max-h-[95vh] max-w-[95vw] flex-col items-center focus:outline-none"
          headerClassName="mb-2 flex w-full items-center justify-end gap-3"
          titleClassName="truncate text-xs font-normal text-neutral-400"
          headerAction={
            <button
              type="button"
              onClick={() => setIsLightboxOpen(false)}
              className="rounded bg-neutral-800 px-2 py-1 text-xs text-neutral-200 hover:bg-neutral-700"
              data-testid="lightbox-close-button"
            >
              Close (Esc)
            </button>
          }
        >
          <img
            src={api.streamUrl(activeAsset.id, version)}
            alt={activeAsset.fileName}
            className="max-h-[88vh] max-w-[90vw] rounded object-contain shadow-2xl"
          />
        </Dialog>
      )}
    </div>
  );
}
