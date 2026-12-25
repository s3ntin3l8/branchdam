package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/secrets"
	"github.com/s3ntin3l8/branchdam/internal/settings"
)

// requireSettingsAdmin gates both GET and PUT on the same policy: a real,
// authenticated user principal who passes auth.IsAdmin: a local-session
// user with users.is_admin set, or a forward-auth user in an allowed admin
// group (or any forward-auth user when the list is empty, the
// solo-homelab default). This is
// deliberately stricter than the global auth.RequireAdmin middleware every
// other route runs under, in two ways: RequireAdmin passes ANY browser
// principal (even unauthenticated) on GET, and passes a machine principal
// unconditionally regardless of method. Both are wrong here -- an
// unauthenticated reader must not see the whole resolved config, and an
// agent holding only its API key must never read or write settings, on any
// method. See docs/configuration.md's precedence section.
func (s *Server) requireSettingsAdmin(ctx context.Context) error {
	p, ok := auth.From(ctx)
	if !ok {
		return huma.Error403Forbidden("authentication required")
	}
	if p.Kind == auth.KindMachine {
		// Neutral wording: this gate is shared by settings, companion
		// credential reveal, restart, etc. — don't name one surface.
		return huma.Error403Forbidden("agent principals may not access this resource")
	}
	var allowedGroups []string
	if cfg := s.cfg(); cfg != nil {
		allowedGroups = cfg.Authz.Groups
	}
	localView, _ := auth.FromUser(ctx)
	if !auth.IsAdmin(p, allowedGroups, localView) {
		return huma.Error403Forbidden("admin authorization required")
	}
	return nil
}

// principalName returns the current request's principal name, or "" for
// an unauthenticated/machine principal -- app_settings.updated_by's
// NOT NULL DEFAULT ” column, unlike media_edges.reviewed_by, is never
// nullable, so this returns a plain string rather than reviewerName's
// sql.NullString.
func principalName(ctx context.Context) string {
	p, ok := auth.From(ctx)
	if !ok {
		return ""
	}
	return p.Name
}

// principalFromCtx is the same lookup but returns the full Principal so
// audit writers can carry the ExternalUID through to attribution.
func principalFromCtx(ctx context.Context) auth.Principal {
	p, _ := auth.From(ctx)
	return p
}

type SettingsFieldDTO struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	Label string `json:"label"`
	Group string `json:"group"`
	// Value is omitted entirely for a secret field -- see HasValue.
	Value any `json:"value,omitempty"`
	// Source is "override" (a live app_settings row) or "config" (the
	// config.yaml/.env base value, whether or not config.yaml set it
	// explicitly -- internal/config.Load tracks no finer provenance than
	// that, see internal/settings' doc comment on the boundary this stops
	// short of).
	Source    string `json:"source"`
	ApplyMode string `json:"applyMode"`
	Secret    bool   `json:"secret"`
	// Generatable mirrors settings.Field.Generatable -- true iff the UI
	// should offer to fill this secret field with a fresh random value
	// instead of requiring the operator to paste one in.
	Generatable    bool   `json:"generatable,omitempty"`
	HasValue       bool   `json:"hasValue,omitempty"`
	Editable       bool   `json:"editable"`
	ReadOnlyReason string `json:"readOnlyReason,omitempty"`
	PendingRestart bool   `json:"pendingRestart,omitempty"`
	Doc            string `json:"doc,omitempty"`
}

type GetSettingsOutput struct {
	Body struct {
		Fields           []SettingsFieldDTO `json:"fields"`
		PendingRestart   []string           `json:"pendingRestart"`
		SecretsAvailable bool               `json:"secretsAvailable"`
	}
}

