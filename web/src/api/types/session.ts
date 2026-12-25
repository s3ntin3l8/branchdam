export type PrincipalKind = "user" | "machine";

export interface Me {
  kind: PrincipalKind;
  name?: string;
  email?: string;
  groups?: string[];
  // authenticated is true iff Authentik asserted a username for this
  // request (X-Authentik-Username non-empty). mirrors Principal.Authenticated
  // in internal/auth/principal.go. Always false for kind="machine".
  authenticated: boolean;
  // isAdmin is the resolved admin verdict for browser principals -- true
  // for any authenticated user when authz.groups is empty (permit-all),
  // otherwise true iff one of the user's groups is listed. Machine
  // principals are never admin; an unauthenticated request is never admin.
  // Computed server-side via auth.IsAdmin, not derived client-side, so the
  // SPA doesn't need to know the configured group list.
  isAdmin: boolean;
  // isLocal + localUserId are populated when the request was
  // authenticated via the local session cookie (auth.mode local or
  // both). The SPA uses isLocal to decide whether a logout button
  // is meaningful -- a forward-only user can only be logged out by
  // their IdP, not by branchDAM.
  isLocal?: boolean;
  localUserId?: number;
  // attributionUserId is the resolved users.id for this Principal,
  // populated by /api/v1/me via internal/users.ResolveOrCreate. The
  // SPA pins it on /api/v1/assets?uploadedByUserId= for the "My
  // uploads" filter. 0 / undefined means attribution isn't wired
  // (forward-only deployments, machine principals, anonymous
  // requests) -- the filter is then disabled.
  attributionUserId?: number;
  // mfaRequired is true when the local user has MFA enrolled and
  // the current session has NOT yet been MFA-verified. The SPA
  // uses this to branch to the MFA challenge form on page load /
  // reload (review suggestion, PR #459 round-3 #1). Mirrors
  // MeOutput.Body.MFARequired in internal/httpapi/routes.go.
  mfaRequired?: boolean;
  // mfaVerified is true when the local user has MFA enrolled AND
  // the current session has been MFA-verified. Mirrors
  // MeOutput.Body.MFAVerified in internal/httpapi/routes.go.
  mfaVerified?: boolean;
  // mfaEnabled is true when the local user has a TOTP second factor
  // enrolled, whatever this session's state. The account page uses it to
  // offer set-up or disable. Mirrors MeOutput.Body.MFAEnabled.
  mfaEnabled?: boolean;
}

export interface SetupStatus {
  readyForSetup: boolean;
  mode: "forward" | "local" | "both";
}

export interface LoginInput {
  username: string;
  password: string;
}

export interface SetupAdminInput {
  username: string;
  email?: string;
  password: string;
}

// Password-reset (PR #409). /request is no-auth and always 200; the
// SPA can't tell from the response whether the email had a matching
// user (enumeration defense). The operator retrieves the token from
// the slog.WARN log line or the admin-UI pending-resets panel that
// ships in PR #408.
export interface PasswordResetRequestInput {
  email: string;
}

export interface PasswordResetRequestResponse {
  ok: boolean;
}

export interface PasswordResetConfirmInput {
  token: string;
  newPassword: string;
}

export interface PasswordResetConfirmResponse {
  ok: boolean;
}

// Admin-only. Empty body, the {id} is in the path. The response
// carries the new plaintext password exactly once -- the SPA must
// surface a "copy now or we won't show it again" reveal pattern.
export interface AdminResetPasswordInput {
  // Empty: the target user id is in the URL path.
  _placeholder?: never;
}

export interface AdminResetPasswordUser {
  id: number;
  username: string;
  email?: string;
  isAdmin: boolean;
  source: string;
  createdAt: number;
  createdBy: string;
  disabledAt?: number;
}

export interface AdminResetPasswordResponse {
  user: AdminResetPasswordUser;
  newPassword: string;
  shownOnceNotice: string;
}

// MFA (PR #410)

export interface MfaSetupResponse {
  otpauthURI: string;
  asciiQR: string;
  // qrSvg is an SVG QR code of otpauthURI (internal/qr). Omitted when
  // the server couldn't render one; the URI alone still works.
  qrSvg?: string;
}

export interface MfaEnableInput {
  code: string;
}

export interface MfaEnableResponse {
  ok: boolean;
  recoveryCodes: string[];
  notice: string;
}

export interface MfaChallengeInput {
  code: string;
}

export interface MfaChallengeResponse {
  ok: boolean;
}

export interface MfaDisableInput {
  password: string;
  code: string;
}

// Personal access tokens (internal/httpapi/pats.go). A live admin may
// mint any grantable scope list; a live non-admin may mint only mcp:read
// and mcp:enrich, and may list and revoke their own tokens. A non-MCP
// token authenticates only while its owner is still an admin, and
// mcp:review works only for an admin.

// PatScope mirrors auth.PATGrantableScopes. "*" is the full-access
// wildcard; "admin" covers every admin route without its own scope; the
// "mcp:*" scopes admit a token to /mcp and its tools.
export type PatScope =
  | "admin"
  | "pats:write"
  | "pairings:write"
  | "metrics:read"
  | "mcp:read"
  | "mcp:review"
  | "mcp:enrich"
  | "*";

export interface Pat {
  id: number;
  name: string;
  scopes: string[];
  createdAt: number;
  lastUsedAt?: number;
  expiresAt?: number;
  revokedAt?: number;
  hashedKeyPrefix: string;
}

export interface ListPatsResponse {
  pats: Pat[];
  total: number;
}

export interface CreatePatInput {
  name: string;
  scopes: string[];
  // Unix seconds; omit for a token that never expires.
  expiresAt?: number;
}

export interface CreatePatResponse {
  // Shown exactly once; the server never returns it again.
  plaintext: string;
  id: number;
  name: string;
  scopes: string[];
  createdAt: number;
  hashedKeyPrefix: string;
}

export interface LoginResponse {
  ok: boolean;
  mfaRequired?: boolean;
}
