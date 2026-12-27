// Package audit owns the cross-cutting actor_audit log writes and reads
// for admin actions that aren't otherwise audited (scan start, settings
// PUT, storage location PUT, prune execute, restart, pairing lifecycle
// events that aren't already in companion_pairing_audit, ...).
//
// Distinct from internal/auth/users.WriteLoginAudit (PR #407's
// login_audit table), which is a domain-specific log keyed on the
// authentication surface (login success/failure, password reset).
// actor_audit is a cross-cutting event log keyed on whoever-did-what
// across any HTTP route or background worker; login_audit stays where
// it is so the existing login audit views keep working.
//
// The HTTP layer reads both tables through one merged
// GET /api/v1/audit?type=activity|login route; this package owns the
// activity (actor_audit) side.
package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/users"
)

// ActorKind is the discriminator for actor_audit.actor_kind. CHECK'd at
// the schema layer; values outside this set are rejected by SQLite.
const (
	ActorKindUser      = "user"
	ActorKindMachine   = "machine"
	ActorKindSystem    = "system"
	ActorKindAnonymous = "anonymous"
)

// Well-known event strings. Not enforced by the schema -- any string is
// allowed -- but consolidating the canonical names here keeps the audit
// views filterable without stringly-typed drift across handlers.
const (
	EventScanStarted        = "scan.started"
	EventScanFinished       = "scan.finished"
	EventScanCancelled      = "scan.cancelled"
	EventBackup             = "server.backup"
	EventRestart            = "restart.executed"
	EventSettingsUpdated    = "settings.updated"
	EventThumbnailsRetried  = "thumbnails.retried"
	EventLUTUploaded        = "lut.uploaded"
	EventLUTRemoved         = "lut.removed"
	EventProcessingRetried  = "processing.retried"
	EventStorageLocationPut = "storage_location.upserted"
	EventStorageLocationDel = "storage_location.deleted"
	EventPruneExecuted      = "prune.executed"
	EventPairingCreated     = "pairing.created"
	EventPairingRotated     = "pairing.rotated"
	EventPairingRevoked     = "pairing.revoked"
	EventPairingDeleted     = "pairing.deleted"
	// Pairing-scoped audit vocabulary (device_pairings_audit rows, not
	// the global actor_audit stream). SCREAMING names are part of the
	// operator-facing contract (docs/agent-api.md, SPA audit modal) --
	// do not rename to the dotted style used by the Event* constants above.
	EventPairCreated         = "PAIR_CREATED"
	EventKeyMinted           = "KEY_MINTED"
	EventKeyRotated          = "KEY_ROTATED"
	EventKeyAdopted          = "KEY_ADOPTED" // first use of a rotated key; older keys retired (00043)
	EventPairRevoked         = "PAIR_REVOKED"
	EventLabelRenamed        = "LABEL_RENAMED"
	EventDeleteDefaultSet    = "DELETE_DEFAULT_SET"
	EventCredentialsRevealed = "CREDENTIALS_REVEALED"
	// Admin Personal Access Tokens (issue #453 PR E).
	EventPATMinted           = "pat.minted"
	EventPATRevoked          = "pat.revoked"
	EventActorAuditExported  = "actor_audit.exported"
	EventAssetArchived       = "asset.archived"
	EventAssetRestored       = "asset.restored"
	EventAssetTrashed        = "asset.trashed"
	EventAssetPurged         = "asset.purged"
	EventInboxDismissed      = "inbox.dismissed"
	EventInboxRetried        = "inbox.retried"
	EventInboxFiled          = "inbox.filed"
	EventMovedToArchive      = "asset.moved_to_archive"
	EventAgentDeleteIgnored  = "agent.deletion_ignored"
	EventAgentDeleteApplied  = "agent.deletion_applied"
	EventAgentDeleteReview   = "agent.deletion_review"
	EventAgentRestoreApplied = "agent.restore_applied"
	EventAgentRestoreIgnored = "agent.restore_ignored"
	EventUserCreated         = "user.created"
	EventUserDisabled        = "user.disabled"
	EventUserEnabled         = "user.enabled"
	EventUserUpdated         = "user.updated"
	EventUserSessionsRevoked = "user.sessions_revoked"
	// A human CONFIRMED/REJECTED edge decision handed back to the review
	// queue (POST /api/v1/edges/{id}/reset-review).
	EventEdgeReviewReset = "edge.review_reset"
	// A human review decision on an edge (POST /api/v1/edges/{id}/confirm
	// and /reject). Written with the same details shape as
	// edge.review_reset, plus the reviewState the decision set. A manual
	// edge (POST /api/v1/edges) is born CONFIRMED and is also recorded as
	// edge.review_confirmed, with details.source = "manual".
	EventEdgeReviewConfirmed = "edge.review_confirmed"
	EventEdgeReviewRejected  = "edge.review_rejected"
	EventTagAdded            = "tag.added"
	EventTagRemoved          = "tag.removed"
	EventDescriptionSet      = "annotation.description_set"
	EventNoteSet             = "annotation.note_set"
	EventTagsReverted        = "tags.reverted"
	// A person setting or clearing (empty value) the user value of an
	// asset field (PUT /api/v1/assets/{id}/fields/{field}).
	EventFieldSet     = "field.set"
	EventFieldCleared = "field.cleared"
	// A person's on-demand metadata export (GET
	// /api/v1/export/metadata.csv and .zip, issue #744). The details name the
	// format and how many assets the export selected.
	EventMetadataExported = "metadata.exported"
	// The sidecar write-back (issue #745) writing or updating an XMP sidecar
	// beside an original. Written by the system actor; the details carry the
	// path, the location's mode and whether the file was created.
	EventSidecarWritten   = "sidecar.written"
	EventAssetsBulkEdited = "assets.bulk_edited"
	// A person setting or clearing an asset's manual location, and the
	// named-place lifecycle (PUT/DELETE /api/v1/assets/{id}/location,
	// /api/v1/places).
	EventLocationSet = "location.set"
	// A person setting or resetting one asset's capture time
	// (PUT/DELETE /api/v1/assets/{id}/capture-time).
	EventCaptureTimeSet   = "capture_time.set"
	EventCaptureTimeReset = "capture_time.reset"
	EventLocationCleared  = "location.cleared"
	EventPlaceCreated     = "place.created"
	EventPlaceUpdated     = "place.updated"
	EventPlaceDeleted     = "place.deleted"
	// Smart collections (saved asset-list searches, /api/v1/collections):
	// created, updated (renamed, query replaced, shared toggled) and
	// deleted, by the owner or, for a shared one, an admin.
	EventCollectionCreated      = "collection.created"
	EventCollectionUpdated      = "collection.updated"
	EventCollectionDeleted      = "collection.deleted"
	EventCollectionItemsChanged = "collection.items_changed"
	// EventCollectionPublishChanged is a publish rule switched on or off.
	EventCollectionPublishChanged = "collection.publish_changed"
	// EventPublishActivated is publishing being turned on.
	EventPublishActivated = "publish.activated"
	// EventPublishRulesApplied is the rules being applied to adopted exports.
	EventPublishRulesApplied = "publish.rules_applied"
	// A person accepting or turning down a proposed location (POST
	// /api/v1/location-suggestions/{id}/confirm and /reject). The
	// details carry the suggestion id, the point and the clip it came
	// from.
	EventLocationSuggestionConfirmed = "location.suggestion_confirmed"
	EventLocationSuggestionRejected  = "location.suggestion_rejected"
	// Face recognition (docs/people.md): a person naming, merging, hiding or
	// forgetting a recognised person, deciding a proposal, and the admin
	// rescan and wipe.
	EventFaceNamed     = "face.named"
	EventFaceMerged    = "face.merged"
	EventFaceHidden    = "face.hidden"
	EventFaceUnhidden  = "face.unhidden"
	EventFaceForgotten = "face.forgotten"
	EventFaceConfirmed = "face.confirmed"
	EventFaceRejected  = "face.rejected"
	EventFaceMoved     = "face.moved"
	EventFaceRescan    = "face.rescan"
	EventFaceRematch   = "face.rematch"
	EventFaceWiped     = "face.wiped"

	EventFaceNameSuggestionDismissed = "face.name_suggestion_dismissed"
	// EventFaceNotSamePerson is a person saying two face groups listed as
	// probably one person are not.
	EventFaceNotSamePerson = "face.not_same_person"
	// Tag rule lifecycle (docs/smart-search.md "Tag rules"): a person
	// creating, changing or deleting a rule that auto-tags footage
	// (/api/v1/tag-rules).
	EventTagRuleCreated = "tag_rule.created"
	EventTagRuleUpdated = "tag_rule.updated"
	EventTagRuleDeleted = "tag_rule.deleted"
	// EventTagRuleSuggestionsRun is an admin starting a tag-rule
	// suggestion job (docs/smart-search.md "Tag rule suggestions"); an
	// accepted suggestion is a tag_rule.created with "suggested": true.
	EventTagRuleSuggestionsRun = "tag_rule.suggestions_run"
	// EventCaptureTZBackfillRun is an admin starting the capture-time zone
	// backfill job (docs/configuration.md "Capture-time zones").
	EventCaptureTZBackfillRun = "metadata.capture_tz_backfill_run"

	// EventRepathApplied records one finished archive re-path run.
	EventRepathApplied = "repath.applied"

	// EventPublishOverridesChanged is a manual publish, unpublish, pin, unpin
	// or clear (docs/curation.md 7.1).
	EventPublishOverridesChanged = "publish.overrides_changed"

	// EventRetireActions is a keep, unpublish or trash on the review list
	// (docs/curation.md 7.4). Each trashed file also gets asset.trashed.
	EventRetireActions = "retire.actions"

	// EventUploadsRefiled records one applied "fix dates and folders of
	// uploads" run (never a dry run).
	EventUploadsRefiled = "uploads.refiled"
)

