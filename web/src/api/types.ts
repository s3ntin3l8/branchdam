// Mirrors internal/httpapi/routes.go's DTOs exactly -- field names,
// optionality, and shape. Keep in sync by hand until PR 10+ adds an
// OpenAPI-generated client from Huma's /openapi.json.
//
// Per-domain modules live under ./types/. Add a new DTO to the matching
// module, and add a line below only for a new module.

export * from "./types/session";
export * from "./types/config";
export * from "./types/assets";
export * from "./types/enrichment";
export * from "./types/processing";
export * from "./types/graph";
export * from "./types/location-suggestions";
export * from "./types/scans";
export * from "./types/storage-health";
export * from "./types/prune-repath";
export * from "./types/pairings";
export * from "./types/asset-query";
export * from "./types/locations";
export * from "./types/tags";
export * from "./types/collections";
export * from "./types/saved-filters";
export * from "./types/tag-rules";
export * from "./types/settings";
export * from "./types/users";
export * from "./types/audit";
export * from "./types/faces";
export * from "./types/trash";
export * from "./types/inbox";
export * from "./types/publish";
export * from "./types/retire";
