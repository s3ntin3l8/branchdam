package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/publish"
)

// Publish rules (docs/curation.md 3.4 and 7.2): a collection with "Publish
// to Immich" on. Every change to a rule is previewed and applied only with
// that preview's token.

const (
	msgRuleChanged      = "the library or the rule changed since the preview; preview again"
	msgRuleTokenMissing = "this collection publishes: preview the change (POST /api/v1/publish/preview) and send its token"
	msgRuleAdminOnly    = "only an admin may change or delete a publishing collection"
)

// ruleRefusedFilters are the filters a rule cannot use: smart results are
// capped and need the ML service, only ACTIVE files are ever published, and a
// rule cannot depend on its own result (published).
var ruleRefusedFilters = []string{"smart", "lifecycleState", "published"}

// NewPublishRuleFilter returns how the publish reconciler runs a rule: the
// same filtering as the asset list, limited to the given ids.
func NewPublishRuleFilter(database *db.DB) publish.RuleFilter {
	return (&Server{db: database}).publishRuleNodeIDs
}

// checkRuleQuery is the 422 for a stored query that cannot be a rule.
func checkRuleQuery(query string) (ListAssetsInput, error) {
	params := map[string]any{}
	if err := json.Unmarshal([]byte(query), &params); err != nil {
		return ListAssetsInput{}, huma.Error500InternalServerError("decode collection query", err)
	}
	for _, name := range ruleRefusedFilters {
		if _, ok := params[name]; ok {
			return ListAssetsInput{}, huma.Error422UnprocessableEntity("a publishing collection cannot filter by " + name)
		}
	}
	return validateListParams(params)
}

// publishRuleNodeIDs is the publish.RuleFilter.
func (s *Server) publishRuleNodeIDs(ctx context.Context, query string, nodeIDs []int64) ([]int64, error) {
	in, err := checkRuleQuery(query)
	if err != nil {
		return nil, err
	}
	f, _, err := s.prepareAssetSearch(ctx, &in)
	if err != nil {
		return nil, err
	}
	ids, err := json.Marshal(nodeIDs)
	if err != nil {
		return nil, err
	}
	return s.db.Reader.ListPublishRuleNodeIDs(ctx, publishRuleParams(f, string(ids)))
}

func publishRuleParams(f assetFilters, nodeIDs string) sqlcgen.ListPublishRuleNodeIDsParams {
	return sqlcgen.ListPublishRuleNodeIDsParams{
		NodeIds:   nodeIDs,
		NameQuery: f.nameQuery, FtsQuery: f.ftsQuery, Tag: f.tag, Location: f.location, Person: f.person,
		Transcript: f.transcript, IncludeCompanions: f.includeCompanions,
		MediaExtensions: f.mediaExtensions, PhotoExtensions: f.photoExtensions, FrameKind: f.frameKind, MinDuration: f.meta.minDuration, MaxDuration: f.meta.maxDuration,
		LifecycleState: f.lifecycleState, CameraMake: f.cameraMake, CameraModel: f.cameraModel, GraphStatus: f.graphStatus,
		StorageLocationID: f.storageLocationID, UploadedByUserID: f.uploadedByUserID,
		CapturedFrom: f.meta.capturedFrom, CapturedTo: f.meta.capturedTo, AddedFrom: f.meta.addedFrom, AddedTo: f.meta.addedTo, MinRating: f.meta.minRating, Label: f.meta.label, Undescribed: f.meta.undescribed, HasMetadataConflicts: f.meta.hasMetadataConflicts, EditedNotExported: f.meta.editedNotExported, EditOutdated: f.meta.editOutdated, FinalOnly: f.meta.final, Pick: f.meta.pick, Origin: f.meta.origin, Device: f.meta.device, Published: f.meta.published, MinQuality: f.meta.minQuality, MinAltitude: f.meta.minAltitude, MaxAltitude: f.meta.maxAltitude, Hdr: f.meta.hdr, ColorProfiles: f.meta.colorProfiles, Orientation: f.meta.orientation, VideoExtensions: f.meta.videoExtensions, OrientationPhotoExtensions: f.meta.photoExtensions, Fps: f.meta.fps,
	}
}