// Event is a typed event name. Anything that wants to write a new kind
// of event should add a constant here so the audit views stay
// filterable. Free-form event names are still allowed via
// Service.WriteActorAudit(..., event string, ...) for ad-hoc admin
// tools that legitimately need a one-off label, but the canonical
// names are the recommended path.
type Event struct {
	Name string
}

// Service is the per-process audit writer/reader. Holds the db handle
// and a cached reference to the users service for resolving Principal
// -> Attribution so each Write call doesn't have to plumb a user_id
// through the call site.
type Service struct {
	db    *db.DB
	users *users.Service
}

// NewService constructs an audit service. users may be nil for tests
// that don't exercise attribution; production code (cmd/branchdam)
// always wires it.
func NewService(database *db.DB, userSvc *users.Service) *Service {
	return &Service{db: database, users: userSvc}
}

// Entry is one row in actor_audit, in the shape the merged audit read
// route renders. Times are unix epoch seconds (matching the schema).
type Entry struct {
	ID           int64
	ActorUserID  sql.NullInt64
	ActorKind    string
	ActorName    string
	Event        string
	ResourceType string
	ResourceID   sql.NullString
	DetailsJSON  string
	CreatedAt    int64
	CreatedAtRFC time.Time
	// AuthProvider is the credential that acted: authentik, local, pat
	// or (later) oauth. Invalid for machine, system and anonymous rows,
	// and for rows written before the column existed.
	AuthProvider sql.NullString
	// PatID / PatName identify the personal access token when one was
	// used. PatName comes from user_pats.name and is empty when pat_id
	// was never set. A revoked token keeps its row, so the name still joins.
	PatID   sql.NullInt64
	PatName sql.NullString
}

