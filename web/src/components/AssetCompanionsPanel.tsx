import { Link } from "react-router";
import type { Asset, LineageResponse } from "../api/types";
import { formatBytes } from "../lib/formatBytes";

// A copy of the companion rule whose source of truth is the SQL view
// companion_edges (internal/db/migrations/00115_companion_camera_pair.sql). Adding a
// companion kind there means editing the sets below and selectCompanionAssets.
const COMPANION_EXTENSIONS = new Set(["srt", "lrf", "xmp"]);
const COMPANION_EDGE_TYPES = new Set(["PROXY_OF", "PROJECT_SIDECAR"]);
const CAMERA_HEIC_EXTENSIONS = new Set(["heic", "heif"]);
const CAMERA_JPEG_EXTENSIONS = new Set(["jpg", "jpeg"]);
// The video parents of an .aac companion, as listed in companion_edges.
const VIDEO_EXTENSIONS = new Set([
  "3gp", "ari", "avi", "braw", "crm", "flv", "lrf", "m2ts", "m4v", "mkv",
  "mov", "mp4", "mpeg", "mpg", "mts", "mxf", "r3d", "ts", "webm", "wmv",
]);

function normalizedExtension(fileExt: string): string {
  return fileExt.toLowerCase().replace(/^\.+/, "");
}

interface CompanionEntry {
  asset: Asset;
  label?: string;
}

/**
 * Lists .srt, .lrf and .xmp companions linked by PROXY_OF or PROJECT_SIDECAR,
 * .aac companions linked from a video by DERIVED_FROM, and camera JPEG/HEIC
 * files linked by accepted/confirmed CAMERA_PAIR edges. Lineage supplies the
 * active edges, and rejected or unreviewed CAMERA_PAIR edges are ignored.
 */
function selectCompanionAssets(assetId: number, lineage?: LineageResponse): CompanionEntry[] {
  if (!lineage) return [];
  const nodeById = new Map<number, Asset>();
  for (const node of lineage.nodes) {
    nodeById.set(node.id, node);
  }
  const isVideo = VIDEO_EXTENSIONS.has(normalizedExtension(nodeById.get(assetId)?.fileExt ?? ""));
  const seen = new Set<number>();
  const companions: CompanionEntry[] = [];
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
    const isCameraPair = edge.relationshipType === "CAMERA_PAIR" && edge.reviewState !== "NEEDS_REVIEW";
    if (!isSidecarOrProxy && !isAudioCompanion && !isCameraPair) {
      continue;
    }
    seen.add(target.id);
    let label: string | undefined;
    if (isCameraPair) {
      if (CAMERA_HEIC_EXTENSIONS.has(ext)) {
        label = "Camera HEIC";
      } else if (CAMERA_JPEG_EXTENSIONS.has(ext)) {
        label = "Camera JPEG";
      }
    }
    companions.push({ asset: target, label });
  }
  companions.sort((a, b) => a.asset.fileName.localeCompare(b.asset.fileName) || a.asset.id - b.asset.id);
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
        {companions.map(({ asset: companion, label }) => (
          <li key={companion.id} className="flex items-center justify-between gap-4 py-2">
            <div className="flex min-w-0 items-center gap-2">
              <Link
                to={`/assets/${companion.id}`}
                className="min-w-0 truncate font-medium text-neutral-200 hover:underline"
              >
                {companion.fileName}
              </Link>
              {label && (
                <span className="shrink-0 rounded border border-neutral-700 bg-neutral-900 px-1.5 py-0.5 text-[10px] font-medium text-neutral-300">
                  {label}
                </span>
              )}
            </div>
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