func (s *Server) buildSettingsOutput(ctx context.Context) (*GetSettingsOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if s.settingsStore == nil {
		return nil, huma.Error500InternalServerError("settings store not configured", nil)
	}

	cfg := s.settingsStore.Effective()
	pending := s.settingsStore.PendingRestart()
	pendingSet := make(map[string]bool, len(pending))
	for _, k := range pending {
		pendingSet[k] = true
	}

	fields := settings.Fields()
	out := &GetSettingsOutput{}
	out.Body.Fields = make([]SettingsFieldDTO, 0, len(fields))
	for _, f := range fields {
		dto := SettingsFieldDTO{
			Key:            f.Key,
			Type:           f.Type.String(),
			Label:          f.Label,
			Group:          f.Group,
			ApplyMode:      f.Apply.String(),
			Secret:         f.Secret,
			Generatable:    f.Generatable,
			Editable:       f.Editable,
			ReadOnlyReason: f.ReadOnlyReason,
			PendingRestart: pendingSet[f.Key],
			Doc:            f.Doc,
		}
		if f.Key == "immich.autoExport" && cfg.Publish.Enabled {
			dto.Editable = false
			dto.ReadOnlyReason = "replaced by publishing: a publish rule or a manual choice decides what Immich shows"
		}
		if s.settingsStore.IsOverridden(f.Key) {
			dto.Source = "override"
		} else {
			dto.Source = "config"
		}

		val := f.Get(cfg)
		if f.Secret {
			if str, ok := val.(string); ok {
				dto.HasValue = str != ""
			}
		} else {
			dto.Value = val
		}
		out.Body.Fields = append(out.Body.Fields, dto)
	}
	if pending == nil {
		pending = make([]string, 0)
	}
	out.Body.PendingRestart = pending
	out.Body.SecretsAvailable = s.settingsStore.SecretsAvailable()
	return out, nil
}

func (s *Server) handleGetSettings(ctx context.Context, _ *struct{}) (*GetSettingsOutput, error) {
	return s.buildSettingsOutput(ctx)
}

type NamingTemplatePreviewInput struct {
	Body struct {
		Template string `json:"template"`
	}
}

type NamingTemplatePreviewOutput struct {
	Body struct {
		Tokens    []naming.TemplateToken `json:"tokens"`
		Errors    []string               `json:"errors"`
		Paths     []string               `json:"paths"`
		Example   bool                   `json:"example"`
		FramePath string                 `json:"framePath,omitempty"`
	}
}

func (s *Server) handleNamingTemplatePreview(ctx context.Context, in *NamingTemplatePreviewInput) (*NamingTemplatePreviewOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	tpl := in.Body.Template
	out := &NamingTemplatePreviewOutput{}
	out.Body.Tokens = naming.SupportedTokens()
	out.Body.Errors = naming.ValidatePathTemplate(tpl)
	out.Body.Paths = []string{}
	if len(out.Body.Errors) > 0 {
		return out, nil
	}

	assets, _, err := s.listAssetPage(ctx, assetFilters{sortKey: "created_desc"}, 5, 0)
	if err != nil {
		return nil, err
	}
	if len(assets) == 0 {
		out.Body.Example = true
		out.Body.Paths = append(out.Body.Paths, naming.RenderPath(tpl, naming.ExampleTemplateVars()))
	}
	var locRoots map[int64]string
	if len(assets) > 0 {
		locs, err := s.db.Reader.ListStorageLocations(ctx)
		if err != nil {
			return nil, err
		}
		locRoots = make(map[int64]string, len(locs))
		for _, loc := range locs {
			locRoots[loc.ID] = loc.RootPath
		}
	}
	now := clock.Now()
	for _, asset := range assets {
		capturedAt := now
		switch {
		case asset.UploadCapturedAtUnix.Valid && asset.UploadCapturedAtUnix.Int64 != 0:
			capturedAt = time.Unix(asset.UploadCapturedAtUnix.Int64, 0)
		case asset.CapturedAtUnix.Valid && asset.CapturedAtUnix.Int64 != 0:
			capturedAt = time.Unix(asset.CapturedAtUnix.Int64, 0)
		}
		cameraModel := asset.CameraModel.String
		if asset.UploadCameraModel.Valid && asset.UploadCameraModel.String != "" {
			cameraModel = asset.UploadCameraModel.String
		}
		assetDir := filepath.Dir(asset.FilePath)
		sourceDir := filepath.Base(assetDir)
		if root := locRoots[asset.StorageLocationID]; root != "" {
			if rel, err := filepath.Rel(root, assetDir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				sourceDir = filepath.ToSlash(rel)
			}
		}
		out.Body.Paths = append(out.Body.Paths, naming.RenderPathKeepingSetFolder(tpl, naming.TemplateVars{
			CapturedAt: capturedAt, CameraMake: asset.CameraMake.String, CameraModel: cameraModel,
			LensModel: asset.LensModel.String, OriginalName: asset.FileName,
			SourceFolder: filepath.Base(assetDir),
			SourceDir:    sourceDir,
		}))
	}
	// Shown separately under "Example timelapse frame" so it doesn't blend
	// into the recent assets list.
	out.Body.FramePath = naming.RenderPath(tpl, naming.ExampleFrameSetVars())
	return out, nil
}

