package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/pairing"
	"github.com/s3ntin3l8/branchdam/internal/secrets"
)

// Companion pairing API: /api/v1/companion/pairings/*.
//
// Mutating routes rely on the global auth.RequireAdmin middleware. The
// credential reveal surface (GET /{id}/credentials and GET
// /{id}/qr.svg) cannot: RequireAdmin passes GET/HEAD/OPTIONS before its
// Authenticated check, and those responses carry the plaintext API key.
// Both reveal handlers therefore call requireSettingsAdmin themselves --
// real authenticated browser admin only, same policy as GET/PUT
// /api/v1/settings (which also rejects KindMachine).

// --- request / response DTOs ---

type CreatePairingInput struct {
	Body struct {
		FriendlyLabel string `json:"friendlyLabel" minLength:"1" maxLength:"120"`
	}
}

type CreatePairingOutput struct {
	Body struct {
		PairingID     int64  `json:"pairingId"`
		AgentID       string `json:"agentId"`
		APIKey        string `json:"apiKey"`
		KeyPreview    string `json:"keyPreview"`
		PairingURL    string `json:"pairingUrl"`
		QRSVG         string `json:"qrSvg"`
		CreatedAtUnix int64  `json:"createdAtUnix"`
	}
}

type ListPairingsOutput struct {
	Body struct {
		Pairings []pairingListItemDTO `json:"pairings"`
		Total    int64                `json:"total"`
	}
}

type pairingListItemDTO struct {
	ID             int64  `json:"id"`
	AgentID        string `json:"agentId"`
	FriendlyLabel  string `json:"friendlyLabel"`
	CreatedAtUnix  int64  `json:"createdAtUnix"`
	CreatedBy      string `json:"createdBy"`
	RevokedAtUnix  *int64 `json:"revokedAtUnix,omitempty"`
	ActiveKeyCount int64  `json:"activeKeyCount"`
	// DeleteDefault is "ignore", "trash", "ask" or "hide_and_review": what a
	// device delete without a scope does on the server (see
	// docs/agent-api.md).
	DeleteDefault string `json:"deleteDefault"`
	// OwnerDisabled: the pairing's owner is disabled, so the device's
	// requests are refused (403 ACCOUNT_DISABLED) until re-enabled.
	OwnerDisabled bool `json:"ownerDisabled"`
	// ClientVersion is what the device sent on its latest handshake.
	ClientVersion string `json:"clientVersion,omitempty"`
	// ClientOutdated: ClientVersion is below agent.minClientVersion.
	ClientOutdated bool `json:"clientOutdated"`
}

type GetPairingInput struct {
	ID int64 `path:"id"`
}

type GetPairingOutput struct {
	Body struct {
		ID            int64                 `json:"id"`
		AgentID       string                `json:"agentId"`
		FriendlyLabel string                `json:"friendlyLabel"`
		CreatedAtUnix int64                 `json:"createdAtUnix"`
		CreatedBy     string                `json:"createdBy"`
		RevokedAtUnix *int64                `json:"revokedAtUnix,omitempty"`
		DeleteDefault string                `json:"deleteDefault"`
		OwnerDisabled bool                  `json:"ownerDisabled"`
		Keys          []pairingKeyDTO       `json:"keys"`
		AuditTail     []pairingAuditItemDTO `json:"auditTail"`
	}
}

type pairingKeyDTO struct {
	ID            int64  `json:"id"`
	KeyPreview    string `json:"keyPreview"`
	CreatedAtUnix int64  `json:"createdAtUnix"`
	ExpiresAtUnix *int64 `json:"expiresAtUnix,omitempty"`
	RevokedAtUnix *int64 `json:"revokedAtUnix,omitempty"`
}

type pairingAuditItemDTO struct {
	ID            int64  `json:"id"`
	Actor         string `json:"actor"`
	Event         string `json:"event"`
	DetailsJSON   string `json:"detailsJson"`
	CreatedAtUnix int64  `json:"createdAtUnix"`
}

