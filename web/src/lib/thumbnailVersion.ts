// thumbnailVersion is the ?v= of a thumbnail URL: the regeneration stamp of the cached JPEG, so the
// URL changes when the thumbnail is regenerated (another size, a LUT or clock change) and a mounted
// <img> fetches the new one. The server marks the response immutable only when v is exactly this
// string (thumbnailURLVersion in internal/httpapi/routes.go; both are tested against
// thumbnailVersion.cases.json), so every thumbnail URL has to take its version from here.
export function thumbnailVersion(thumb: { thumbUpdatedAt?: number } | undefined): string | undefined {
  return thumb?.thumbUpdatedAt ? String(thumb.thumbUpdatedAt) : undefined;
}