type PutSettingsInput struct {
	Body struct {
		Set   map[string]any `json:"set,omitempty"`
		Unset []string       `json:"unset,omitempty"`
	}
}

// normalizeSettingValue converts a JSON-decoded value (numbers always
// arrive as float64, lists as []any, regardless of the field's declared
// Kind) into the Go type internal/settings' Field.Get/Set/Validate expect.
// This keeps internal/settings itself free of any wire-format concern --
// see its Field.Set doc comment.
func normalizeSettingValue(f settings.Field, v any) (any, error) {
	switch f.Type {
	case settings.KindInt:
		switch n := v.(type) {
		case float64:
			return int(n), nil
		case int:
			return n, nil
		default:
			return nil, fmt.Errorf("must be a number")
		}
	case settings.KindBool:
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("must be a boolean")
		}
		return b, nil
	case settings.KindString:
		str, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("must be a string")
		}
		return str, nil
	case settings.KindStringList:
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("must be a list of strings")
		}
		out := make([]string, len(arr))
		for i, item := range arr {
			str, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("item %d must be a string", i)
			}
			out[i] = str
		}
		return out, nil
	case settings.KindPathRewriteList:
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("must be a list of path rewrites")
		}
		out := make([]config.PathRewrite, len(arr))
		for i, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("item %d must be an object with 'from' and 'to'", i)
			}
			fromVal, ok := m["from"]
			if !ok {
				fromVal = m["From"]
			}
			toVal, ok := m["to"]
			if !ok {
				toVal = m["To"]
			}
			fromStr, ok := fromVal.(string)
			if !ok {
				return nil, fmt.Errorf("item %d: 'from' must be a string", i)
			}
			toStr, ok := toVal.(string)
			if !ok {
				return nil, fmt.Errorf("item %d: 'to' must be a string", i)
			}
			out[i] = config.PathRewrite{
				From: fromStr,
				To:   toStr,
			}
		}
		return out, nil
	case settings.KindCameraClockOffsetList:
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("must be a list of camera clock offsets")
		}
		out := make([]config.CameraClockOffset, len(arr))
		for i, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("item %d must be an object with 'camera' and 'offsetSeconds'", i)
			}
			camVal, ok := m["camera"]
			if !ok {
				camVal = m["Camera"]
			}
			camStr, ok := camVal.(string)
			if !ok {
				return nil, fmt.Errorf("item %d: 'camera' must be a string", i)
			}
			offVal, ok := m["offsetSeconds"]
			if !ok {
				offVal = m["OffsetSeconds"]
			}
			var offFloat float64
			switch n := offVal.(type) {
			case float64:
				offFloat = n
			case int:
				offFloat = float64(n)
			case json.Number:
				parsed, err := n.Int64()
				if err != nil {
					return nil, fmt.Errorf("item %d: 'offsetSeconds' must be an integer", i)
				}
				offFloat = float64(parsed)
			default:
				return nil, fmt.Errorf("item %d: 'offsetSeconds' must be an integer", i)
			}
			if math.IsNaN(offFloat) || math.IsInf(offFloat, 0) || math.Trunc(offFloat) != offFloat {
				return nil, fmt.Errorf("item %d: 'offsetSeconds' must be an integer", i)
			}
			out[i] = config.CameraClockOffset{
				Camera:        strings.TrimSpace(camStr),
				OffsetSeconds: int(offFloat),
			}
		}
		return out, nil
	case settings.KindCameraTimezoneList:
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("must be a list of camera time zones")
		}
		out := make([]config.CameraTimezone, len(arr))
		for i, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("item %d must be an object with 'camera' and 'timezone'", i)
			}
			camStr, ok := m["camera"].(string)
			if !ok {
				return nil, fmt.Errorf("item %d: 'camera' must be a string", i)
			}
			tzStr, ok := m["timezone"].(string)
			if !ok {
				return nil, fmt.Errorf("item %d: 'timezone' must be a string", i)
			}
			out[i] = config.CameraTimezone{Camera: strings.TrimSpace(camStr), Timezone: strings.TrimSpace(tzStr)}
		}
		return out, nil
	case settings.KindCameraNameList:
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("must be a list of camera names")
		}
		out := make([]config.CameraName, len(arr))
		for i, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("item %d must be an object with 'camera' and 'name'", i)
			}
			camStr, ok := m["camera"].(string)
			if !ok {
				return nil, fmt.Errorf("item %d: 'camera' must be a string", i)
			}
			nameStr, ok := m["name"].(string)
			if !ok {
				return nil, fmt.Errorf("item %d: 'name' must be a string", i)
			}
			out[i] = config.CameraName{Camera: strings.TrimSpace(camStr), Name: strings.TrimSpace(nameStr)}
		}
		return out, nil
	default:
		return v, nil
	}
}

