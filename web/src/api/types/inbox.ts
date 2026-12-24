// Mirrors internal/httpapi/routes_inbox.go.

export type InboxState = "WAITING" | "HELD" | "FILED" | "DISMISSED" | "FAILED";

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
  createdAt: number;
  updatedAt: number;
}

export interface ListInboxResponse {
  items: InboxItem[];
}
