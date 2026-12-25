// Mirrors internal/httpapi/routes_retire.go.

export type RetireTrigger = "REJECTED" | "USED_IN_FINAL" | "DEVICE_DELETE";
export type RetireState = "OPEN" | "KEPT" | "UNPUBLISHED" | "TRASHED" | "WITHDRAWN";
export type RetireAction = "keep" | "unpublish" | "trash";

export interface RetireFile {
  nodeId: number;
  fileName: string;
}

export interface RetireCandidate {
  id: number;
  nodeId: number;
  fileName: string;
  filePath: string;
  trigger: RetireTrigger;
  state: RetireState;
  finalNodeIds: number[];
  // The devices that deleted a DEVICE_DELETE file.
  agentIds: string[];
  usedInFinal: boolean;
  pairedWith?: RetireFile;
  resolvedBy?: number;
  resolvedAt?: number;
  createdAt: number;
  updatedAt: number;
}

export interface ListRetireParams {
  trigger?: RetireTrigger;
  state?: RetireState;
  afterId?: number;
  limit?: number;
}

export interface ListRetireResponse {
  items: RetireCandidate[];
  hasMore: boolean;
  nextAfterId?: number;
}

export interface RetireActionsRequest {
  ids: number[];
  action: RetireAction;
  // Trash only: report what would happen and change nothing.
  dryRun?: boolean;
}

export interface RetireResult {
  id: number;
  nodeId?: number;
  ok: boolean;
  error?: string;
  note?: string;
}

export interface RetireTrashSummary {
  files: number;
  bytes: number;
  deleteAfter?: number;
}

export interface RetireActionsResponse {
  succeeded: number;
  failed: number;
  results: RetireResult[];
  trash?: RetireTrashSummary;
}
