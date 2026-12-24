// AttributionUser is one row from /api/v1/users (admin-only). Used by
// the asset list's "uploaded by" lookup and the pairing UI's
// "Owned by" selector. externalUid is the stable per-user id
// (Authentik X-Authentik-Uid); username is the denormalized display
// label, refreshed on every ResolveOrCreate.
export interface AttributionUser {
  id: number;
  authProvider: string;
  externalUid: string;
  username: string;
  email?: string;
  createdAt: number;
  lastSeenAt: number;
  isAdmin?: boolean;
  // True while a forward-jit account's last forward-auth sign-in carried no
  // admin group: its access tokens act as non-admin although isAdmin is set.
  idpAdminLost?: boolean;
  source?: string;
  disabledAt?: number;
  mfaEnabled?: boolean;
}

// GET /api/v1/users query. q searches username/email server-side; ids
// restricts the result to specific users (the asset list resolves the
// uploader names on its current page this way).
export interface ListUsersParams {
  limit?: number;
  offset?: number;
  q?: string;
  ids?: number[];
}

export interface ListUsersResponse {
  users: AttributionUser[];
  total: number;
}

export interface CreateUserInput {
  username: string;
  email?: string;
  password?: string;
  isAdmin?: boolean;
}

export interface CreateUserResponse {
  user: AttributionUser;
  temporaryPassword?: string;
  shownOnceNotice?: string;
}

export interface UpdateUserInput {
  isAdmin?: boolean;
}

export interface UpdateUserResponse {
  ok: boolean;
  user: AttributionUser;
}

export interface RevokeUserSessionsResponse {
  ok: boolean;
  id: number;
  revokedCount: number;
}
