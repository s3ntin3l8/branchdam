// Who wrote a tag. Precedence on the one row per (asset, tag):
// user > assistant > catalog (a pick or reject flag from a desktop photo
// catalog) > embedded (a keyword in the file) > auto (a machine tag) >
// lineage (copied down from sourceNodeId).
export type TagSource = "user" | "assistant" | "catalog" | "embedded" | "lineage" | "auto";

export type AnnotationSource = "user" | "assistant";

// The editable descriptive fields (GET/PUT /api/v1/assets/{id}/fields).
export type AssetFieldName = "rating" | "pick" | "label" | "title" | "caption" | "creator" | "copyright";

// Precedence: user > catalog (a desktop photo catalog's rating or label) >
// assistant > embedded (the file's own value).
export type AssetFieldSource = "user" | "catalog" | "assistant" | "embedded";

// The pick field's values. "none" is a stored choice that outranks a catalog's
// or the file's flag; only a person sets it.
export const ASSET_PICK_VALUES = [
  { value: "pick", label: "Pick" },
  { value: "none", label: "None" },
  { value: "reject", label: "Reject" },
] as const;
export type AssetPickValue = (typeof ASSET_PICK_VALUES)[number]["value"];

// The colour labels a user may set.
export const ASSET_FIELD_LABELS = ["Red", "Yellow", "Green", "Blue", "Purple"] as const;

export interface AssetFieldValue {
  value: string;
  source: AssetFieldSource;
  userId?: number;
  updatedAt: number;
}

export interface AssetField {
  field: AssetFieldName;
  // The highest-precedence source's value; null when no source has one.
  effective: AssetFieldValue | null;
  // Every source's value, highest precedence first.
  sources: AssetFieldValue[];
}

export interface AssetTag {
  id: number;
  nodeId: number;
  tag: string;
  source: TagSource;
  createdByUserId: number;
  patId?: number;
  createdAt: number;
  confidence?: number;
  model?: string;
  sourceNodeId?: number;
}

export interface AssetAnnotation {
  id: number;
  nodeId: number;
  kind: "description" | "note";
  text: string;
  source: AnnotationSource;
  model?: string;
  createdByUserId: number;
  patId?: number;
  createdAt: number;
  updatedAt: number;
}

export interface TagCount {
  tag: string;
  count: number;
}

export interface RevertAssistantTagsResult {
  tagsRemoved: number;
  annotationsRemoved: number;
}