// ruleState is one collection as a rule, stored or proposed.
type ruleState struct {
	publish.RuleDef
	enabled bool
}

func (a ruleState) equal(b ruleState) bool {
	return a.enabled == b.enabled && a.Query == b.Query &&
		slices.Equal(a.Include, b.Include) && slices.Equal(a.Exclude, b.Exclude)
}

func loadRuleState(ctx context.Context, q *sqlcgen.Queries, row sqlcgen.GetVisibleSavedSearchRow) (ruleState, error) {
	def, err := publish.LoadRule(ctx, q, row.ID, row.Name, row.QueryJson)
	if err != nil {
		return ruleState{}, err
	}
	return ruleState{RuleDef: def, enabled: row.PublishEnabled == 1}, nil
}

// checkRuleUnchangedTx is the 409 for a rule changed since its preview.
func checkRuleUnchangedTx(ctx context.Context, q *sqlcgen.Queries, row sqlcgen.GetVisibleSavedSearchRow, previewed ruleState) error {
	now, err := loadRuleState(ctx, q, row)
	if err != nil {
		return err
	}
	if !now.equal(previewed) {
		return huma.Error409Conflict(msgRuleChanged)
	}
	return nil
}

// ruleChange is a proposed change; a nil field is left alone.
type ruleChange struct {
	enabled     *bool
	query       *string
	add, remove []int64
}

type rulePreview struct {
	// before is the stored rule the preview was made against.
	before      ruleState
	toPublish   []int64
	toUnpublish []int64
	byReason    map[string]int64
	token       string
}

// previewRule evaluates the library with the stored rules and again with the
// change, by the reconciler's own code, and returns what differs.
func (s *Server) previewRule(ctx context.Context, id, userID int64, change ruleChange) (rulePreview, error) {
	var out rulePreview
	var after ruleState
	var rules []publish.RuleDef
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.GetVisibleSavedSearch(ctx, sqlcgen.GetVisibleSavedSearchParams{ID: id, UserID: userID})
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error404NotFound("collection not found")
		}
		if err != nil {
			return err
		}
		if out.before, err = loadRuleState(ctx, q, row); err != nil {
			return err
		}
		modes, err := resolveItemModes(ctx, q, change.add, change.remove)
		if err != nil {
			return err
		}
		after = proposedRule(out.before, change, modes)
		rules, err = publish.LoadRules(ctx, q)
		return err
	})
	if err != nil {
		return out, publishError("preview rule change", err)
	}
	if after.enabled {
		if _, err := checkRuleQuery(after.Query); err != nil {
			return out, err
		}
	}

	seeds, err := s.db.Reader.ListPublishLibraryNodeIDs(ctx)
	if err != nil {
		return out, huma.Error500InternalServerError("list library", err)
	}
	set, err := publish.LoadSet(ctx, s.db, seeds)
	if err != nil {
		return out, huma.Error500InternalServerError("load library", err)
	}
	// The same groups the reconciler skips may be missing; any other read
	// error would silently shorten the preview.
	for _, err := range set.Failed {
		if !errors.Is(err, publish.ErrNodeNotFound) && !errors.Is(err, publish.ErrGroupTooLarge) {
			return out, huma.Error500InternalServerError("load library", err)
		}
	}
	proposed := slices.DeleteFunc(slices.Clone(rules), func(r publish.RuleDef) bool { return r.ID == id })
	if after.enabled {
		proposed = append(proposed, after.RuleDef)
		slices.SortFunc(proposed, func(a, b publish.RuleDef) int { return int(a.ID - b.ID) })
	}
	now := set.Decide(ctx, s.publishRuleNodeIDs, rules)
	then := set.Decide(ctx, s.publishRuleNodeIDs, proposed)
	if err := then.Errors[id]; err != nil {
		return out, huma.Error500InternalServerError("run the rule", err)
	}

	// Where a broken rule keeps a file as it is today, what is published says
	// what today is.
	copies, err := s.db.Reader.ListPublishedSourceIDs(ctx)
	if err != nil {
		return out, huma.Error500InternalServerError("list published copies", err)
	}
	published := make(map[int64]bool, len(copies))
	for _, nodeID := range copies {
		published[nodeID] = true
	}

	out.byReason = map[string]int64{}
	for _, nodeID := range slices.Sorted(maps.Keys(then.Decisions)) {
		d := then.Decisions[nodeID]
		current := now.Decisions[nodeID].Published
		if now.Held[nodeID] {
			current = published[nodeID]
		}
		if then.Held[nodeID] || d.Published == current {
			continue
		}
		if d.Published {
			out.toPublish = append(out.toPublish, nodeID)
		} else {
			out.toUnpublish = append(out.toUnpublish, nodeID)
		}
		out.byReason[string(d.Reason)]++
	}

	// The token covers the proposed rule and the files the change moves.
	raw, err := json.Marshal([]any{id, after.enabled, after.Query, after.Include, after.Exclude, out.toPublish, out.toUnpublish})
	if err != nil {
		return out, huma.Error500InternalServerError("encode preview", err)
	}
	sum := sha256.Sum256(raw)
	out.token = hex.EncodeToString(sum[:])
	return out, nil
}