type RotatePairingInput struct {
	ID   int64 `path:"id"`
	Body struct {
		GraceMinutes int `json:"graceMinutes,omitempty" minimum:"1" maximum:"10080"`
	}
}

type RotatePairingOutput struct {
	Body struct {
		KeyID                int64  `json:"keyId"`
		APIKey               string `json:"apiKey"`
		KeyPreview           string `json:"keyPreview"`
		PairingURL           string `json:"pairingUrl"`
		QRSVG                string `json:"qrSvg"`
		PreviousKeyExpiresAt int64  `json:"previousKeyExpiresAtUnix"`
	}
}

type RevokePairingInput struct {
	ID int64 `path:"id"`
}

type RevokePairingOutput struct {
	Body struct {
		RevokedAtUnix int64 `json:"revokedAtUnix"`
	}
}

type DeletePairingInput struct {
	ID int64 `path:"id"`
}

type DeletePairingOutput struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

type PairingAuditInput struct {
	ID     int64 `path:"id"`
	Limit  int64 `query:"limit" minimum:"1" maximum:"500" default:"100"`
	Offset int64 `query:"offset" minimum:"0" default:"0"`
}

type PairingAuditOutput struct {
	Body struct {
		Events []pairingAuditItemDTO `json:"events"`
		Total  int64                 `json:"total"`
	}
}

// RenamePairingInput is the POST /{id}/rename body. Action-style POST
// matches the existing /rotate and /revoke routes (no huma.Patch
// precedent in this codebase -- see registerCompanionPairings).
type RenamePairingInput struct {
	ID   int64 `path:"id"`
	Body struct {
		FriendlyLabel string `json:"friendlyLabel" minLength:"1" maxLength:"120"`
	}
}

type RenamePairingOutput struct {
	Body struct {
		ID            int64  `json:"id"`
		AgentID       string `json:"agentId"`
		FriendlyLabel string `json:"friendlyLabel"`
		CreatedAtUnix int64  `json:"createdAtUnix"`
		CreatedBy     string `json:"createdBy"`
		RevokedAtUnix *int64 `json:"revokedAtUnix,omitempty"`
	}
}

// UpdatePairingInput is the PATCH /{id} body.
type UpdatePairingInput struct {
	ID   int64 `path:"id"`
	Body struct {
		DeleteDefault string `json:"deleteDefault" enum:"ignore,trash,ask,hide_and_review"`
	}
}

// UpdatePairingOutput is the pairing after a PATCH.
type UpdatePairingOutput struct {
	Body struct {
		ID            int64  `json:"id"`
		AgentID       string `json:"agentId"`
		FriendlyLabel string `json:"friendlyLabel"`
		DeleteDefault string `json:"deleteDefault"`
	}
}

// PairingCredentialsOutput is GET /{id}/credentials: the re-displayable
// material for an existing pairing's current key. apiKey is parsed out
// of the sealed pairing URL (never a separate DB column) so the full
// credential set the create/rotate flows return once can be re-shown to
// an admin. pairingUrl and apiKey are empty strings when the row has no
// sealed pairing_url (keyless/legacy -- QR-only fallback).
// sealingEnabled is s.box != nil -- whether a secrets box is configured
// on this server *right now*, not row provenance. It only tells the SPA
// how to label an empty pairingUrl: true => "legacy row -- rotate to
// seal", false => "keyless server" (Hermes round 3/4).
// keyPreview is always the newest active key's last-4 from the DB.
// CacheControl is set to no-store: the response carries the plaintext
// API key and must not land in any shared cache.
type PairingCredentialsOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		PairingID      int64  `json:"pairingId"`
		AgentID        string `json:"agentId"`
		FriendlyLabel  string `json:"friendlyLabel"`
		APIKey         string `json:"apiKey"`
		KeyPreview     string `json:"keyPreview"`
		PairingURL     string `json:"pairingUrl"`
		QRSVG          string `json:"qrSvg"`
		SealingEnabled bool   `json:"sealingEnabled"`
	}
}

