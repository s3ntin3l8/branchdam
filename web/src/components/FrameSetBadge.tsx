import type { FrameSet } from "../api/types";

const KIND_LABELS: Record<FrameSet["kind"], string> = { timelapse: "Timelapse", panorama: "Panorama" };

// FrameSetBadge marks a timelapse or panorama set's first frame.
export default function FrameSetBadge({ frameSet, className = "" }: { frameSet: FrameSet; className?: string }) {
  return (
    <span
      className={`inline-flex items-center gap-1 rounded border border-neutral-700 bg-neutral-900 px-1.5 py-0.5 text-[10px] font-medium text-neutral-100 ${className}`}
    >
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="h-3 w-3" aria-hidden="true">
        <rect x="8" y="8" width="13" height="13" rx="2" />
        <path d="M16 4H6a2 2 0 0 0-2 2v10" />
      </svg>
      {KIND_LABELS[frameSet.kind]} · {frameSet.frameCount}
    </span>
  );
}