// Filter is the input to ListActivity. Zero values mean "no filter on
// this column". SinceUnix / UntilUnix are inclusive lower / exclusive
// upper bounds (unix epoch seconds), matching the query.
type Filter struct {
	ActorUserID  sql.NullInt64
	ActorKind    string
	Event        string
	ResourceType string
	ResourceID   string
	SinceUnix    sql.NullInt64
	UntilUnix    sql.NullInt64
}

// WriteActorAudit logs a single actor_audit row. resourceID and
// details may be empty; details is serialized as JSON, with a "null"
// rendered as "{}" if the caller passes nil so the column's NOT NULL
// constraint is always satisfied.
//
// The actor_user_id + actor_kind + actor_name triple is derived from
// the Principal: an authenticated KindUser becomes ("user", name, uid);
// a KindMachine becomes ("machine", agent_id, ""); an
// unauthenticated request (e.g. the public healthz probe, a future
// anonymous public route) becomes ("anonymous", "", ""). The system
// user sentinel is "system" + ("system", "system", id). Callers that
// want to log a background event without a Principal should pass
// SystemActor instead of a Principal.
func (s *Service) WriteActorAudit(ctx context.Context, p auth.Principal, event, resourceType, resourceID string, details any) error {
	params, err := s.PrepareActorAudit(ctx, p, event, resourceType, resourceID, details)
	if err != nil {
		return err
	}
	return s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertActorAudit(ctx, params)
	})
}

