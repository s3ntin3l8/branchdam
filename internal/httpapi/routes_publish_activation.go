package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/publish"
	"github.com/s3ntin3l8/branchdam/internal/settings"
)

// Turning publishing on (docs/curation.md 9) and applying the rules to the
// exports adopted then. Both are previewed and applied with that token.

const (
	photosRuleName = "Photos to Immich"
	// photosRuleQuery is the stored filter set of that rule.
	photosRuleQuery = `{"mediaType":"photo"}`

	msgAlreadyPublishing = "publishing is already on"
	msgNotPublishing     = "publishing is not on"
	msgLibraryChanged    = "the library changed since the preview; preview again"
)

type publishActivation struct {
	PhotosRule bool `json:"photosRule,omitempty" doc:"create the rule \"Photos to Immich\"; offered only while immich.autoExport is on"`
}

type publishActivationDTO struct {
	Rejected          int64 `json:"rejected" doc:"files a reject hides"`
	Adopted           int64 `json:"adopted" doc:"existing automatic exports to be adopted"`
	PhotosRuleOffered bool  `json:"photosRuleOffered"`
}

type PublishActivateInput struct {
	Body struct {
		PhotosRule bool   `json:"photosRule,omitempty"`
		Token      string `json:"token" maxLength:"64"`
	}
}

type PublishApplyRulesInput struct {
	Body struct {
		Token string `json:"token" maxLength:"64"`
	}
}

func (s *Server) registerPublishActivationRoutes(api huma.API) {
	huma.Post(api, "/api/v1/publish/activate", s.handlePublishActivate)
	huma.Post(api, "/api/v1/publish/apply-rules", s.handlePublishApplyRules)
	huma.Get(api, "/api/v1/publish/preview/assets", s.handlePublishPreviewAssets)
}

// autoExport runs export while publishing is off. Activation waits for it, so
// the automatic export and the reconciler never both write.
func (s *Server) autoExport(export func()) {
	s.exportGate.RLock()
	defer s.exportGate.RUnlock()
	if cfg := s.cfg(); cfg != nil && cfg.Publish.Enabled {
		return
	}
	export()
}

func (s *Server) publishing() bool {
	cfg := s.cfg()
	return cfg != nil && cfg.Publish.Enabled
}

// libraryDiff is what a change to the publish state moves.
type libraryDiff struct {
	toPublish, toUnpublish []int64
	byReason               map[string]int64
	rejected               []int64
}

// diffLibrary decides the whole library with the stored rules plus extra, and
// compares it with published. adopted replaces the stored adoption marks.
func (s *Server) diffLibrary(ctx context.Context, extra []publish.RuleDef, adopted, published map[int64]bool) (libraryDiff, error) {
	out := libraryDiff{byReason: map[string]int64{}}
	var rules []publish.RuleDef
	if err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) (err error) {
		rules, err = publish.LoadRules(ctx, q)
		return err
	}); err != nil {
		return out, huma.Error500InternalServerError("load rules", err)
	}
	seeds, err := s.db.Reader.ListPublishLibraryNodeIDs(ctx)
	if err != nil {
		return out, huma.Error500InternalServerError("list library", err)
	}
	set, err := publish.LoadSet(ctx, s.db, seeds)
	if err != nil {
		return out, huma.Error500InternalServerError("load library", err)
	}
	for _, err := range set.Failed {
		if !errors.Is(err, publish.ErrNodeNotFound) && !errors.Is(err, publish.ErrGroupTooLarge) {
			return out, huma.Error500InternalServerError("load library", err)
		}
	}
	set.SetAdopted(adopted)
	outcome := set.Decide(ctx, s.publishRuleNodeIDs, append(rules, extra...))
	// A rule that cannot run would make the preview wrong.
	for _, err := range outcome.Errors {
		return out, huma.Error500InternalServerError("run a publish rule", err)
	}
	for _, id := range slices.Sorted(maps.Keys(outcome.Decisions)) {
		d := outcome.Decisions[id]
		if d.Reason == publish.ReasonRejected {
			out.rejected = append(out.rejected, id)
		}
		if d.Published == published[id] {
			continue
		}
		if d.Published {
			out.toPublish = append(out.toPublish, id)
		} else {
			out.toUnpublish = append(out.toUnpublish, id)
		}
		out.byReason[string(d.Reason)]++
	}
	return out, nil
}

