// AuditEntry is the merged row shape returned by /api/v1/audit. Source
// discriminates actor_audit (cross-cutting admin event log) from
// login_audit (PR #407's local-auth login/reset log); the route merges
// them via ?type=activity|login.
export interface AuditEntry {
  id: number;
  source: "actor_audit" | "login_audit";
  actorUserId?: number;
  actorKind: string;
  actorName: string;
  event: string;
  resourceType?: string;
  resourceId?: string;
  detailsJson?: string;
  createdAt: number;
  // Activity rows only. authProvider is authentik, local, pat or oauth.
  // patId is null when no personal access token acted. patName is the
  // token's name when patId is set.
  authProvider?: string;
  patId?: number | null;
  patName?: string;
}

export interface AuditQueryParams {
  type?: "activity" | "login";
  actorUserId?: number;
  event?: string;
  resourceType?: string;
  resourceId?: string;
  sinceUnix?: number;
  untilUnix?: number;
  limit?: number;
  offset?: number;
}