// PrepareActorAudit resolves attribution before the caller's writer
// transaction. Resolving a user may itself write to the database.
func (s *Service) PrepareActorAudit(ctx context.Context, p auth.Principal, event, resourceType, resourceID string, details any) (sqlcgen.InsertActorAuditParams, error) {
	userID, kind, name := resolveActor(ctx, p, s.users)
	detailsJSON, err := marshalDetails(details)
	if err != nil {
		return sqlcgen.InsertActorAuditParams{}, fmt.Errorf("audit: marshal details: %w", err)
	}
	return sqlcgen.InsertActorAuditParams{
		ActorUserID:  sql.NullInt64{Int64: userID, Valid: userID != 0},
		ActorKind:    kind,
		ActorName:    name,
		Event:        event,
		ResourceType: resourceType,
		ResourceID:   sql.NullString{String: resourceID, Valid: resourceID != ""},
		DetailsJson:  detailsJSON,
		AuthProvider: auditAuthProvider(p, kind),
		PatID:        auditPatID(p),
	}, nil
}

// SystemActor is the Principal shape background workers should pass
// when calling WriteActorAudit: KindSystem, Authenticated=false,
// ExternalUID="system". resolveActor maps it to the cached system
// user Attribution so the row's actor_user_id matches the system
// sentinel id, and actor_kind/name carry "system"/"system" for
// display.
//
// For background workers that don't go through auth.Principal at all,
// pass this constant directly.
var SystemActor = auth.Principal{
	Kind:          auth.KindSystem,
	Name:          "system",
	ExternalUID:   "system",
	Authenticated: true,
}

// resolveActor returns (user_id, kind, name) for the Principal.
// Handles the special SystemActor mapping (above) and falls back to
// anonymous for empty Authenticated User principals.
func resolveActor(ctx context.Context, p auth.Principal, userSvc *users.Service) (int64, string, string) {
	switch {
	case p.Kind == auth.KindSystem:
		if userSvc != nil {
			// SystemActor only resolves correctly once EnsureSystemUser
			// has run; the boot sequence guarantees it before any
			// background worker starts. If it hasn't run yet (e.g. a
			// test), fall through to a kind-only log with id=0 so the
			// schema CHECK is still satisfied.
			if sys, err := userSvc.SystemUserSafe(); err == nil {
				return sys.ID, ActorKindSystem, sys.Username
			}
		}
		return 0, ActorKindSystem, "system"
	case p.Kind == auth.KindMachine:
		return 0, ActorKindMachine, p.Name
	case p.Kind == auth.KindUser && p.Authenticated && p.ExternalUID != "":
		if userSvc != nil {
			a, err := userSvc.ResolveOrCreate(ctx, p)
			if err == nil {
				return a.ID, ActorKindUser, p.Name
			}
		}
		return 0, ActorKindUser, p.Name
	}
	return 0, ActorKindAnonymous, ""
}

