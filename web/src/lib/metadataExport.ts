import type { AssetQueryParams } from "../api/types";
import { assetFilterQuery } from "./assetQuery";

// The formats the metadata export offers (internal/httpapi/metadata_export.go).
export type MetadataExportFormat = "csv" | "zip";

export interface MetadataExportQuery extends AssetQueryParams {
  // ids is the asset list's current page selection. The server reads a
  // selection as exactly those assets and ignores the filter params.
  ids?: number[];
}

// metadataExportUrl is the GET the asset list's "Export metadata" menu links
// to: the current filter, or the current selection, as CSV or as a ZIP of
// standalone XMP sidecars. The response is a download, so the link is a plain
// href rather than a fetch the SPA would buffer.
export function metadataExportUrl(format: MetadataExportFormat, params: MetadataExportQuery = {}): string {
  const qs =
    params.ids && params.ids.length > 0
      ? new URLSearchParams({ ids: params.ids.join(",") })
      : assetFilterQuery(params);
  const query = qs.toString();
  return `/api/v1/export/metadata.${format}${query ? `?${query}` : ""}`;
}

// The server's limits on an ids= selection. They mirror maxExportSelection
// and the ExportMetadataInput.IDs maxLength in internal/httpapi/metadata_export.go;
// keep the two in sync.
export const MAX_EXPORT_SELECTION = 1000;
export const MAX_EXPORT_IDS_LENGTH = 8192;

// selectionFitsExport reports whether a selection can be sent as ids=: at most
// MAX_EXPORT_SELECTION ids, and a comma-joined list of at most
// MAX_EXPORT_IDS_LENGTH characters. A larger one would come back as a 422.
export function selectionFitsExport(ids: number[]): boolean {
  return ids.length <= MAX_EXPORT_SELECTION && ids.join(",").length <= MAX_EXPORT_IDS_LENGTH;
}
