// POST /api/v1/trash/purge (internal/httpapi/trash_purge.go): permanently
// deletes trashed assets. A purged asset's bytes are unlinked and it drops
// out of every asset list, the TRASHED filter included; restore refuses it.
/** POST /api/v1/assets/{id}/trash body. */
export interface TrashAssetRequest {
  keepExports: boolean;
  /**
   * true queues a removal on each paired device that holds a copy of every
   * node the trash moves; false queues none. Omitted: the server's
   * trash.removeFromDevicesDefault setting decides.
   */
  removeFromDevices?: boolean;
}

export interface PurgeTrashRequest {
  assetIds?: number[];
  // all deletes every trashed asset the caller may delete (their own
  // uploads; an admin: every one).
  all?: boolean;
  // afterId resumes a batched purge (the previous response's nextAfterId).
  afterId?: number;
}

// The server works in bounded batches (so a request answers inside its
// write timeout): while hasMore, send the request again with
// afterId = nextAfterId.
export interface PurgeTrashResponse {
  purged: number[];
  skipped: { assetId: number; reason: string }[];
  hasMore: boolean;
  nextAfterId: number;
}
