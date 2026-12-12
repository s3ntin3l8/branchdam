import { Link } from "react-router";
import type { Asset, LineageResponse } from "../api/types";
import { formatBytes } from "../lib/formatBytes";

// A copy of the companion rule whose source of truth is the SQL view
// companion_edges (internal/db/migrations/00086_companion_views.sql). Adding a
// companion kind there means editing the sets below and selectCompanionAssets.
const COMPANION_EXTENSIONS = new Set(["srt", "lrf", "xmp"]);
const COMPANION_EDGE_TYPES = new Set(["PROXY_OF", "PROJECT_SIDECAR"]);
// The video parents of an .aac companion, as listed in companion_edges.
const VIDEO_EXTENSIONS = new Set([
  "3gp", "ari", "avi", "braw", "crm", "flv", "lrf", "m2ts", "m4v", "mkv",
  "mov", "mp4", "mpeg", "mpg", "mts", "mxf", "r3d", "ts", "webm", "wmv",
]);

function normalizedExtension(fileExt: string): string {
  return fileExt.toLowerCase().replace(/^\.+/, "");
}

/**
 * Lists .srt, .lrf and .xmp companions linked by PROXY_OF or PROJECT_SIDECAR,
 * plus .aac companions linked from a video by DERIVED_FROM. Lineage supplies
 * the active edges, and rejected edges are ignored.
 */
function selectCompanionAssets(assetId: number, lineage?: LineageResponse): Asset[] {
  if (!lineage) return [];
  const nodeById = new Map<number, Asset>();
  for (const node of lineage.nodes) {
    nodeById.set(node.id, node);
  }
  const isVideo = VIDEO_EXTENSIONS.has(normalizedExtension(nodeById.get(assetId)?.fileExt ?? ""));
  const seen = new Set<number>();
  const companions: Asset[] = [];
  for (const edge of lineage.edges) {
    if (
      edge.sourceNodeId !== assetId ||
      edge.reviewState === "REJECTED" ||
      seen.has(edge.targetNodeId)
    ) {
      continue;
    }
    const target = nodeById.get(edge.targetNodeId);
    if (!target) {
      continue;
    }
    const ext = normalizedExtension(target.fileExt);
    const isSidecarOrProxy = COMPANION_EXTENSIONS.has(ext) && COMPANION_EDGE_TYPES.has(edge.relationshipType);
    const isAudioCompanion = ext === "aac" && isVideo && edge.relationshipType === "DERIVED_FROM";
    if (!isSidecarOrProxy && !isAudioCompanion) {
      continue;
    }
    seen.add(target.id);
    companions.push(target);
  }
  companions.sort((a, b) => a.fileName.localeCompare(b.fileName) || a.id - b.id);
  return companions;
}

interface AssetCompanionsPanelProps {
  assetId: number;
  lineage?: LineageResponse;
}

export default function AssetCompanionsPanel({ assetId, lineage }: AssetCompanionsPanelProps) {
  const companions = selectCompanionAssets(assetId, lineage);
  if (companions.length === 0) return null;

  return (
    <section aria-labelledby="asset-companions-heading">
      <h2 id="asset-companions-heading" className="mb-2 text-sm font-medium text-neutral-400">
        Companion files
      </h2>
      <ul className="divide-y divide-neutral-800 rounded border border-neutral-800 px-3 text-sm">
        {companions.map((companion) => (
          <li key={companion.id} className="flex items-center justify-between gap-4 py-2">
            <Link
              to={`/assets/${companion.id}`}
              className="min-w-0 truncate font-medium text-neutral-200 hover:underline"
            >
              {companion.fileName}
            </Link>
            <span
              className="shrink-0 text-xs text-neutral-400"
              title={`${companion.sizeBytes.toLocaleString()} bytes`}
            >
              {formatBytes(companion.sizeBytes)}
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}