// proposedRule is rule with the change applied.
func proposedRule(rule ruleState, change ruleChange, modes map[int64]string) ruleState {
	if change.enabled != nil {
		rule.enabled = *change.enabled
	}
	if change.query != nil {
		rule.Query = *change.query
	}
	if len(modes) == 0 {
		return rule
	}
	items := map[int64]string{}
	for _, id := range rule.Include {
		items[id] = collectionItemInclude
	}
	for _, id := range rule.Exclude {
		items[id] = collectionItemExclude
	}
	maps.Copy(items, modes)
	rule.Include, rule.Exclude = nil, nil
	for _, id := range slices.Sorted(maps.Keys(items)) {
		if items[id] == collectionItemInclude {
			rule.Include = append(rule.Include, id)
		} else {
			rule.Exclude = append(rule.Exclude, id)
		}
	}
	return rule
}

// publishError passes a status error through and wraps any other as a 500.
func publishError(what string, err error) error {
	var status huma.StatusError
	if errors.As(err, &status) {
		return status
	}
	return huma.Error500InternalServerError(what, err)
}

type PublishPreviewInput struct {
	Body struct {
		CollectionID int64 `json:"collectionId,omitempty" minimum:"1" doc:"rule to change; give this, activate or applyRules"`
		// Activate previews turning publishing on, ApplyRules applying the
		// rules to adopted exports.
		Activate   *publishActivation `json:"activate,omitempty"`
		ApplyRules bool               `json:"applyRules,omitempty"`
		Enabled    *bool              `json:"enabled,omitempty" doc:"switch the rule on or off; omitted keeps it"`
		Query      map[string]any     `json:"query,omitempty" doc:"new filters; omitted keeps them"`
		Add        []int64            `json:"add,omitempty" maxItems:"500" doc:"node ids to include"`
		Remove     []int64            `json:"remove,omitempty" maxItems:"500" doc:"node ids to exclude"`
	}
}

type publishPreviewDTO struct {
	ToPublish   int64                 `json:"toPublish"`
	ToUnpublish int64                 `json:"toUnpublish"`
	ByReason    map[string]int64      `json:"byReason"`
	Token       string                `json:"token"`
	Activation  *publishActivationDTO `json:"activation,omitempty"`
}

type PublishPreviewOutput struct {
	Body publishPreviewDTO
}

type CollectionPublishInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Enabled bool   `json:"enabled"`
		Token   string `json:"token" maxLength:"64"`
	}
}

