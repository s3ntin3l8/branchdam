// The asset list's optional columns. The selection checkbox, thumbnail and
// File name columns are always shown and live in AssetListPage; everything else is
// one entry here, in table order.
import type { ReactNode } from "react";
import type { Asset, AssetSort } from "../api/types";
import { LabelCell, RatingCell, TagsCell } from "../components/AssetRowEditors";
import { captureTimeTitle, formatCaptureTime } from "./captureTime";
import { captureTimeLabels } from "./captureTimeLabels";
import { formatBytes } from "./formatBytes";
import { formatMediaTime } from "./videoMetadata";
import { errorMessage } from "./errorMessage";

// What a cell needs from the page beyond its own row.
export interface AssetCellContext {
  formatUploadedBy: (id: number | undefined) => string;
  onRestore: (id: number) => void;
  onTrash: (a: Asset) => void;
  restorePending: boolean;
  restoreTargetId: number | null;
  restoreError: unknown; // null unless the last restore failed
  // Whether the caller may write ratings, labels and tags.
  canEdit: boolean;
  onEditError: (message: string) => void;
}

export interface AssetColumn {
  id: string;
  label: string;
  defaultVisible: boolean;
  // minWidth is the column's share of the table's minimum width, in px.
  minWidth: number;
  // Offered and shown only while smart search is enabled.
  needsSmartSearch?: boolean;
  sort?: AssetColumnSort;
  cellClassName?: string;
  cell: (a: Asset, ctx: AssetCellContext) => ReactNode;
}

export type AssetColumnSort = readonly [first: AssetSort, reverse?: AssetSort];

// The always-shown columns: checkbox, thumbnail and File name.
export const FIXED_COLUMNS_MIN_WIDTH = 320;

const statusColor: Record<string, string> = {
  LINKED: "text-emerald-400 font-medium",
  UNLINKED: "text-neutral-500",
  NEEDS_REVIEW: "text-amber-300 font-medium",
  ROOT: "text-sky-400 font-medium",
};

export function formatCamera(make?: string | null, model?: string | null): string {
  if (make && model) {
    return model.toLowerCase().startsWith(make.toLowerCase()) ? model : `${make} ${model}`;
  }
  return make || model || "—";
}

// The server refuses enrichment writes on an ARCHIVED asset.
function editorProps(a: Asset, ctx: AssetCellContext) {
  return { asset: a, canEdit: ctx.canEdit && a.lifecycleState !== "ARCHIVED", onError: ctx.onEditError };
}

function timestampCell(epoch: number | undefined, title?: string, offsetMin?: number): ReactNode {
  if (epoch === undefined) return "—";
  const date = new Date(epoch * 1000);
  if (!Number.isFinite(date.getTime())) return "—";
  const localTitle = captureTimeTitle(offsetMin);
  return (
    <time dateTime={date.toISOString()} title={[title, localTitle].filter(Boolean).join(" · ") || undefined}>
      {formatCaptureTime(epoch, offsetMin, { dateStyle: "medium", timeStyle: "short" })}
    </time>
  );
}

