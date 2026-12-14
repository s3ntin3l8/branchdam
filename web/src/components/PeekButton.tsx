import type { MouseEvent } from "react";
import type { Asset } from "../api/types";
import { isVideo } from "../lib/assetView";

interface PeekButtonProps {
  asset: Asset;
  onClick: (e: MouseEvent<HTMLButtonElement>) => void;
  tabIndex?: number;
  className: string;
  // Whether it opens the popover; in the grid it expands the tile instead.
  popup?: boolean;
}

// PeekButton opens the peek. It shows on hover and focus of its group, and
// always on touch devices.
export default function PeekButton({ asset, onClick, tabIndex, className, popup = true }: PeekButtonProps) {
  return (
    <button
      type="button"
      tabIndex={tabIndex}
      aria-label={`Preview ${asset.fileName}`}
      aria-haspopup={popup ? "dialog" : undefined}
      title="Preview (P)"
      onClick={onClick}
      className={`absolute flex h-5 w-5 items-center justify-center rounded bg-neutral-900/90 text-[11px] leading-none text-neutral-100 opacity-0 focus-visible:opacity-100 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100 ${className}`}
    >
      <span aria-hidden="true">{isVideo(asset) || asset.frameSet ? "▶" : "ⓘ"}</span>
    </button>
  );
}