func (s *Server) registerPublishRuleRoutes(api huma.API) {
	huma.Post(api, "/api/v1/publish/preview", s.handlePublishPreview)
	huma.Put(api, "/api/v1/collections/{id}/publish", s.handleCollectionPublish)
	s.registerPublishActivationRoutes(api)
}

func (s *Server) handlePublishPreview(ctx context.Context, in *PublishPreviewInput) (*PublishPreviewOutput, error) {
	userID, err := s.requirePublishAdmin(ctx)
	if err != nil {
		return nil, err
	}
	kinds := 0
	for _, given := range []bool{in.Body.CollectionID != 0, in.Body.Activate != nil, in.Body.ApplyRules} {
		if given {
			kinds++
		}
	}
	ruleFields := in.Body.Enabled != nil || in.Body.Query != nil || len(in.Body.Add) > 0 || len(in.Body.Remove) > 0
	if kinds != 1 || (ruleFields && in.Body.CollectionID == 0) {
		return nil, huma.Error422UnprocessableEntity("give exactly one of collectionId, activate or applyRules; the rule fields go with collectionId")
	}
	if in.Body.Activate != nil {
		return s.previewActivationOutput(ctx, *in.Body.Activate, userID)
	}
	if in.Body.ApplyRules {
		return s.previewApplyRulesOutput(ctx)
	}
	change := ruleChange{enabled: in.Body.Enabled, add: uniqueNodeIDs(in.Body.Add), remove: uniqueNodeIDs(in.Body.Remove)}
	if err := checkItemChange(change.add, change.remove); err != nil {
		return nil, err
	}
	if in.Body.Query != nil {
		list, err := validateListParams(in.Body.Query)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(listParamsMap(list))
		if err != nil {
			return nil, huma.Error500InternalServerError("encode collection query", err)
		}
		query := string(raw)
		change.query = &query
	}
	p, err := s.previewRule(ctx, in.Body.CollectionID, userID, change)
	if err != nil {
		return nil, err
	}
	return &PublishPreviewOutput{Body: publishPreviewDTO{
		ToPublish: int64(len(p.toPublish)), ToUnpublish: int64(len(p.toUnpublish)), ByReason: p.byReason, Token: p.token,
	}}, nil
}

func (s *Server) handleCollectionPublish(ctx context.Context, in *CollectionPublishInput) (*CollectionOutput, error) {
	userID, err := s.requirePublishAdmin(ctx)
	if err != nil {
		return nil, err
	}
	p, err := s.previewRule(ctx, in.ID, userID, ruleChange{enabled: &in.Body.Enabled})
	if err != nil {
		return nil, err
	}
	if p.token != in.Body.Token {
		return nil, huma.Error409Conflict(msgRuleChanged)
	}
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.GetVisibleSavedSearch(ctx, sqlcgen.GetVisibleSavedSearchParams{ID: in.ID, UserID: userID})
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error404NotFound("collection not found")
		}
		if err != nil {
			return err
		}
		if err := checkRuleUnchangedTx(ctx, q, row, p.before); err != nil {
			return err
		}
		var enabled int64
		if in.Body.Enabled {
			enabled = 1
		}
		if err := q.SetSavedSearchPublish(ctx, sqlcgen.SetSavedSearchPublishParams{ID: in.ID, PublishEnabled: enabled}); err != nil {
			return err
		}
		return q.MarkPublishDirtyLibrary(ctx)
	})
	if err != nil {
		return nil, publishError("set collection publishing", err)
	}
	full, err := s.visibleCollection(ctx, in.ID, userID)
	if err != nil {
		return nil, err
	}
	if s.audit != nil {
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventCollectionPublishChanged, "collection", strconv.FormatInt(in.ID, 10), map[string]any{
			"name": full.Name, "enabled": in.Body.Enabled, "query": json.RawMessage(full.QueryJson),
			"toPublish": len(p.toPublish), "toUnpublish": len(p.toUnpublish),
		}); err != nil {
			return nil, huma.Error500InternalServerError("write audit", err)
		}
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return &CollectionOutput{Body: toCollectionDTO(full)}, nil
}
