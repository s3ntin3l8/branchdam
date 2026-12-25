// Mirrors internal/httpapi/routes_inbox.go.

export type InboxState = "WAITING" | "HELD" | "FILED" | "DISMISSED" | "FAILED";

export interface InboxCandidate {
  nodeId: number;
  fileName: string;
  filePath: string;
}

export interface InboxItem {
  id: number;
  fileName: string;
  path: string;
  originKind: string;
  agentId?: string;
  sizeBytes: number;
  fullHash?: string;
  state: InboxState;
  reason?: string;
  filedNodeId?: number;
  candidates?: InboxCandidate[];
  createdAt: number;
  updatedAt: number;
}

export interface ListInboxResponse {
  items: InboxItem[];
  // Whether a storage location is marked inbox: true.
  configured: boolean;
}

export interface FileInboxItemRequest {
  as: "edit" | "final";
  // Required with as: "edit".
  originalId?: number;
}
