import type { EdgeAuditEntry, LocationSuggestion } from "../../api/types";
import { formatCaptureTime } from "../../lib/captureTime";

export function edgeSummary(entry: EdgeAuditEntry): string {
  const src = entry.sourceNode?.fileName || `Node ${entry.sourceNodeId}`;
  const tgt = entry.targetNode?.fileName || `Node ${entry.targetNodeId}`;
  return `${src} -> ${tgt} (${entry.relationshipType})`;
}

// A node with a capture offset shows the local time at the place of capture
// plus its UTC offset; one without shows the browser zone.
export function formatTimestamp(unix?: number, offsetMin?: number): string {
  if (!unix) return "—";
  return formatCaptureTime(unix, offsetMin);
}

// formatCaptureDelta renders the capture-time gap between a GPS-less clip
// and the basis clip its location was taken from ("10 min apart").
export function formatCaptureDelta(seconds?: number): string {
  if (seconds === undefined || seconds === null) return "unknown time apart";
  const abs = Math.abs(seconds);
  if (abs < 60) return `${abs}s apart`;
  const minutes = Math.round(abs / 60);
  if (minutes < 60) return `${minutes} min apart`;
  return `${Math.round(minutes / 60)} h apart`;
}

// The suggested point's place names; both may be empty when the point
// resolved to no place.
export function formatPlace(suggestion: LocationSuggestion): string {
  const place = [suggestion.city, suggestion.country].filter(Boolean).join(", ");
  return place || "Unknown place";
}
