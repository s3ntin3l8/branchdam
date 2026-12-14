import type { ReactNode } from "react";
import type { FrameFlip } from "../hooks/useFrameFlip";

// holdImage sets an image's source while it is mounted, so that closing the
// peek ends its download and releases it.
function holdImage(img: HTMLImageElement | null) {
  if (!img) return;
  img.src = img.dataset.src!;
  return () => img.removeAttribute("src");
}

const RING = 2 * Math.PI * 9;

const stepButton =
  "absolute top-1/2 z-[1] flex h-8 w-8 -translate-y-1/2 items-center justify-center rounded-full bg-neutral-900/90 text-neutral-100 hover:bg-neutral-800 disabled:opacity-50";

// PeekFrames is the peek's media area for a frame set: the first frame's
// thumbnail (children) until a sampled frame shows, and the sampled frames,
// stacked so that flipping requests nothing.
export default function PeekFrames({ flip, children }: { flip: FrameFlip; children: ReactNode }) {
  const { frames, current, settledCount, loading, manual, canStep, step, settle } = flip;
  return (
    <div className="relative h-full w-full">
      {!current && children}
      {frames.map((frame) => (
        <img
          key={frame.thumbnailUrl}
          ref={holdImage}
          data-src={frame.thumbnailUrl}
          data-testid="asset-peek-frame"
          data-current={frame === current || undefined}
          alt={frame === current ? frame.fileName : ""}
          onLoad={() => settle(frame.thumbnailUrl, true)}
          onError={() => settle(frame.thumbnailUrl, false)}
          className={`absolute inset-0 h-full w-full bg-neutral-950 object-contain ${frame === current ? "" : "opacity-0"}`}
        />
      ))}
      {loading && (
        <svg
          role="progressbar"
          aria-label="Loading frames"
          aria-valuemin={0}
          aria-valuemax={frames.length || undefined}
          aria-valuenow={frames.length ? settledCount : undefined}
          viewBox="0 0 24 24"
          fill="none"
          strokeWidth="3"
          className="absolute right-2 top-2 h-6 w-6 -rotate-90 rounded-full bg-neutral-900/90"
        >
          <circle cx="12" cy="12" r="9" className="stroke-neutral-700" />
          <circle
            cx="12"
            cy="12"
            r="9"
            className="stroke-neutral-100"
            strokeDasharray={RING}
            strokeDashoffset={RING * (1 - (frames.length ? settledCount / frames.length : 0))}
          />
        </svg>
      )}
      {manual && frames.length > 1 && (
        <>
          <button
            type="button"
            aria-label="Previous frame"
            disabled={!canStep}
            onClick={() => step(-1)}
            className={`${stepButton} left-2`}
          >
            <span aria-hidden="true">‹</span>
          </button>
          <button
            type="button"
            aria-label="Next frame"
            disabled={!canStep}
            onClick={() => step(1)}
            className={`${stepButton} right-2`}
          >
            <span aria-hidden="true">›</span>
          </button>
        </>
      )}
    </div>
  );
}