func (s *Server) handlePutSettings(ctx context.Context, in *PutSettingsInput) (*GetSettingsOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	if s.settingsStore == nil {
		return nil, huma.Error500InternalServerError("settings store not configured", nil)
	}

	set := make(map[string]any, len(in.Body.Set))
	for key, raw := range in.Body.Set {
		field, ok := settings.Lookup(key)
		if !ok {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("unknown field %q", key))
		}
		norm, err := normalizeSettingValue(field, raw)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("field %q: %v", key, err))
		}
		set[key] = norm
	}

	if err := s.settingsStore.Apply(ctx, set, in.Body.Unset, principalName(ctx)); err != nil {
		// secrets.ErrUnavailable is itself wrapped inside ErrInvalidInput
		// (Store.Apply's seal-failure branch), so this check must come
		// first -- otherwise it's unreachable and the operator only ever
		// sees ErrInvalidInput's generic message instead of the actionable
		// "set BRANCHDAM_SECRET_KEY" one.
		if errors.Is(err, secrets.ErrUnavailable) {
			return nil, huma.Error422UnprocessableEntity("secret storage unavailable: set BRANCHDAM_SECRET_KEY")
		}
		if errors.Is(err, settings.ErrInvalidInput) {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		return nil, huma.Error500InternalServerError("apply settings", err)
	}

	if s.audit != nil {
		// One actor_audit row per write, with the full diff in
		// details_json. Best-effort: a failed audit write must not
		// 500 a successful settings write.
		//
		// Secret fields are redacted here. `set` holds the plaintext value
		// the write actually applied (the store seals it), and actor_audit
		// rows are retained -- so writing the plaintext would create the one
		// copy of the secret the rest of the system works to never make,
		// and rotating the credential would not retire the old one, since it
		// stays readable in the historical rows.
		details := map[string]any{
			"set":   redactSecretSettings(set),
			"unset": in.Body.Unset,
		}
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventSettingsUpdated, "app_setting", "batch", details); err != nil {
			s.log.Warn("audit: settings.updated write failed", "err", err)
		}
	}

	if s.hub != nil {
		s.hub.Broadcast()
	}

	return s.buildSettingsOutput(ctx)
}

// redactedSettingValue is the placeholder that stands in for a secret
// field's value in the audit log. It matches the marker internal/email uses
// for redacted tokens, so "this was redacted" reads the same everywhere.
const redactedSettingValue = "[REDACTED]"

// redactSecretSettings returns a copy of set in which every field registered
// as Secret has its value replaced by redactedSettingValue.
//
// The copy is what reaches the audit log; the caller's map keeps the
// plaintext the write needs. A copy is required precisely because the
// plaintext must not be mutated away -- the store still has to seal it --
// so redaction happens on the way out to the audit trail, not on the way in.
func redactSecretSettings(set map[string]any) map[string]any {
	out := make(map[string]any, len(set))
	for key, val := range set {
		if field, ok := settings.Lookup(key); ok && field.Secret {
			out[key] = redactedSettingValue
			continue
		}
		out[key] = val
	}
	return out
}