// --- registration ---

func (s *Server) registerCompanionPairings(api huma.API) {
	huma.Post(api, "/api/v1/companion/pairings", s.handleCreatePairing)
	huma.Get(api, "/api/v1/companion/pairings", s.handleListPairings)
	huma.Get(api, "/api/v1/companion/pairings/{id}", s.handleGetPairing)
	huma.Post(api, "/api/v1/companion/pairings/{id}/rotate", s.handleRotatePairing)
	huma.Post(api, "/api/v1/companion/pairings/{id}/revoke", s.handleRevokePairing)
	huma.Post(api, "/api/v1/companion/pairings/{id}/rename", s.handleRenamePairing)
	huma.Get(api, "/api/v1/companion/pairings/{id}/credentials", s.handlePairingCredentials)
	huma.Patch(api, "/api/v1/companion/pairings/{id}", s.handleUpdatePairing)
	huma.Delete(api, "/api/v1/companion/pairings/{id}", s.handleDeletePairing)
	huma.Get(api, "/api/v1/companion/pairings/{id}/audit", s.handlePairingAudit)
}

func (s *Server) pairingSvc() (*pairing.Service, error) {
	if s.pairingService == nil {
		return nil, huma.Error503ServiceUnavailable("companion pairing is not configured")
	}
	return s.pairingService, nil
}

func actorFromCtx(ctx context.Context) string {
	p, ok := auth.From(ctx)
	if !ok {
		return "system"
	}
	if p.Kind == auth.KindMachine {
		return p.Name
	}
	if p.Name == "" {
		return "user:anonymous"
	}
	return "user:" + p.Name
}

// --- handlers ---

// handleCreatePairing mints a new pairing + initial key + QR SVG. The
// plaintext key is returned exactly once. The pairing's owner_user_id
// is set from the creating request's resolved attribution user id
// (internal/users.ResolveOrCreate), so paired-device uploads attribute
// back to the human who paired them.
func (s *Server) handleCreatePairing(ctx context.Context, in *CreatePairingInput) (*CreatePairingOutput, error) {
	svc, err := s.pairingSvc()
	if err != nil {
		return nil, err
	}
	payloadFactory := s.qrPayloadFor(ctx)
	pairing, key, err := svc.CreatePairing(ctx, in.Body.FriendlyLabel, actorFromCtx(ctx), resolveActorUserID(ctx, s.attribution, s.log), payloadFactory)
	if err != nil {
		return nil, huma.Error500InternalServerError("create pairing", err)
	}
	out := &CreatePairingOutput{}
	out.Body.PairingID = pairing.ID
	out.Body.AgentID = pairing.AgentID
	out.Body.APIKey = key.Plaintext
	out.Body.KeyPreview = key.Preview
	out.Body.PairingURL = key.PayloadURL
	out.Body.QRSVG = string(key.QRSVG)
	out.Body.CreatedAtUnix = pairing.CreatedAt
	return out, nil
}

func (s *Server) handleListPairings(ctx context.Context, _ *struct{}) (*ListPairingsOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	svc, err := s.pairingSvc()
	if err != nil {
		return nil, err
	}
	// Soft cap for the SPA's unpaginated list. Homelab deployments rarely
	// exceed a dozen devices; this avoids unbounded reads without needing
	// a full pagination UX for an admin-only diagnostic page.
	const limit int64 = 200
	rows, err := svc.ListPairings(ctx, limit, 0)
	if err != nil {
		return nil, huma.Error500InternalServerError("list pairings", err)
	}
	total, err := svc.CountPairings(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("count pairings", err)
	}
	versionRows, err := s.db.Reader.ListDevicePairingClientVersions(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list client versions", err)
	}
	versions := make(map[string]string, len(versionRows))
	for _, v := range versionRows {
		versions[v.AgentID] = v.ClientVersion
	}
	minVersion := s.minClientVersion()
	out := &ListPairingsOutput{}
	out.Body.Pairings = make([]pairingListItemDTO, len(rows))
	for i, r := range rows {
		dto := pairingListItemDTO{
			ID:             r.ID,
			AgentID:        r.AgentID,
			FriendlyLabel:  r.FriendlyLabel,
			CreatedAtUnix:  r.CreatedAt,
			CreatedBy:      r.CreatedBy,
			ActiveKeyCount: r.ActiveKeyCount,
			DeleteDefault:  deleteDefaultOrAsk(r.DeleteDefault),
			OwnerDisabled:  r.OwnerDisabled,
			ClientVersion:  versions[r.AgentID],
			ClientOutdated: config.ClientVersionBelow(versions[r.AgentID], minVersion),
		}
		if r.RevokedAt.Valid {
			v := r.RevokedAt.Int64
			dto.RevokedAtUnix = &v
		}
		out.Body.Pairings[i] = dto
	}
	out.Body.Total = total
	return out, nil
}

