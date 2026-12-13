import { useMemo, useState, type KeyboardEvent, type PointerEvent } from "react";
import type { AssetGroup, AssetGroupBy } from "../api/types";
import { lastAtOrBefore, scrubberMarks, sectionName } from "../lib/assetSections";

// The least room between two marks, in pixels.
const MARK_SPACING_PX = 18;

interface TimelineScrubberProps {
  groupBy: AssetGroupBy;
  groups: AssetGroup[];
  // The section at the top of the view.
  current: number;
  height: number;
  onJump: (index: number) => void;
}

// TimelineScrubber is the rail beside a date-sectioned grid: sections are
// placed by the count of assets before them, and picking one jumps there.
export default function TimelineScrubber({ groupBy, groups, current, height, onJump }: TimelineScrubberProps) {
  const [hover, setHover] = useState<number | null>(null);
  const last = groups.length - 1;
  const total = groups[last].offset + groups[last].count;
  const marks = useMemo(() => scrubberMarks(groups, total, MARK_SPACING_PX / height), [groups, total, height]);
  const at = Math.min(current, last);
  const position = (index: number) => `${(groups[index].offset / total) * 100}%`;

  const sectionAt = (e: PointerEvent<HTMLDivElement>) => {
    const rail = e.currentTarget.getBoundingClientRect();
    const share = rail.height > 0 ? (e.clientY - rail.top) / rail.height : 0;
    return lastAtOrBefore(groups, Math.min(1, Math.max(0, share)) * total, (g) => g.offset);
  };

  const onKeyDown = (e: KeyboardEvent) => {
    // Down the rail is further down the list.
    const next = {
      ArrowDown: at + 1,
      ArrowRight: at + 1,
      ArrowUp: at - 1,
      ArrowLeft: at - 1,
      Home: 0,
      End: last,
    }[e.key];
    if (next === undefined) return;
    e.preventDefault();
    onJump(Math.min(last, Math.max(0, next)));
  };

  const labelled = hover === null ? null : Math.min(hover, last);

  return (
    <div
      role="slider"
      tabIndex={0}
      aria-label="Timeline"
      aria-orientation="vertical"
      aria-valuemin={0}
      aria-valuemax={last}
      aria-valuenow={at}
      aria-valuetext={sectionName(groupBy, groups[at])}
      onKeyDown={onKeyDown}
      onPointerDown={(e) => {
        if (e.button !== 0) return;
        e.preventDefault();
        e.currentTarget.focus();
        e.currentTarget.setPointerCapture?.(e.pointerId);
        const index = sectionAt(e);
        setHover(index);
        onJump(index);
      }}
      onPointerMove={(e) => {
        const index = sectionAt(e);
        if (index === labelled) return;
        setHover(index);
        // A held button is a drag.
        if (e.buttons & 1) onJump(index);
      }}
      onPointerLeave={() => setHover(null)}
      className="relative w-full cursor-pointer touch-none select-none rounded text-[10px] text-neutral-400 focus-visible:outline-2 focus-visible:outline-indigo-400"
      style={{ height }}
    >
      {marks.map((mark) => (
        <span
          key={`${mark.year}-${mark.index}`}
          aria-hidden="true"
          className={`pointer-events-none absolute right-1 -translate-y-1/2 whitespace-nowrap ${mark.year ? "font-semibold text-neutral-200" : ""}`}
          // The first and last marks stay inside the rail.
          style={{ top: `clamp(7px, ${mark.position * 100}%, calc(100% - 7px))` }}
        >
          {mark.label}
        </span>
      ))}
      <span aria-hidden="true" className="pointer-events-none absolute inset-x-0 h-0.5 bg-indigo-500" style={{ top: position(at) }} />
      {labelled !== null && (
        <span
          data-testid="scrubber-label"
          className="pointer-events-none absolute right-full mr-1 -translate-y-1/2 whitespace-nowrap rounded border border-neutral-700 bg-neutral-900 px-2 py-1 text-xs text-neutral-100"
          style={{ top: position(labelled) }}
        >
          {sectionName(groupBy, groups[labelled])}
        </span>
      )}
    </div>
  );
}
