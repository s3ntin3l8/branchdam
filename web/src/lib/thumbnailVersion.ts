import type { Asset } from "../api/types";

// thumbnailVersion is the cache-buster for an asset's thumbnail URL: the
// content hash plus the generation version and regeneration stamp of its cached JPEG, so the URL also
// changes when the thumbnail is regenerated (another size, a LUT or clock change) and a mounted
// <img> fetches the new one.
export function thumbnailVersion(asset: Asset): string | undefined {
  return [asset.fullHash ?? asset.fastHash, asset.thumbVersion, asset.thumbUpdatedAt].filter(Boolean).join("-") || undefined;
}