// deleteDefaultOrAsk maps a row the startup fill has not reached (empty) to
// "ask", the value a new pairing gets.
func deleteDefaultOrAsk(v string) string {
	if v == "" {
		return pairing.DeleteDefaultAsk
	}
	return v
}

func (s *Server) handleGetPairing(ctx context.Context, in *GetPairingInput) (*GetPairingOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	svc, err := s.pairingSvc()
	if err != nil {
		return nil, err
	}
	p, err := svc.GetPairing(ctx, in.ID)
	if err != nil {
		if errors.Is(err, pairing.ErrPairingNotFound) {
			return nil, huma.Error404NotFound("pairing not found")
		}
		return nil, huma.Error500InternalServerError("get pairing", err)
	}
	keys, err := svc.ListKeys(ctx, p.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list keys", err)
	}
	audit, err := svc.ListAudit(ctx, p.ID, 5, 0)
	if err != nil {
		return nil, huma.Error500InternalServerError("list audit", err)
	}
	out := &GetPairingOutput{}
	out.Body.ID = p.ID
	out.Body.AgentID = p.AgentID
	out.Body.FriendlyLabel = p.FriendlyLabel
	out.Body.CreatedAtUnix = p.CreatedAt
	out.Body.CreatedBy = p.CreatedBy
	out.Body.DeleteDefault = deleteDefaultOrAsk(p.DeleteDefault)
	out.Body.OwnerDisabled = p.OwnerDisabled
	if p.RevokedAt.Valid {
		v := p.RevokedAt.Int64
		out.Body.RevokedAtUnix = &v
	}
	out.Body.Keys = make([]pairingKeyDTO, len(keys))
	for i, k := range keys {
		dto := pairingKeyDTO{
			ID:            k.ID,
			KeyPreview:    k.KeyPreview,
			CreatedAtUnix: k.CreatedAt,
		}
		if k.ExpiresAt.Valid {
			v := k.ExpiresAt.Int64
			dto.ExpiresAtUnix = &v
		}
		if k.RevokedAt.Valid {
			v := k.RevokedAt.Int64
			dto.RevokedAtUnix = &v
		}
		out.Body.Keys[i] = dto
	}
	out.Body.AuditTail = make([]pairingAuditItemDTO, len(audit))
	for i, a := range audit {
		out.Body.AuditTail[i] = pairingAuditItemDTO{
			ID:            a.ID,
			Actor:         a.Actor,
			Event:         a.Event,
			DetailsJSON:   a.Details,
			CreatedAtUnix: a.CreatedAt,
		}
	}
	return out, nil
}

