import type { Asset } from "../api/types";

const BADGES = {
  yes: { label: "Published", className: "border-emerald-800/60 bg-emerald-950 text-emerald-300" },
  pending: { label: "Publish pending", className: "border-neutral-700 bg-neutral-900 text-neutral-200" },
  conflict: { label: "Publish conflict", className: "border-amber-800/60 bg-amber-950 text-amber-300" },
} as const;

// PublishStateBadge marks a list row or tile that is published, pending or in
// conflict; nothing is drawn for a file that is not published.
export default function PublishStateBadge({ state, className = "" }: { state: Asset["publishState"]; className?: string }) {
  if (!state) return null;
  const badge = BADGES[state];
  return (
    <span className={`inline-flex items-center rounded border px-1.5 py-0.5 text-[10px] font-medium ${badge.className} ${className}`}>
      {badge.label}
    </span>
  );
}
