export interface PruneRequest {
  storageLocationId: number;
  nodeIds?: number[];
  // Defaults to false (dry-run) when omitted -- an empty request must
  // plan, never purge.
  execute?: boolean;
}

export interface PruneCandidate {
  nodeId: number;
  filePath: string;
  sizeBytes: number;
  purged: boolean;
  // The file had already vanished: marked missing, nothing deleted.
  gone?: boolean;
  error?: string;
}

export interface PruneResponse {
  executed: boolean;
  candidates: PruneCandidate[];
}

export type RepathPlanStatus = "move" | "collision" | "read_only" | "skipped";

export interface RepathPlanRequest {
  storageLocationId: number;
  pathPrefix?: string;
  limit?: number;
  offset?: number;
}

export interface RepathPlanItem {
  nodeId?: number;
  from: string;
  to: string;
  status: RepathPlanStatus;
  reason?: string;
  sourceFingerprint?: string;
}

export interface RepathPlanCounts {
  move: number;
  collision: number;
  read_only: number;
  skipped: number;
}

export interface RepathPlanResponse {
  items: RepathPlanItem[];
  counts: RepathPlanCounts;
  fingerprint: string;
}

// One previewed move. A plan item can be sent back unchanged; the server
// ignores status and reason.
export interface RepathApplyItem {
  nodeId?: number;
  from: string;
  to: string;
  status?: RepathPlanStatus;
  reason?: string;
  sourceFingerprint?: string;
}

// Applying moves archive files. Editing projects and other tools that point at
// the old paths lose their media and need relinking; branchDAM does not update
// them and there is no undo. The UI must say so before calling applyRepath.
export interface RepathApplyRequest {
  storageLocationId: number;
  pathPrefix?: string;
  // The previewed "move" items; a group moves only if all of its files are listed.
  items: RepathApplyItem[];
}

export interface RepathSkippedItem {
  nodeId?: number;
  from: string;
  to: string;
  reason: string;
}

// The running re-path, or the last one since the server started. Counts are files.
export interface RepathStatus {
  running: boolean;
  storageLocationId?: number;
  pathPrefix?: string;
  total: number;
  moved: number;
  skipped: number;
  // At most 1000 entries; skipped counts them all.
  skippedItems: RepathSkippedItem[];
  error?: string;
  startedAtUnix?: number;
  finishedAtUnix?: number;
}