func (s *Server) handleRotatePairing(ctx context.Context, in *RotatePairingInput) (*RotatePairingOutput, error) {
	svc, err := s.pairingSvc()
	if err != nil {
		return nil, err
	}
	grace := in.Body.GraceMinutes
	if grace <= 0 {
		grace = 24 * 60
	}
	payloadFactory := s.qrPayloadFor(ctx)
	key, expiresAt, err := svc.RotateKey(ctx, in.ID, actorFromCtx(ctx), grace, payloadFactory)
	if err != nil {
		if errors.Is(err, pairing.ErrPairingNotFound) {
			return nil, huma.Error404NotFound("pairing not found")
		}
		if errors.Is(err, pairing.ErrPairingRevoked) {
			return nil, huma.Error409Conflict("pairing is revoked; re-pair the device instead")
		}
		return nil, huma.Error500InternalServerError("rotate pairing", err)
	}
	out := &RotatePairingOutput{}
	out.Body.KeyID = key.ID
	out.Body.APIKey = key.Plaintext
	out.Body.KeyPreview = key.Preview
	out.Body.PairingURL = key.PayloadURL
	out.Body.QRSVG = string(key.QRSVG)
	out.Body.PreviousKeyExpiresAt = expiresAt
	return out, nil

}

func (s *Server) handleRevokePairing(ctx context.Context, in *RevokePairingInput) (*RevokePairingOutput, error) {
	svc, err := s.pairingSvc()
	if err != nil {
		return nil, err
	}
	revokedAt, err := svc.RevokePairing(ctx, in.ID, actorFromCtx(ctx))
	if err != nil {
		if errors.Is(err, pairing.ErrPairingNotFound) {
			return nil, huma.Error404NotFound("pairing not found")
		}
		return nil, huma.Error500InternalServerError("revoke pairing", err)
	}
	out := &RevokePairingOutput{}
	out.Body.RevokedAtUnix = revokedAt
	return out, nil
}

// handleRenamePairing updates a pairing's operator-facing friendly
// label. Allowed on revoked pairings too -- renaming history is
// harmless. Empty labels are rejected by the service (ErrEmptyLabel)
// as well as by the DTO's minLength, so both layers agree.
func (s *Server) handleRenamePairing(ctx context.Context, in *RenamePairingInput) (*RenamePairingOutput, error) {
	svc, err := s.pairingSvc()
	if err != nil {
		return nil, err
	}
	p, err := svc.RenamePairing(ctx, in.ID, in.Body.FriendlyLabel, actorFromCtx(ctx))
	if err != nil {
		if errors.Is(err, pairing.ErrPairingNotFound) {
			return nil, huma.Error404NotFound("pairing not found")
		}
		if errors.Is(err, pairing.ErrEmptyLabel) {
			return nil, huma.Error400BadRequest("friendlyLabel must not be empty")
		}
		return nil, huma.Error500InternalServerError("rename pairing", err)
	}
	out := &RenamePairingOutput{}
	out.Body.ID = p.ID
	out.Body.AgentID = p.AgentID
	out.Body.FriendlyLabel = p.FriendlyLabel
	out.Body.CreatedAtUnix = p.CreatedAt
	out.Body.CreatedBy = p.CreatedBy
	if p.RevokedAt.Valid {
		v := p.RevokedAt.Int64
		out.Body.RevokedAtUnix = &v
	}
	return out, nil
}

// handleUpdatePairing sets a pairing's device-delete default. Admin only
// (the global RequireAdmin gate covers PATCH; requireSettingsAdmin also
// refuses machine principals), audited as DELETE_DEFAULT_SET on the pairing.
func (s *Server) handleUpdatePairing(ctx context.Context, in *UpdatePairingInput) (*UpdatePairingOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	svc, err := s.pairingSvc()
	if err != nil {
		return nil, err
	}
	if in.Body.DeleteDefault == pairing.DeleteDefaultHideAndReview && !s.publishingOn() {
		return nil, huma.Error422UnprocessableEntity(
			"hide_and_review needs publishing to be on: while it is off nothing could hide the file")
	}
	p, err := svc.SetDeleteDefault(ctx, in.ID, in.Body.DeleteDefault, actorFromCtx(ctx))
	if err != nil {
		if errors.Is(err, pairing.ErrPairingNotFound) {
			return nil, huma.Error404NotFound("pairing not found")
		}
		if errors.Is(err, pairing.ErrInvalidDeleteDefault) {
			return nil, huma.Error422UnprocessableEntity("deleteDefault must be ignore, trash, ask or hide_and_review")
		}
		return nil, huma.Error500InternalServerError("update pairing", err)
	}
	out := &UpdatePairingOutput{}
	out.Body.ID = p.ID
	out.Body.AgentID = p.AgentID
	out.Body.FriendlyLabel = p.FriendlyLabel
	out.Body.DeleteDefault = p.DeleteDefault
	return out, nil
}