// marshalDetails serializes details as JSON. nil becomes "{}" so the
// column's NOT NULL DEFAULT '{}' constraint is always satisfied and
// downstream readers never have to handle null strings.
func marshalDetails(details any) (string, error) {
	if details == nil {
		return "{}", nil
	}
	b, err := json.Marshal(details)
	if err != nil {
		return "", err
	}
	if len(b) == 0 || string(b) == "null" {
		return "{}", nil
	}
	return string(b), nil
}

// ListActivity returns actor_audit rows matching filter, newest first.
// Pagination is offset-based; the route caps limit at 200 rows.
func (s *Service) ListActivity(ctx context.Context, f Filter, limit, offset int64) ([]Entry, int64, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	var entries []Entry
	var total int64
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		params := sqlcgen.ListActorAuditParams{
			ActorUserID:  nullableToInterface(f.ActorUserID),
			ActorKind:    emptyToNil(f.ActorKind),
			Event:        emptyToNil(f.Event),
			ResourceType: emptyToNil(f.ResourceType),
			ResourceID:   emptyToNil(f.ResourceID),
			SinceUnix:    nullableToInterface(f.SinceUnix),
			UntilUnix:    nullableToInterface(f.UntilUnix),
			Limit:        limit,
			Offset:       offset,
		}
		rows, err := q.ListActorAudit(ctx, params)
		if err != nil {
			return fmt.Errorf("list actor_audit: %w", err)
		}
		for _, r := range rows {
			entries = append(entries, Entry{
				ID:           r.ID,
				ActorUserID:  r.ActorUserID,
				ActorKind:    r.ActorKind,
				ActorName:    r.ActorName,
				Event:        r.Event,
				ResourceType: r.ResourceType,
				ResourceID:   r.ResourceID,
				DetailsJSON:  r.DetailsJson,
				CreatedAt:    r.CreatedAt,
				CreatedAtRFC: time.Unix(r.CreatedAt, 0).UTC(),
				AuthProvider: r.AuthProvider,
				PatID:        r.PatID,
				PatName:      r.PatName,
			})
		}
		countParams := sqlcgen.CountActorAuditParams{
			ActorUserID:  params.ActorUserID,
			ActorKind:    params.ActorKind,
			Event:        params.Event,
			ResourceType: params.ResourceType,
			ResourceID:   params.ResourceID,
			SinceUnix:    params.SinceUnix,
			UntilUnix:    params.UntilUnix,
		}
		c, err := q.CountActorAudit(ctx, countParams)
		if err != nil {
			return fmt.Errorf("count actor_audit: %w", err)
		}
		total = c
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return entries, total, nil
}

// auditAuthProvider is the value stored in actor_audit.auth_provider.
// A KindUser principal with an empty AuthProvider is forward-auth:
// principal.go documents that empty means authentik, and the column
// CHECK rejects an empty string. Machine, system and anonymous actors get NULL.
func auditAuthProvider(p auth.Principal, kind string) sql.NullString {
	if kind != ActorKindUser {
		return sql.NullString{}
	}
	provider := p.AuthProvider
	if provider == "" {
		provider = "authentik"
	}
	return sql.NullString{String: provider, Valid: true}
}

// auditPatID persists Principal.PATID when the request authenticated
// with a personal access token. Zero stays NULL.
func auditPatID(p auth.Principal) sql.NullInt64 {
	if p.PATID == 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: p.PATID, Valid: true}
}

// ErrInvalidPrincipal is returned by WriteActorAudit when the Principal
// is so malformed that no audit row should be written. Today nothing
// in WriteActorAudit returns it (any Principal shape produces a
// valid row); it's exported so callers that wrap WriteActorAudit can
// distinguish "audit write was skipped" from "audit write failed".
var ErrInvalidPrincipal = errors.New("audit: principal shape invalid")

func emptyToNil(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

func nullableToInterface(n sql.NullInt64) interface{} {
	if !n.Valid {
		return nil
	}
	return n.Int64
}
