import type { Asset } from "../api/types";

// thumbnailVersion is the cache-buster for an asset's thumbnail URL: the
// content hash plus the generation version of its cached JPEG, so the URL also
// changes when the thumbnail is regenerated at another size and a mounted
// <img> fetches the new one.
export function thumbnailVersion(asset: Asset): string | undefined {
  return [asset.fullHash ?? asset.fastHash, asset.thumbVersion].filter(Boolean).join("-") || undefined;
}