// handlePairingCredentials re-serves the full credential set for an
// existing pairing's current key (QR SVG, pairing URL, parsed API key).
// requireSettingsAdmin gates GET too -- RequireAdmin's global GET bypass
// would otherwise serve the plaintext key to any caller that reaches the
// port. Each successful read is recorded as a CREDENTIALS_REVEALED audit
// row (fail-closed: an audit failure returns 500 rather than leaking
// unaudited) and the response is no-store. Huma headers apply here
// because the response is JSON -- unlike GET qr.svg, which stays on the
// mux for image/svg+xml.
func (s *Server) handlePairingCredentials(ctx context.Context, in *GetPairingInput) (*PairingCredentialsOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	svc, err := s.pairingSvc()
	if err != nil {
		return nil, err
	}
	creds, err := svc.ActiveCredentials(ctx, in.ID)
	if err != nil {
		return nil, pairingCredentialError(err)
	}
	// Prefer the last-4 derived from the sealed pairing URL when it
	// decrypted cleanly; fall back to the DB key_preview (always set
	// by ActiveCredentials) for keyless/legacy rows with a NULL column
	// (Hermes round 3 -- never report Unavailable when a key exists).
	apiKey, keyPreview := "", creds.KeyPreview
	if creds.PairingURL != "" {
		if u, err := url.Parse(creds.PairingURL); err == nil {
			apiKey = u.Query().Get("key")
			if n := len(apiKey); n > 4 {
				keyPreview = apiKey[n-4:]
			} else if apiKey != "" {
				keyPreview = apiKey
			}
		}
	}
	// Record the reveal BEFORE responding: fail closed so credentials
	// are never served without a matching audit row.
	if err := svc.RecordCredentialReveal(ctx, in.ID, actorFromCtx(ctx), "credentials"); err != nil {
		return nil, huma.Error500InternalServerError("audit credential reveal", err)
	}
	out := &PairingCredentialsOutput{}
	out.Body.PairingID = in.ID
	out.Body.AgentID = creds.AgentID
	out.Body.FriendlyLabel = creds.FriendlyLabel
	out.Body.APIKey = apiKey
	out.Body.KeyPreview = keyPreview
	out.Body.PairingURL = creds.PairingURL
	out.Body.QRSVG = string(creds.QRSVG)
	out.Body.SealingEnabled = creds.SealingEnabled
	out.CacheControl = "private, no-store, max-age=0"
	return out, nil
}

// pairingCredentialError maps the ActiveCredentials/ActiveQRSVG error
// contract onto Huma statuses: 404 unknown pairing, 410 revoked or
// uncached key, 409 sealed under a different (or missing)
// BRANCHDAM_SECRET_KEY, 500 for anything else.
func pairingCredentialError(err error) error {
	switch {
	case errors.Is(err, pairing.ErrPairingNotFound):
		return huma.Error404NotFound("pairing not found")
	case errors.Is(err, pairing.ErrNoActiveKey):
		return huma.Error410Gone("pairing has no active key (revoked or expired)")
	case errors.Is(err, secrets.ErrDecryptFailed):
		return huma.Error409Conflict("credentials sealed under a different BRANCHDAM_SECRET_KEY; rotate to mint a fresh copy")
	case errors.Is(err, secrets.ErrUnavailable):
		return huma.Error500InternalServerError("BRANCHDAM_SECRET_KEY is not configured but sealed credentials exist; set it or rotate")
	default:
		return huma.Error500InternalServerError("read credentials", err)
	}
}

