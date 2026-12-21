package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// --- /api/v1/audit ---

// AuditInput is the merged audit read query. The activity/login split
// mirrors the two underlying tables: actor_audit (cross-cutting admin
// event log) and login_audit (PR #407's local-auth login/reset log).
// type=login is only meaningful in local-auth deployments (it reads the
// login_audit table that PR #407 ships) -- forward-only deployments
// never write to it and a login query there returns an empty page.
type AuditInput struct {
	Type         string `query:"type" default:"activity" enum:"activity,login"`
	ActorUserID  int64  `query:"actorUserId" default:"0"`
	Event        string `query:"event"`
	ResourceType string `query:"resourceType"`
	ResourceID   string `query:"resourceId"`
	SinceUnix    int64  `query:"sinceUnix" default:"0"`
	UntilUnix    int64  `query:"untilUnix" default:"0"`
	Limit        int64  `query:"limit" default:"50" minimum:"1" maximum:"200"`
	Offset       int64  `query:"offset" default:"0" minimum:"0"`
}

type auditEntryOut struct {
	ID           int64  `json:"id"`
	Source       string `json:"source"`
	ActorUserID  *int64 `json:"actorUserId,omitempty"`
	ActorKind    string `json:"actorKind"`
	ActorName    string `json:"actorName"`
	Event        string `json:"event"`
	ResourceType string `json:"resourceType,omitempty"`
	ResourceID   string `json:"resourceId,omitempty"`
	DetailsJSON  string `json:"detailsJson,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	// AuthProvider, PatID and PatName are set on activity rows.
	// Login rows leave them empty. PatID is null when no token acted
	// (omitempty would drop the key; the activity contract is null).
	AuthProvider string `json:"authProvider,omitempty"`
	PatID        *int64 `json:"patId"`
	PatName      string `json:"patName,omitempty"`
}

type AuditOutput struct {
	Body struct {
		Entries []auditEntryOut `json:"entries"`
		Total   int64           `json:"total"`
	}
}

// handleAudit is the merged actor_audit + login_audit read endpoint.
// Returns 503 when no audit service is wired (every existing test).
// The merge is in Go: actor_audit comes from internal/audit; login_audit
// comes from internal/auth/users (PR #407). Newest-first, capped at 200.
//
// Admin-gated: login_audit exposes usernames, IPs, and user-agents; the
// merged view also includes every actor_audit row. Same stricter check
// as /api/v1/settings (#276) -- an unauthenticated reader or a machine
// principal must never see either side.
func (s *Server) handleAudit(ctx context.Context, in *AuditInput) (*AuditOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if s.audit == nil {
		return nil, huma.Error503ServiceUnavailable("audit service not configured")
	}
	var entries []auditEntryOut
	var total int64

	switch in.Type {
	case "activity":
		filter := auditPkg.Filter{}
		if in.ActorUserID > 0 {
			filter.ActorUserID = sql.NullInt64{Int64: in.ActorUserID, Valid: true}
		}
		if in.Event != "" {
			filter.Event = in.Event
		}
		if in.ResourceType != "" {
			filter.ResourceType = in.ResourceType
		}
		if in.ResourceID != "" {
			filter.ResourceID = in.ResourceID
		}
		if in.SinceUnix > 0 {
			filter.SinceUnix = sql.NullInt64{Int64: in.SinceUnix, Valid: true}
		}
		if in.UntilUnix > 0 {
			filter.UntilUnix = sql.NullInt64{Int64: in.UntilUnix, Valid: true}
		}
		rows, n, err := s.audit.ListActivity(ctx, filter, in.Limit, in.Offset)
		if err != nil {
			return nil, huma.Error500InternalServerError("list activity audit", err)
		}
		entries = make([]auditEntryOut, len(rows))
		for i, r := range rows {
			out := auditEntryOut{
				ID:        r.ID,
				Source:    "actor_audit",
				ActorKind: r.ActorKind,
				ActorName: r.ActorName,
				Event:     r.Event,
				CreatedAt: r.CreatedAt,
			}
			if r.ActorUserID.Valid {
				v := r.ActorUserID.Int64
				out.ActorUserID = &v
			}
			if r.ResourceID.Valid {
				out.ResourceID = r.ResourceID.String
				out.ResourceType = r.ResourceType
			}
			out.DetailsJSON = r.DetailsJSON
			if r.AuthProvider.Valid {
				out.AuthProvider = r.AuthProvider.String
			}
			if r.PatID.Valid {
				v := r.PatID.Int64
				out.PatID = &v
			}
			if r.PatName.Valid {
				out.PatName = r.PatName.String
			}
			entries[i] = out
		}
		total = n

	case "login":
		// login_audit lives in internal/auth/users (PR #407). Read it
		// directly through the same DB handle the audit package uses.
		rows, n, err := s.listLoginAudit(ctx, in)
		if err != nil {
			return nil, huma.Error500InternalServerError("list login audit", err)
		}
		entries = rows
		total = n

	default:
		return nil, huma.Error400BadRequest("type must be 'activity' or 'login'")
	}

	out := &AuditOutput{}
	out.Body.Entries = entries
	out.Body.Total = total
	return out, nil
}

// marshalLoginDetails builds the login_audit details JSON safely.
// Client-controlled fields (IP, UserAgent) are json.Marshal'd to prevent
// injection of quotes or backslashes that would break the JSON envelope.
func marshalLoginDetails(ip, userAgent string) string {
	type loginDetails struct {
		IP        string `json:"ip"`
		UserAgent string `json:"userAgent"`
	}
	b, err := json.Marshal(loginDetails{IP: ip, UserAgent: userAgent})
	if err != nil {
		return "{}"
	}
	return string(b)
}

// listLoginAudit reads login_audit directly through the db.Reader.
// Lives in this file rather than internal/audit because login_audit
// is owned by internal/auth/users (PR #407) -- this is the read side
// of the merged /api/v1/audit route.
// loginAuditResourceType is the resourceType every login_audit entry is
// reported under on /api/v1/audit?type=login.
const loginAuditResourceType = "login_source"

func (s *Server) listLoginAudit(ctx context.Context, in *AuditInput) ([]auditEntryOut, int64, error) {
	limit := in.Limit
	if limit > 200 {
		limit = 200
	}
	// The same filters the activity stream takes, mapped onto the
	// login_audit columns each entry is displayed from (see the DTO
	// mapping below): event = outcome, resourceId = source, actor =
	// user_id. Every login entry's resourceType is "login_source", so
	// any other resourceType matches nothing.
	if in.ResourceType != "" && in.ResourceType != loginAuditResourceType {
		return []auditEntryOut{}, 0, nil
	}
	var userID, outcome, source, since, until any
	if in.ActorUserID > 0 {
		userID = in.ActorUserID
	}
	if in.Event != "" {
		outcome = in.Event
	}
	if in.ResourceID != "" {
		source = in.ResourceID
	}
	if in.SinceUnix > 0 {
		since = in.SinceUnix
	}
	if in.UntilUnix > 0 {
		until = in.UntilUnix
	}
	rows, err := s.db.Reader.ListLoginAudit(ctx, sqlcgen.ListLoginAuditParams{
		Limit:     limit,
		Offset:    in.Offset,
		UserID:    userID,
		Outcome:   outcome,
		Source:    source,
		SinceUnix: since,
		UntilUnix: until,
	})
	if err != nil {
		return nil, 0, err
	}
	total, err := s.db.Reader.CountLoginAudit(ctx, sqlcgen.CountLoginAuditParams{
		UserID:    userID,
		Outcome:   outcome,
		Source:    source,
		SinceUnix: since,
		UntilUnix: until,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]auditEntryOut, len(rows))
	for i, r := range rows {
		e := auditEntryOut{
			ID:           r.ID,
			Source:       "login_audit",
			ActorKind:    "user",
			Event:        r.Outcome,
			ResourceType: loginAuditResourceType,
			ResourceID:   r.Source,
			ActorName:    r.UsernamePresented,
			DetailsJSON:  marshalLoginDetails(r.Ip, r.UserAgent),
			CreatedAt:    r.CreatedAt,
		}
		if r.UserID.Valid {
			v := r.UserID.Int64
			e.ActorUserID = &v
		}
		out[i] = e
	}
	return out, total, nil
}