export const ASSET_COLUMNS: AssetColumn[] = [
  {
    id: "lifecycle",
    label: "Lifecycle",
    defaultVisible: true,
    minWidth: 90,
    cell: (a) => (
      <div className="flex flex-wrap items-center gap-1">
        <span className={`rounded px-1.5 py-0.5 text-[10px] font-medium ${
          a.lifecycleState === "ACTIVE" ? "bg-emerald-950 text-emerald-300 border border-emerald-800/60" :
          a.lifecycleState === "MISSING" ? "bg-red-950 text-red-300 border border-red-800/60" :
          a.lifecycleState === "ARCHIVED" ? "bg-neutral-800 text-neutral-400 border border-neutral-700" :
          a.lifecycleState === "TRASHED" ? "bg-orange-950 text-orange-300 border border-orange-800/60" :
          "bg-amber-950 text-amber-300 border border-amber-800/60"
        }`}>
          {a.lifecycleState}
        </span>
        {a.orphanedCompanion && (
          <span
            className="rounded px-1.5 py-0.5 text-[10px] font-medium bg-amber-950 text-amber-300 border border-amber-800/60"
            title="Companion file whose parent is missing, trashed or archived"
          >
            Orphaned
          </span>
        )}
      </div>
    ),
  },
  {
    id: "camera",
    label: "Camera",
    sort: ["camera_asc", "camera_desc"],
    defaultVisible: true,
    minWidth: 100,
    cellClassName: "text-neutral-400",
    cell: (a) => a.cameraModel || "—",
  },
  {
    id: "captured",
    label: "Captured",
    sort: ["captured_desc", "captured_asc"],
    defaultVisible: true,
    minWidth: 110,
    cellClassName: "text-neutral-400",
    cell: (a) =>
      timestampCell(
        a.capturedAtUnix,
        a.captureTimeSource && (captureTimeLabels.get(a.captureTimeSource) ?? a.captureTimeSource),
        a.captureUtcOffsetMin,
      ),
  },
  {
    id: "indexed",
    label: "Indexed",
    sort: ["created_desc", "created_asc"],
    defaultVisible: false,
    minWidth: 110,
    cellClassName: "text-neutral-400",
    cell: (a) => timestampCell(a.indexedAtUnix),
  },
  {
    id: "duration",
    label: "Duration",
    defaultVisible: true,
    minWidth: 70,
    cellClassName: "text-neutral-400 whitespace-nowrap tabular-nums",
    cell: (a) => (a.durationSeconds == null ? "—" : formatMediaTime(a.durationSeconds * 1000)),
  },
  {
    id: "rating",
    label: "Rating",
    defaultVisible: true,
    minWidth: 110,
    cell: (a, ctx) => <RatingCell {...editorProps(a, ctx)} />,
  },
  {
    id: "label",
    label: "Label",
    defaultVisible: false,
    minWidth: 110,
    cellClassName: "text-neutral-400",
    cell: (a, ctx) => <LabelCell {...editorProps(a, ctx)} />,
  },
  {
    id: "tags",
    label: "Tags",
    defaultVisible: false,
    minWidth: 180,
    cellClassName: "text-neutral-400",
    cell: (a, ctx) => <TagsCell {...editorProps(a, ctx)} />,
  },
  {
    id: "place",
    label: "Place",
    defaultVisible: false,
    minWidth: 120,
    cellClassName: "text-neutral-400",
    cell: (a) => a.place || "—",
  },
  {
    id: "resolution",
    label: "Resolution",
    defaultVisible: false,
    minWidth: 100,
    cellClassName: "text-neutral-400 whitespace-nowrap tabular-nums",
    cell: (a) => (a.width && a.height ? `${a.width}×${a.height}` : "—"),
  },
  {
    id: "frameRate",
    label: "Frame rate",
    defaultVisible: false,
    minWidth: 80,
    cellClassName: "text-neutral-400 whitespace-nowrap tabular-nums",
    cell: (a) => (a.fps ? `${Number(a.fps.toFixed(3))} fps` : "—"),
  },
  {
    id: "size",
    label: "Size",
    sort: ["size_desc", "size_asc"],
    defaultVisible: true,
    minWidth: 70,
    cellClassName: "text-neutral-400 whitespace-nowrap tabular-nums",
    cell: (a) => formatBytes(a.sizeBytes),
  },
  {
    id: "type",
    label: "Type",
    defaultVisible: false,
    minWidth: 60,
    cellClassName: "text-neutral-400",
    cell: (a) => a.fileExt.replace(/^\./, "").toUpperCase() || "—",
  },
  {
    id: "tierStatus",
    label: "Tier status",
    defaultVisible: false,
    minWidth: 120,
    cellClassName: "text-neutral-400",
    cell: (a) => a.indexingStatus,
  },
  {
    id: "graphStatus",
    label: "Graph status",
    defaultVisible: true,
    minWidth: 100,
    cell: (a) => <span className={statusColor[a.graphStatus] ?? ""}>{a.graphStatus}</span>,
  },
  {
    id: "uploadedBy",
    label: "Uploaded by",
    defaultVisible: true,
    minWidth: 100,
    cellClassName: "text-neutral-500",
    cell: (a, ctx) => ctx.formatUploadedBy(a.uploadedByUserId),
  },
  {
    id: "quality",
    label: "Quality",
    sort: ["quality"],
    defaultVisible: false,
    minWidth: 70,
    needsSmartSearch: true,
    cellClassName: "text-neutral-400 tabular-nums",
    cell: (a) => a.qualityScore ?? "—",
  },
  {
    id: "fastHash",
    label: "Fast Hash",
    defaultVisible: false,
    minWidth: 130,
    cellClassName: "font-mono text-neutral-500",
    cell: (a) => a.fastHash ?? "—",
  },
  {
    id: "actions",
    label: "Actions",
    defaultVisible: true,
    minWidth: 70,
    cell: (a, ctx) =>
      a.lifecycleState === "ARCHIVED" || a.lifecycleState === "TRASHED" ? (
        <div className="flex flex-col items-start gap-1">
          <button
            type="button"
            onClick={() => ctx.onRestore(a.id)}
            disabled={ctx.restorePending}
            className="rounded border border-emerald-800/80 bg-emerald-950/60 px-2 py-1 font-medium text-emerald-300 hover:bg-emerald-900/60 disabled:opacity-50"
          >
            {ctx.restorePending && ctx.restoreTargetId === a.id ? "Restoring…" : "Restore"}
          </button>
          {ctx.restoreError !== null && ctx.restoreTargetId === a.id && (
            <span className="text-[10px] text-red-400">Failed to restore: {errorMessage(ctx.restoreError)}</span>
          )}
        </div>
      ) : a.lifecycleState === "MISSING" ? (
        <span
          className="text-neutral-500"
          title="The file was not found at its recorded path on the last scan, so there is nothing to trash."
        >
          —
        </span>
      ) : (
        <button
          type="button"
          onClick={() => ctx.onTrash(a)}
          className="rounded border border-red-800/80 bg-red-950/60 px-2 py-1 font-medium text-red-300 hover:bg-red-900/60"
        >
          Trash
        </button>
      ),
  },
];