func (s *Server) handleDeletePairing(ctx context.Context, in *DeletePairingInput) (*DeletePairingOutput, error) {
	svc, err := s.pairingSvc()
	if err != nil {
		return nil, err
	}
	if err := svc.DeletePairing(ctx, in.ID, actorFromCtx(ctx)); err != nil {
		if errors.Is(err, pairing.ErrPairingNotFound) {
			return nil, huma.Error404NotFound("pairing not found")
		}
		if errors.Is(err, pairing.ErrPairingNotRevoked) {
			return nil, huma.Error409Conflict("pairing must be revoked before deletion")
		}
		return nil, huma.Error500InternalServerError("delete pairing", err)
	}
	out := &DeletePairingOutput{}
	out.Body.OK = true
	return out, nil
}

func (s *Server) handlePairingAudit(ctx context.Context, in *PairingAuditInput) (*PairingAuditOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	svc, err := s.pairingSvc()
	if err != nil {
		return nil, err
	}
	events, err := svc.ListAudit(ctx, in.ID, in.Limit, in.Offset)
	if err != nil {
		return nil, huma.Error500InternalServerError("list audit", err)
	}
	total, err := svc.CountPairingAudit(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("count audit", err)
	}
	out := &PairingAuditOutput{}
	out.Body.Events = make([]pairingAuditItemDTO, len(events))
	for i, e := range events {
		out.Body.Events[i] = pairingAuditItemDTO{
			ID:            e.ID,
			Actor:         e.Actor,
			Event:         e.Event,
			DetailsJSON:   e.Details,
			CreatedAtUnix: e.CreatedAt,
		}
	}
	out.Body.Total = total
	return out, nil
}

// --- non-Huma endpoints (mux-direct) ---

// handlePairingQRSVG serves the cached SVG for the current active key
// of a pairing. Registered directly on the mux because Huma's response
// model expects JSON; emitting image/svg+xml via Huma requires more
// indirection than this single endpoint warrants. Serving the SVG is a
// credential reveal (the QR encodes the API key): requireSettingsAdmin
// gates GET (RequireAdmin's global bypass would leave this open), and a
// successful read writes a CREDENTIALS_REVEALED audit row with channel
// "qr_svg" before the response -- same fail-closed contract as GET
// /credentials.
func (s *Server) handlePairingQRSVG(w http.ResponseWriter, r *http.Request) {
	if err := s.requireSettingsAdmin(r.Context()); err != nil {
		var statusErr huma.StatusError
		if errors.As(err, &statusErr) {
			writeJSONError(w, statusErr.GetStatus(), statusErr.Error())
		} else {
			writeJSONError(w, http.StatusForbidden, err.Error())
		}
		return
	}
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid pairing id", http.StatusBadRequest)
		return
	}
	svc, serr := s.pairingSvc()
	if serr != nil {
		http.Error(w, serr.Error(), http.StatusServiceUnavailable)
		return
	}
	svg, err := svc.ActiveQRSVG(r.Context(), id)
	if err != nil {
		switch {
		case errors.Is(err, pairing.ErrPairingNotFound):
			http.Error(w, "pairing not found", http.StatusNotFound)
		case errors.Is(err, pairing.ErrNoActiveKey):
			http.Error(w, "pairing has no active key (revoked or expired)", http.StatusGone)
		case errors.Is(err, secrets.ErrDecryptFailed):
			http.Error(w, "credentials sealed under a different BRANCHDAM_SECRET_KEY; rotate to mint a fresh copy", http.StatusConflict)
		case errors.Is(err, secrets.ErrUnavailable):
			// Same actionable detail as pairingCredentialError so the QR
			// endpoint never returns an opaque 500 (Hermes round 3).
			http.Error(w, "BRANCHDAM_SECRET_KEY is not configured but sealed credentials exist; set it or rotate", http.StatusInternalServerError)
		default:
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
		return
	}
	if err := svc.RecordCredentialReveal(r.Context(), id, actorFromCtx(r.Context()), "qr_svg"); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "private, no-store, max-age=0")
	_, _ = w.Write(svg)
}

