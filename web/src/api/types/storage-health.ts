import type { StorageLocation, StorageLocationSafeField } from "./config";

export interface StorageLocationHealth {
  id: number;
  name: string;
  rootPath: string;
  tier: StorageLocation["tier"];
  readOnly: boolean;
  prunable: boolean;
  isActive: boolean;
  isVirtual?: boolean;
  // watch/sweep/sweepIntervalSecs/cacheTtlHours are the effective (config,
  // with any override applied) values -- all restart-required, so this can
  // legitimately differ from what's actually running until the next
  // restart.
  watch: boolean;
  sweep: boolean;
  sweepIntervalSecs: number;
  cacheTtlHours: number;
  // writeSidecars is the effective sidecar write-back mode: "off",
  // "create" or "merge", merged from config.yaml and any
  // storageLocation.* override. Unlike the four fields above it applies
  // live -- the writer reads the override before its next write. Always
  // sent by the server; optional here so older fixtures stay valid.
  writeSidecars?: "off" | "create" | "merge";
  // disabled is sourced from an "enabled": false override, distinct from
  // isActive (which reflects whether the mount resolved at startup) -- an
  // operator who disabled a location sees this immediately, isActive only
  // catches up on the next restart's seed.
  disabled: boolean;
  // overriddenFields lists which safe fields currently have a live
  // override -- the only way to know whether "Reset to config" would do
  // anything, since every field above already reports the merged value
  // with no per-field provenance.
  overriddenFields: StorageLocationSafeField[];
  // pendingRestart: an edit made since the running process booted that a
  // restart will apply. Unlike overriddenFields it clears after the
  // restart, while the override itself persists. Always sent by the
  // server; optional here so fixtures that predate it stay valid.
  pendingRestart?: boolean;
  nodeCount: number;
  // Always sent by the server; optional here so fixtures that predate it stay valid.
  indexedBytes?: number;
  trashedBytes?: number;
  totalBytes: number;
  usedBytes: number;
  freeBytes: number;
  isDegraded: boolean;
  degradedMessage?: string;
  // maxConcurrentReads is the effective hash-stage read cap the scan
  // producer enforces for this location (storageLocations[].maxConcurrentReads);
  // 0 means unlimited. Always sent by the server; optional here so fixtures
  // that predate it stay valid.
  maxConcurrentReads?: number;
  // watcher* mirror the server's watcher telemetry for this location:
  // how many events the watch queue currently holds, how many it has
  // dropped, how many times the watcher has been restarted after dying,
  // and the error of its most recent failed attempt. watcherLastError is
  // omitted when the watcher has never failed.
  watcherBacklog?: number;
  watcherDroppedEvents?: number;
  watcherRestartCount?: number;
  watcherLastError?: string;
  // Directories the running watcher could not watch (inotify limit). Always
  // sent by the server; optional here so fixtures that predate it stay valid.
  unwatchedDirectories?: number;
}

// QueueStageDepth is one ingest stage's worker-pool depth: how many jobs are
// buffered in its queue, how many are submitted and not yet finished (so
// including jobs still queued), the queue's capacity, and its worker count.
export interface QueueStageDepth {
  queued: number;
  inFlight: number;
  capacity: number;
  workers: number;
}

// IngestQueues is the per-stage shape /api/v1/progress and /api/v1/jobs
// return as `queues`, and that storage-health embeds: the hash stage (file
// I/O, ingest.hashWorkers) and the probe stage (exiftool/ffprobe/perceptual
// hashes, ingest.probeWorkers). One shape, so a new per-stage metric is added
// once.
export interface IngestQueues {
  hash: QueueStageDepth;
  probe: QueueStageDepth;
}

export interface StorageQueueHealth extends IngestQueues {
  runningScanJobs: number;
  // Live nodes the full hash policy wants a full_hash on that have none
  // yet (Tier-3 masters by default); each blocks pruning of its proxies
  // until the background backfill has hashed it.
  hashBackfillBacklog?: number;
}

export interface AgentScratchHealth {
  agentId: string;
  label: string;
  clientVersion: string;
  timestampUnix: number;
  mountPath: string;
  totalBytes: number;
  freeBytes: number;
  usedBytes: number;
  mirrorsSizeBytes: number;
  renderCacheSizeBytes: number;
  proxiesSizeBytes: number;
  prunableBytes: number;
  lastPruneTimestampUnix: number;
  lastReclaimedBytes: number;
  lastPruneDurationMs: number;
  prunedItemCounts: Record<string, number>;
  isLowSpace: boolean;
  isCriticalSpace: boolean;
  isStale: boolean;
}

export type PhoneNetworkType = "wifi" | "cellular" | "none";

// The latest `mobile` telemetry report of a paired phone. safeToFree* is the
// device-reported figure, capped server-side by backedUp* and by the device's
// live nodes the server holds with a server-computed hash.
export interface PhoneTelemetry {
  timestampUnix: number;
  reportedAtUnix: number;
  totalBytes: number;
  freeBytes: number;
  usedBytes: number;
  pendingQueueCount: number;
  failedQueueCount: number;
  backedUpBytes: number;
  backedUpCount: number;
  safeToFreeBytes: number;
  safeToFreeCount: number;
  batteryLevel: number;
  isCharging: boolean;
  networkType: PhoneNetworkType;
}

// A paired phone on Storage health, keyed by its pairing. A *Unix field of 0
// means never. `telemetry` is absent until the phone has reported.
export interface PhoneHealth {
  agentId: string;
  label: string;
  pairedAtUnix: number;
  lastSeenUnix: number;
  lastUploadUnix: number;
  uploadCount: number;
  isStale: boolean;
  telemetry?: PhoneTelemetry;
}

// An active pairing that has not sent a status report yet, so the server does
// not classify it as a workstation or a phone. A *Unix field of 0 means never.
export interface UnreportedPairing {
  agentId: string;
  label: string;
  pairedAtUnix: number;
  lastSeenUnix: number;
  lastUploadUnix: number;
  uploadCount: number;
}

export interface StorageHealth {
  locations: StorageLocationHealth[];
  queues: StorageQueueHealth;
  agents?: AgentScratchHealth[];
  phones?: PhoneHealth[];
  unreported?: UnreportedPairing[];
}

export type StorageLocationMediaKind =
  | "photo"
  | "raw"
  | "video"
  | "proxy"
  | "audio"
  | "sidecar"
  | "project"
  | "other";

export interface StorageLocationKindStats {
  kind: StorageLocationMediaKind;
  count: number;
  bytes: number;
}

export interface StorageLocationLifecycleStats {
  count: number;
  bytes: number;
}

export interface StorageLocationLargestFile {
  nodeId: number;
  fileName: string;
  bytes: number;
}

export interface StorageServerDataStats {
  databaseBytes: number;
  thumbnailBytes: number;
  thumbnailBytesAt: number;
}

export interface StorageLocationStats {
  kinds: StorageLocationKindStats[];
  missing: StorageLocationLifecycleStats;
  trashed: StorageLocationLifecycleStats;
  largestFiles: StorageLocationLargestFile[];
  serverData: StorageServerDataStats;
}
