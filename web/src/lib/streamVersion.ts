import type { Asset } from "../api/types";

// streamVersion is the cache-buster for an asset's stream URL: the content hash plus the generation
// version and regeneration stamp of its thumbnail.
export function streamVersion(asset: Asset): string | undefined {
  return [asset.fullHash ?? asset.fastHash, asset.thumbVersion, asset.thumbUpdatedAt].filter(Boolean).join("-") || undefined;
}
