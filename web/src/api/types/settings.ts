// Settings: a UI-set value takes precedence over config.yaml/.env, which
// stays the bootstrap -- see docs/configuration.md's precedence section.
// "value" is any because a field's runtime type varies with "type"
// (string/int/bool/stringList/pathRewriteList); never present for a secret field, use
// hasValue instead.
export type SettingsFieldType =
  | "string"
  | "int"
  | "bool"
  | "stringList"
  | "pathRewriteList"
  | "cameraClockOffsetList"
  | "cameraTimezoneList"
  | "cameraNameList";

export interface CameraClockOffset {
  camera: string;
  offsetSeconds: number;
}

export interface CameraTimezone {
  camera: string;
  timezone: string;
}

// One entry of the cameraNames setting: the model a file reports and the name
// its camera is stored under (a name equal to the camera switches a built-in
// default off).
export interface CameraName {
  camera: string;
  name: string;
}

// GET /api/v1/cameras: one item per distinct (make, raw model) among live
// assets, ordered by name then rawModel.
export type CameraNameSource = "default" | "user" | "none";

export interface CameraSummary {
  make: string;
  rawModel: string;
  name: string;
  source: CameraNameSource;
  count: number;
}

export interface CamerasResponse {
  cameras: CameraSummary[];
}

export type SettingsApplyMode = "live" | "restart" | "never";

export type SettingsFieldSource = "override" | "config";

export interface SettingsField {
  key: string;
  type: SettingsFieldType;
  label: string;
  group: string;
  value?: unknown;
  source: SettingsFieldSource;
  applyMode: SettingsApplyMode;
  secret: boolean;
  // True iff the UI should offer to fill this secret field with a fresh
  // random value instead of requiring the operator to paste one in.
  generatable?: boolean;
  hasValue?: boolean;
  editable: boolean;
  readOnlyReason?: string;
  pendingRestart?: boolean;
  doc?: string;
}

export interface SettingsResponse {
  fields: SettingsField[];
  pendingRestart: string[];
  secretsAvailable: boolean;
}

export interface PutSettingsRequest {
  set?: Record<string, unknown>;
  unset?: string[];
}

export interface NamingTemplateToken {
  name: string;
  label: string;
  example: string;
}

export interface NamingTemplatePreview {
  tokens: NamingTemplateToken[];
  errors: string[];
  paths: string[];
  example: boolean;
  framePath?: string;
}

export interface PostRestartResponse {
  ok: boolean;
}

// PostBackupResponse is POST /api/v1/backup: the file written into backups/
// next to the database.
export interface PostBackupResponse {
  name: string;
  sizeBytes: number;
}
