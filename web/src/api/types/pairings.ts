// Companion pairing: per-device API keys for /api/v1/agent/*.
// Pairings are admin-managed via the SPA's /companion page. The
// pairing model has one row per device (server-minted unique agent_id)
// with N rows in device_pairing_keys (multi-key per device so rotation
// can have a grace window).
export interface CompanionPairingListItem {
  id: number;
  agentId: string;
  friendlyLabel: string;
  createdAtUnix: number;
  createdBy: string;
  revokedAtUnix?: number;
  activeKeyCount: number;
  deleteDefault: DeviceDeleteDefault;
  // The owner's account is disabled: the server refuses the device's
  // requests until an admin re-enables it.
  ownerDisabled: boolean;
  // What the device sent on its latest handshake.
  clientVersion?: string;
  // clientVersion is below agent.minClientVersion. The device is still served.
  clientOutdated: boolean;
}

// What a device delete without a scope does on the server: "ignore" keeps the
// server copy, "trash" moves it to the server trash, "ask" keeps it and lets
// the device ask the user later, "hide_and_review" keeps it, hides it from
// Immich and puts it on the review list.
export type DeviceDeleteDefault = "ignore" | "trash" | "ask" | "hide_and_review";

// UpdatePairing: PATCH /{id}. Admin only.
export interface UpdateCompanionPairingRequest {
  deleteDefault: DeviceDeleteDefault;
}

export interface UpdateCompanionPairingResponse {
  id: number;
  agentId: string;
  friendlyLabel: string;
  deleteDefault: DeviceDeleteDefault;
}

export interface CompanionPairingDetail {
  id: number;
  agentId: string;
  friendlyLabel: string;
  createdAtUnix: number;
  createdBy: string;
  revokedAtUnix?: number;
  deleteDefault: DeviceDeleteDefault;
  ownerDisabled: boolean;
  keys: CompanionPairingKey[];
  auditTail: CompanionPairingAuditItem[];
}

export interface CompanionPairingKey {
  id: number;
  keyPreview: string;
  createdAtUnix: number;
  expiresAtUnix?: number;
  revokedAtUnix?: number;
}

export interface CompanionPairingAuditItem {
  id: number;
  actor: string;
  event: string;
  detailsJson: string;
  createdAtUnix: number;
}

export interface CreateCompanionPairingRequest {
  friendlyLabel: string;
}

export interface CreateCompanionPairingResponse {
  pairingId: number;
  agentId: string;
  apiKey: string;
  keyPreview: string;
  pairingUrl: string;
  qrSvg: string;
  createdAtUnix: number;
}

export interface RotateCompanionPairingRequest {
  graceMinutes?: number;
}

export interface RotateCompanionPairingResponse {
  keyId: number;
  apiKey: string;
  keyPreview: string;
  pairingUrl: string;
  qrSvg: string;
  previousKeyExpiresAtUnix: number;
}

export interface RevokeCompanionPairingResponse {
  revokedAtUnix: number;
}

export interface DeleteCompanionPairingResponse {
  ok: boolean;
}

// RenamePairing: POST /{id}/rename -- action-style POST matching /rotate
// and /revoke. Allowed on revoked pairings (history rename is harmless).
export interface RenameCompanionPairingRequest {
  friendlyLabel: string;
}

export interface RenameCompanionPairingResponse {
  id: number;
  agentId: string;
  friendlyLabel: string;
  createdAtUnix: number;
  createdBy: string;
  revokedAtUnix?: number;
}

// PairingCredentials: GET /{id}/credentials -- re-displayable material
// for an existing pairing's current key. apiKey/pairingUrl are empty
// strings when the row has no sealed pairing_url (keyless server or
// pre-00034 legacy); keyPreview is always the newest active key's
// last-4. sealingEnabled is s.box != nil -- whether a secrets box is
// configured on this server *right now*, not row provenance. It only
// tells the SPA how to label an empty pairingUrl: true => "legacy row
// -- rotate to seal", false => "keyless server" (Hermes round 3/4).
// Cache-Control is always private, no-store (set by the server header).
export interface PairingCredentialsResponse {
  pairingId: number;
  agentId: string;
  friendlyLabel: string;
  apiKey: string;
  keyPreview: string;
  pairingUrl: string;
  qrSvg: string;
  sealingEnabled: boolean;
}

export interface ListPairingsResponse {
  pairings: CompanionPairingListItem[];
  total: number;
}

export interface PairingAuditResponse {
  events: CompanionPairingAuditItem[];
  total: number;
}