func previewToken(parts ...any) (string, error) {
	raw, err := json.Marshal(parts)
	if err != nil {
		return "", huma.Error500InternalServerError("encode preview", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func (d libraryDiff) dto(token string) publishPreviewDTO {
	return publishPreviewDTO{
		ToPublish: int64(len(d.toPublish)), ToUnpublish: int64(len(d.toUnpublish)),
		ByReason: d.byReason, Token: token,
	}
}

type activationPreview struct {
	libraryDiff
	adopted       int64
	autoExportWas bool
	token         string
}

// previewActivation counts from the database alone; activation reads the
// exports themselves. The exports are what Immich shows today.
func (s *Server) previewActivation(ctx context.Context, change publishActivation, userID int64) (activationPreview, error) {
	var out activationPreview
	if s.publishing() {
		return out, huma.Error409Conflict(msgAlreadyPublishing)
	}
	if cfg := s.cfg(); cfg != nil {
		out.autoExportWas = cfg.Immich.AutoExport
	}
	var extra []publish.RuleDef
	if change.PhotosRule {
		if !out.autoExportWas {
			return out, huma.Error422UnprocessableEntity("the photos rule is offered only while immich.autoExport is on")
		}
		taken, err := s.hasCollectionNamed(ctx, userID, photosRuleName)
		if err != nil {
			return out, err
		}
		if taken {
			return out, huma.Error422UnprocessableEntity("you already have a collection named " + photosRuleName + "; rename it first")
		}
		extra = []publish.RuleDef{{ID: math.MaxInt64, Name: photosRuleName, Query: photosRuleQuery}}
	}
	rows, err := s.db.Reader.ListAdoptableExports(ctx)
	if err != nil {
		return out, huma.Error500InternalServerError("list exports", err)
	}
	adopted := map[int64]bool{}
	for _, r := range rows {
		adopted[r.SourceNodeID] = true
	}
	out.adopted = int64(len(adopted))
	if out.libraryDiff, err = s.diffLibrary(ctx, extra, adopted, adopted); err != nil {
		return out, err
	}
	out.token, err = previewToken("activate", change.PhotosRule, out.autoExportWas, out.toPublish, out.toUnpublish, out.rejected)
	return out, err
}

// hasCollectionNamed ignores case, as the unique index on the names does.
func (s *Server) hasCollectionNamed(ctx context.Context, userID int64, name string) (bool, error) {
	rows, err := s.db.Reader.ListVisibleSavedSearches(ctx, userID)
	if err != nil {
		return false, huma.Error500InternalServerError("list collections", err)
	}
	return slices.ContainsFunc(rows, func(r sqlcgen.ListVisibleSavedSearchesRow) bool {
		return r.UserID == userID && strings.EqualFold(r.Name, name)
	}), nil
}

func (s *Server) previewActivationOutput(ctx context.Context, change publishActivation, userID int64) (*PublishPreviewOutput, error) {
	p, err := s.previewActivation(ctx, change, userID)
	if err != nil {
		return nil, err
	}
	dto := p.dto(p.token)
	dto.Activation = &publishActivationDTO{Rejected: int64(len(p.rejected)), Adopted: p.adopted, PhotosRuleOffered: p.autoExportWas}
	return &PublishPreviewOutput{Body: dto}, nil
}

func (s *Server) handlePublishActivate(ctx context.Context, in *PublishActivateInput) (*PublishPreviewOutput, error) {
	userID, err := s.requirePublishAdmin(ctx)
	if err != nil {
		return nil, err
	}
	if s.settingsStore == nil {
		return nil, huma.Error500InternalServerError("settings store not configured", nil)
	}
	change := publishActivation{PhotosRule: in.Body.PhotosRule}
	p, err := s.previewActivation(ctx, change, userID)
	if err != nil {
		return nil, err
	}
	if p.token != in.Body.Token {
		return nil, huma.Error409Conflict(msgLibraryChanged)
	}
	// Hashing happens before uploads are held up.
	adopter := &publish.Adopter{Guard: s.guard, Log: s.log}
	if _, err := adopter.Find(ctx, s.db.Reader); err != nil {
		return nil, huma.Error500InternalServerError("read existing exports", err)
	}

	var adopted int
	err = func() error {
		s.exportGate.Lock()
		defer s.exportGate.Unlock()
		// No export is in flight now, so this list is complete.
		adoptions, err := adopter.Find(ctx, s.db.Reader)
		if err != nil {
			return err
		}
		adopted = len(adoptions)
		actor := principalFromCtx(ctx).Name
		return s.settingsStore.ActivatePublishing(ctx, actor, func(q *sqlcgen.Queries) error {
			if err := publish.AdoptTx(ctx, q, adoptions); err != nil {
				return err
			}
			if change.PhotosRule {
				if err := createPhotosRuleTx(ctx, q, userID); err != nil {
					return err
				}
			}
			return q.MarkPublishDirtyLibrary(ctx)
		})
	}()
	if errors.Is(err, settings.ErrAlreadyPublishing) {
		return nil, huma.Error409Conflict(msgAlreadyPublishing)
	}
	if err != nil {
		return nil, publishError("turn publishing on", err)
	}
	s.publishChanged(ctx, auditPkg.EventPublishActivated, userID, map[string]any{
		"photosRule": change.PhotosRule, "adopted": adopted,
		"toPublish": len(p.toPublish), "toUnpublish": len(p.toUnpublish),
	})
	dto := p.dto(p.token)
	dto.Activation = &publishActivationDTO{Rejected: int64(len(p.rejected)), Adopted: int64(adopted), PhotosRuleOffered: p.autoExportWas}
	return &PublishPreviewOutput{Body: dto}, nil
}

func createPhotosRuleTx(ctx context.Context, q *sqlcgen.Queries, userID int64) error {
	row, err := q.CreateSavedSearch(ctx, sqlcgen.CreateSavedSearchParams{
		UserID: userID, Name: photosRuleName, QueryJson: photosRuleQuery, Shared: 1,
	})
	if isUniqueViolation(err) {
		return huma.Error409Conflict(msgLibraryChanged)
	}
	if err != nil {
		return err
	}
	return q.SetSavedSearchPublish(ctx, sqlcgen.SetSavedSearchPublishParams{ID: row.ID, PublishEnabled: 1})
}

// publishChanged audits a change to the publish state and tells the browsers.
// The change is committed, so a failed audit write is logged, not returned.
func (s *Server) publishChanged(ctx context.Context, event string, userID int64, details map[string]any) {
	if s.hub != nil {
		s.hub.Broadcast()
	}
	if s.audit == nil {
		return
	}
	if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), event, "user", strconv.FormatInt(userID, 10), details); err != nil {
		s.log.Warn("failed to write actor audit", "event", event, "error", err)
	}
}

// previewApplyRules is what dropping the adoption marks would change.
func (s *Server) previewApplyRules(ctx context.Context) (libraryDiff, []int64, string, error) {
	if !s.publishing() {
		return libraryDiff{}, nil, "", huma.Error409Conflict(msgNotPublishing)
	}
	ids, err := s.db.Reader.ListAdoptedSourceIDs(ctx)
	if err != nil {
		return libraryDiff{}, nil, "", huma.Error500InternalServerError("list adopted exports", err)
	}
	adopted := map[int64]bool{}
	for _, id := range ids {
		adopted[id] = true
	}
	// Against the decisions with adoption, so only its removal is counted.
	before, err := s.diffLibrary(ctx, nil, adopted, nil)
	if err != nil {
		return libraryDiff{}, nil, "", err
	}
	published := map[int64]bool{}
	for _, id := range before.toPublish {
		published[id] = true
	}
	diff, err := s.diffLibrary(ctx, nil, nil, published)
	if err != nil {
		return libraryDiff{}, nil, "", err
	}
	token, err := previewToken("applyRules", ids, diff.toPublish, diff.toUnpublish)
	return diff, ids, token, err
}

func (s *Server) previewApplyRulesOutput(ctx context.Context) (*PublishPreviewOutput, error) {
	diff, _, token, err := s.previewApplyRules(ctx)
	if err != nil {
		return nil, err
	}
	return &PublishPreviewOutput{Body: diff.dto(token)}, nil
}

func (s *Server) handlePublishApplyRules(ctx context.Context, in *PublishApplyRulesInput) (*PublishPreviewOutput, error) {
	userID, err := s.requirePublishAdmin(ctx)
	if err != nil {
		return nil, err
	}
	diff, ids, token, err := s.previewApplyRules(ctx)
	if err != nil {
		return nil, err
	}
	if token != in.Body.Token {
		return nil, huma.Error409Conflict(msgLibraryChanged)
	}
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		now, err := q.ListAdoptedSourceIDs(ctx)
		if err != nil {
			return err
		}
		if !slices.Equal(now, ids) {
			return huma.Error409Conflict(msgLibraryChanged)
		}
		if _, err := q.ClearAdopted(ctx); err != nil {
			return err
		}
		return q.MarkPublishDirtyLibrary(ctx)
	})
	if err != nil {
		return nil, publishError("apply rules to existing exports", err)
	}
	s.publishChanged(ctx, auditPkg.EventPublishRulesApplied, userID, map[string]any{
		"adopted": len(ids), "toPublish": len(diff.toPublish), "toUnpublish": len(diff.toUnpublish),
	})
	return &PublishPreviewOutput{Body: diff.dto(token)}, nil
}