// registerPairingDirectRoutes attaches the non-Huma endpoints to the mux.
// Called from Handler() alongside the Huma api registration.
func (s *Server) registerPairingDirectRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/companion/pairings/{id}/qr.svg", s.handlePairingQRSVG)
}

// qrPayloadFor returns a closure the pairing service uses to build the
// QR payload for a given (agent_id, plaintext key) pair. The service
// stays unaware of HTTP concerns (no net/http import in
// internal/pairing); this adapter bridges them. The returned closure
// reads scheme/host from values injected into ctx by the
// pairingForwarded middleware (X-Forwarded-Proto / X-Forwarded-Host),
// falling back to plain http + the listen address.
func (s *Server) qrPayloadFor(ctx context.Context) func(agentID, apiKey string) []byte {
	scheme := "http"
	if proto, ok := ctx.Value(forwardedProtoKey{}).(string); ok && proto != "" {
		scheme = proto
	}
	host := ""
	if h, ok := ctx.Value(forwardedHostKey{}).(string); ok && h != "" {
		host = h
	}
	if host == "" && s.cfg() != nil && s.cfg().ListenAddr != "" {
		host = "localhost" + s.cfg().ListenAddr
	}
	if host == "" {
		host = "localhost:8080"
	}
	return func(agentID, apiKey string) []byte {
		v := url.Values{}
		v.Set("server", scheme+"://"+host)
		v.Set("key", apiKey)
		v.Set("agent", agentID)
		return []byte("branchdam://?" + v.Encode())
	}
}

// pairingForwardedMiddleware injects X-Forwarded-Proto and
// X-Forwarded-Host into the request context so the Huma handlers
// (which only see context.Context, not *http.Request) can build
// QR payloads with the externally-reachable URL. The mobile app's
// parser expects branchdam://?server=…&key=…&agent=… where the
// server is reachable from the phone (Traefik's ForwardAuth normally
// sets these headers in front of /api/v1/*).
//
// The forwarded HOST is honoured only from an EXPLICITLY configured
// trusted proxy -- the same rule clientIP applies to X-Forwarded-For
// (see the comment there). This is deliberately stricter than
// isTrustedProxy's unset-list default, and it has to be: the host
// lands in the QR's server= value right next to the companion's
// plaintext API key, so a forged X-Forwarded-Host points a device's
// fresh key at whoever chose that host. isTrustedProxy's "nil means
// trust every source" is acceptable for header-rewriting conveniences
// that degrade gracefully when misconfigured; it is not acceptable for
// a value that becomes a credential destination.
//
// The forwarded PROTO is not gated the same way: it selects the
// scheme, not the destination, and gating it would break the
// TLS-terminating deployments this flow exists for -- the app sees
// plain HTTP from the proxy, so the public https:// scheme is only
// knowable from X-Forwarded-Proto. A forged scheme is a downgrade, not
// a redirection: the device still reaches the server, just without TLS.
func (s *Server) pairingForwardedMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		proxies := currentTrustedProxies(s)
		trusted := isTrustedProxy(r.RemoteAddr, proxies)
		// A forwarded host needs an allowlist that says who may set
		// it. With no list configured there is nobody to vouch for the
		// peer, so the header is ignored and the QR falls back to the
		// server's own listen address.
		hostTrusted := len(proxies) > 0 && trusted
		if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" && trusted {
			ctx = context.WithValue(ctx, forwardedProtoKey{}, proto)
		} else if r.TLS != nil {
			ctx = context.WithValue(ctx, forwardedProtoKey{}, "https")
		}
		if host := r.Header.Get("X-Forwarded-Host"); host != "" && hostTrusted {
			ctx = context.WithValue(ctx, forwardedHostKey{}, host)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type forwardedProtoKey struct{}
type forwardedHostKey struct{}
