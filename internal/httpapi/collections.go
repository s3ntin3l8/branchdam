package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// Smart collections (issue #699): a saved asset-list search. The row
// stores only the filter params; opening it runs the live list query.
// Each collection also has hand-picked include and exclude lists (#998):
// membership is (matches the filter AND not excluded) OR included, applied
// by the list queries when ListAssetsInput.Collection is set.
// Collections are private to their owner unless shared, which makes them
// readable (never writable) by every user. A private collection of
// another user is a 404, so its existence does not leak.
// A publishing collection (routes_publish_rules.go) is changed and deleted
// by admins only, and its filters and items only with a preview's token.

const collectionNameMaxRunes = 80

// collectionItemsMax caps each of add and remove in one items request.
const collectionItemsMax = 500

const (
	collectionItemInclude = "INCLUDE"
	collectionItemExclude = "EXCLUDE"
)

// listParamsUnstored are ListAssetsInput's paging, ordering, grouping and
// stacking params and its collection selector. They belong to the request that opens a
// collection, not to the collection, so validateListParams strips them.
var listParamsUnstored = map[string]bool{"limit": true, "offset": true, "sort": true, "collection": true, "groupBy": true, "tzOffsetMin": true, "stack": true, "personId": true, "collectionPreview": true}

// listFilterField is one ListAssetsInput query param, with the rules
// Huma enforces from its struct tags.
type listFilterField struct {
	index       int
	kind        reflect.Kind
	sliceElem   reflect.Kind
	optionalInt bool
	maxLength   int
	enum        []string
	min, max    *float64
}

// listFilterFields maps every ListAssetsInput query param to its rules.
// It is read off the struct, so a new filter on the asset list is
// accepted (and validated) here without a second list to keep in sync.
var listFilterFields = func() map[string]listFilterField {
	t := reflect.TypeOf(ListAssetsInput{})
	out := map[string]listFilterField{}
	for i := range t.NumField() {
		sf := t.Field(i)
		name := strings.Split(sf.Tag.Get("query"), ",")[0]
		if name == "" {
			continue
		}
		f := listFilterField{index: i, kind: sf.Type.Kind()}
		if sf.Type == reflect.TypeFor[durationParam]() {
			f.kind = reflect.Int64
			f.optionalInt = true
		}
		switch f.kind {
		case reflect.String, reflect.Int64, reflect.Bool:
		case reflect.Slice:
			elem := sf.Type.Elem().Kind()
			if elem != reflect.String && elem != reflect.Int64 {
				panic(fmt.Sprintf("httpapi: ListAssetsInput.%s has unsupported slice element kind %s for collections", sf.Name, elem))
			}
			f.sliceElem = elem
		default:
			panic(fmt.Sprintf("httpapi: ListAssetsInput.%s has unsupported kind %s for collections", sf.Name, f.kind))
		}
		if v := sf.Tag.Get("maxLength"); v != "" {
			f.maxLength, _ = strconv.Atoi(v)
		}
		if v := sf.Tag.Get("enum"); v != "" {
			f.enum = strings.Split(v, ",")
		}
		if v := sf.Tag.Get("minimum"); v != "" {
			n, _ := strconv.ParseFloat(v, 64)
			f.min = &n
		}
		if v := sf.Tag.Get("maximum"); v != "" {
			n, _ := strconv.ParseFloat(v, 64)
			f.max = &n
		}
		out[name] = f
	}
	return out
}()

// checkListField applies one field's tag rules to v.
func checkListField(name string, f listFilterField, v reflect.Value) error {
	checkString := func(s string) error {
		if f.maxLength > 0 && utf8.RuneCountInString(s) > f.maxLength {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("%s must be at most %d characters", name, f.maxLength))
		}
		if len(f.enum) > 0 && s != "" && !slices.Contains(f.enum, s) {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("%s must be one of %s", name, strings.Join(f.enum, ", ")))
		}
		return nil
	}
	checkInt := func(n float64) error {
		if f.min != nil && n < *f.min {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("%s must be >= %v", name, *f.min))
		}
		if f.max != nil && n > *f.max {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("%s must be <= %v", name, *f.max))
		}
		return nil
	}
	switch f.kind {
	case reflect.String:
		return checkString(v.String())
	case reflect.Int64:
		return checkInt(float64(v.Int()))
	case reflect.Slice:
		if err := checkMultiFilterCap(name, v.Len()); err != nil {
			return err
		}
		for i := range v.Len() {
			if f.sliceElem == reflect.String {
				if err := checkString(v.Index(i).String()); err != nil {
					return err
				}
			} else {
				if err := checkInt(float64(v.Index(i).Int())); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// checkListFilters applies the struct-tag rules Huma enforces on
// GET /api/v1/assets to the filter fields of in, plus the tag
// normalisation the handler runs. A direct handleListAssets call (a
// collection, an MCP tool) skips Huma's validation, so callers that take
// filters from elsewhere run this first. Paging and sort are not checked.
func checkListFilters(in *ListAssetsInput) error {
	rv := reflect.ValueOf(in).Elem()
	for name, f := range listFilterFields {
		if listParamsUnstored[name] {
			continue
		}
		v := rv.Field(f.index)
		if f.optionalInt {
			bound := v.Interface().(durationParam)
			if !bound.Valid {
				continue
			}
			v = reflect.ValueOf(bound.Int64)
		}
		if err := checkListField(name, f, v); err != nil {
			return err
		}
	}
	if _, err := tagQueryParam(in.Tag); err != nil {
		return huma.Error422UnprocessableEntity("tag: " + err.Error())
	}
	// The capture range must parse and be ordered; metadataFilterParams
	// answers 422 itself, like the list route.
	if _, err := metadataFilterParams(in); err != nil {
		return err
	}
	return nil
}

// knownAssetSort reports whether sort is "" or one of ListAssetsInput's
// sort enum values.
func knownAssetSort(sort string) bool {
	return sort == "" || slices.Contains(listFilterFields["sort"].enum, sort)
}

// validateListParams turns a stored or submitted collection query into a
// ListAssetsInput. Only the asset list's filter keys are accepted; limit,
// offset and sort are stripped. An unknown key, a value of the wrong JSON
// type or a value outside the param's rules is a 422. Paging is left at
// zero for the caller to set.
func validateListParams(params map[string]any) (ListAssetsInput, error) {
	var in ListAssetsInput
	rv := reflect.ValueOf(&in).Elem()
	for name, raw := range params {
		if listParamsUnstored[name] {
			continue
		}
		f, ok := listFilterFields[name]
		if !ok {
			return ListAssetsInput{}, huma.Error422UnprocessableEntity(fmt.Sprintf("unknown filter %q", name))
		}
		field := rv.Field(f.index)
		switch f.kind {
		case reflect.String:
			s, ok := raw.(string)
			if !ok {
				return ListAssetsInput{}, huma.Error422UnprocessableEntity(name + " must be a string")
			}
			field.SetString(s)
		case reflect.Bool:
			b, ok := raw.(bool)
			if !ok {
				return ListAssetsInput{}, huma.Error422UnprocessableEntity(name + " must be a boolean")
			}
			field.SetBool(b)
		case reflect.Int64:
			n, ok := jsonInt(raw)
			if !ok {
				return ListAssetsInput{}, huma.Error422UnprocessableEntity(name + " must be an integer")
			}
			if n < 0 {
				return ListAssetsInput{}, huma.Error422UnprocessableEntity(name + " must be >= 0")
			}
			if f.optionalInt {
				field.Set(reflect.ValueOf(durationFromPointer(&n)))
			} else {
				field.SetInt(n)
			}
		case reflect.Slice:
			if f.sliceElem == reflect.String {
				vals, err := jsonStringSlice(name, raw)
				if err != nil {
					return ListAssetsInput{}, err
				}
				field.Set(reflect.ValueOf(vals))
			} else {
				vals, err := jsonIntSlice(name, raw)
				if err != nil {
					return ListAssetsInput{}, err
				}
				field.Set(reflect.ValueOf(vals))
			}
		}
	}
	if err := checkListFilters(&in); err != nil {
		return ListAssetsInput{}, err
	}
	return in, nil
}

// jsonStringSlice accepts a single JSON string or an array of strings so
// collections saved before multi-value filters keep validating unchanged.
func jsonStringSlice(name string, raw any) ([]string, error) {
	switch v := raw.(type) {
	case string:
		return []string{v}, nil
	case []any:
		out := make([]string, 0, len(v))
		for _, elem := range v {
			s, ok := elem.(string)
			if !ok {
				return nil, huma.Error422UnprocessableEntity(name + " must be a string or array of strings")
			}
			out = append(out, s)
		}
		return out, nil
	case []string:
		return v, nil
	default:
		return nil, huma.Error422UnprocessableEntity(name + " must be a string or array of strings")
	}
}

// jsonIntSlice accepts a single JSON integer or an array of integers so
// collections saved before multi-value filters keep validating unchanged.
func jsonIntSlice(name string, raw any) ([]int64, error) {
	switch v := raw.(type) {
	case []any:
		out := make([]int64, 0, len(v))
		for _, elem := range v {
			n, ok := jsonInt(elem)
			if !ok {
				return nil, huma.Error422UnprocessableEntity(name + " must be an integer or array of integers")
			}
			if n < 0 {
				return nil, huma.Error422UnprocessableEntity(name + " must be >= 0")
			}
			out = append(out, n)
		}
		return out, nil
	case []int64:
		return v, nil
	default:
		n, ok := jsonInt(raw)
		if !ok {
			return nil, huma.Error422UnprocessableEntity(name + " must be an integer or array of integers")
		}
		if n < 0 {
			return nil, huma.Error422UnprocessableEntity(name + " must be >= 0")
		}
		return []int64{n}, nil
	}
}

// jsonInt accepts a JSON number (float64 from encoding/json, or
// json.Number) that is a whole number in int64 range.
func jsonInt(raw any) (int64, bool) {
	switch v := raw.(type) {
	case float64:
		if v != math.Trunc(v) || v < math.MinInt64 || v >= math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	case int64:
		return v, true
	case int:
		return int64(v), true
	default:
		return 0, false
	}
}

// listParamsMap is the stored form of in's filters: every non-zero
// filter field under its query name, plus any explicitly set duration bound.
func listParamsMap(in ListAssetsInput) map[string]any {
	out := map[string]any{}
	rv := reflect.ValueOf(in)
	for name, f := range listFilterFields {
		if listParamsUnstored[name] {
			continue
		}
		v := rv.Field(f.index)
		if f.optionalInt {
			if bound := v.Interface().(durationParam); bound.Valid {
				out[name] = bound.Int64
			}
			continue
		}
		if v.IsZero() {
			continue
		}
		if f.kind == reflect.Slice {
			if v.Len() == 0 {
				continue
			}
			if v.Len() == 1 {
				out[name] = v.Index(0).Interface()
				continue
			}
		}
		out[name] = v.Interface()
	}
	return out
}

// isCollectionsAPI reports the /api/v1/collections routes.
func isCollectionsAPI(path string) bool {
	return path == "/api/v1/collections" || strings.HasPrefix(path, "/api/v1/collections/")
}

// isCollectionsReadAPI reports the collection reads an MCP read token may
// make (PAT group tags-read). Writes fall through to the admin group, and
// the handlers refuse assistants.
func isCollectionsReadAPI(method, path string) bool {
	return (method == http.MethodGet || method == http.MethodHead) && isCollectionsAPI(path)
}

type collectionDTO struct {
	ID     int64          `json:"id"`
	Name   string         `json:"name"`
	Query  map[string]any `json:"query"`
	Shared bool           `json:"shared"`
	// PublishEnabled marks a publish rule (docs/curation.md 3.4).
	PublishEnabled bool   `json:"publishEnabled"`
	OwnerUserID    int64  `json:"ownerUserId"`
	OwnerName      string `json:"ownerName"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
	// QueryValid is false when the stored query no longer decodes or
	// validates (a filter since removed or tightened); /count and /assets
	// answer 422 for such a collection, and the SPA says so on its card
	// instead of summarising the (empty) query as "All assets".
	QueryValid bool `json:"queryValid"`
	// IncludedCount and ExcludedCount are the sizes of the hand-picked
	// lists, leaving out superseded nodes (their successors carry them) and
	// purged ones.
	IncludedCount int64 `json:"includedCount"`
	ExcludedCount int64 `json:"excludedCount"`
}

func toCollectionDTO(r sqlcgen.GetVisibleSavedSearchRow) collectionDTO {
	query := map[string]any{}
	// query_json is written only by this file, from listParamsMap; a row
	// that fails to decode or validate is flagged rather than failing the
	// whole list.
	valid := json.Unmarshal([]byte(r.QueryJson), &query) == nil
	if valid {
		_, err := validateListParams(query)
		valid = err == nil
	} else {
		query = map[string]any{}
	}
	return collectionDTO{
		ID: r.ID, Name: r.Name, Query: query, Shared: r.Shared == 1, QueryValid: valid,
		PublishEnabled: r.PublishEnabled == 1,
		OwnerUserID:    r.UserID, OwnerName: r.OwnerName, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		IncludedCount: r.IncludedCount, ExcludedCount: r.ExcludedCount,
	}
}

// collectionReader is the caller of a collection read: any signed-in
// user, person or assistant. Devices are refused. It resolves the caller
// the same way the writes do (enrichmentActor), so a forward-auth user's
// reads and writes always agree on the owner id. Its lazy users-row
// provisioning is the same one GET /api/v1/me runs on every SPA load.
func (s *Server) collectionReader(ctx context.Context) (int64, error) {
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return 0, err
	}
	return actor.UserID, nil
}

// collectionEditor is the caller of a collection write: a person.
// Assistants (OAuth MCP sessions, mcp:* tokens) may read collections but
// never create, change or delete them.
func (s *Server) collectionEditor(ctx context.Context) (int64, error) {
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return 0, err
	}
	if actor.Source != "user" {
		return 0, huma.Error403Forbidden("collections are changed by a person")
	}
	return actor.UserID, nil
}

// visibleCollection loads collection id if userID owns it or it is
// shared. Anything else is a 404.
func (s *Server) visibleCollection(ctx context.Context, id, userID int64) (sqlcgen.GetVisibleSavedSearchRow, error) {
	row, err := s.db.Reader.GetVisibleSavedSearch(ctx, sqlcgen.GetVisibleSavedSearchParams{ID: id, UserID: userID})
	if errors.Is(err, sql.ErrNoRows) {
		return row, huma.Error404NotFound("collection not found")
	}
	if err != nil {
		return row, huma.Error500InternalServerError("get collection", err)
	}
	return row, nil
}

// collectionListInput decodes a stored collection's query. A stored query
// that no longer validates (a filter since removed) is a 422 naming the
// problem, for this collection only.
func collectionListInput(row sqlcgen.GetVisibleSavedSearchRow) (ListAssetsInput, error) {
	params := map[string]any{}
	if err := json.Unmarshal([]byte(row.QueryJson), &params); err != nil {
		return ListAssetsInput{}, huma.Error500InternalServerError("decode collection query", err)
	}
	return validateListParams(params)
}

// applyCollectionMembership makes f's list and count queries apply
// collection id's hand-picked lists. The caller must be able to see the
// collection. An empty stored query means "hand-picked only", whatever
// filters the request itself carries.
//
// With preview set the request's own filters stand in for the stored query:
// the collection is hand-picked only exactly when the request carries no
// stored-type filter, which is what saving those filters would store.
func (s *Server) applyCollectionMembership(ctx context.Context, id int64, f *assetFilters, preview *ListAssetsInput) error {
	userID, err := s.collectionReader(ctx)
	if err != nil {
		return err
	}
	row, err := s.visibleCollection(ctx, id, userID)
	if err != nil {
		return err
	}
	stored := map[string]any{}
	if err := json.Unmarshal([]byte(row.QueryJson), &stored); err != nil {
		return huma.Error500InternalServerError("decode collection query", err)
	}
	f.collection = sql.NullInt64{Int64: row.ID, Valid: true}
	f.handPickedOnly = len(stored) == 0
	if preview != nil {
		f.handPickedOnly = len(listParamsMap(*preview)) == 0
	}
	return nil
}

// --- GET /api/v1/collections ---

type ListCollectionsOutput struct {
	Body struct {
		Collections []collectionDTO `json:"collections"`
	}
}

// handleListCollections lists the caller's collections and every shared
// one. It carries no asset totals: each card asks /{id}/count on its own,
// so a slow or failing query never holds up the list.
func (s *Server) handleListCollections(ctx context.Context, _ *struct{}) (*ListCollectionsOutput, error) {
	userID, err := s.collectionReader(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Reader.ListVisibleSavedSearches(ctx, userID)
	if err != nil {
		return nil, huma.Error500InternalServerError("list collections", err)
	}
	out := &ListCollectionsOutput{}
	out.Body.Collections = make([]collectionDTO, len(rows))
	for i, r := range rows {
		out.Body.Collections[i] = toCollectionDTO(sqlcgen.GetVisibleSavedSearchRow(r))
	}
	return out, nil
}

// --- GET /api/v1/collections/{id}/count ---

type CollectionPathInput struct {
	ID int64 `path:"id"`
}

type CollectionCountOutput struct {
	Body struct {
		Total int64 `json:"total"`
	}
}

func (s *Server) handleCollectionCount(ctx context.Context, in *CollectionPathInput) (*CollectionCountOutput, error) {
	userID, err := s.collectionReader(ctx)
	if err != nil {
		return nil, err
	}
	row, err := s.visibleCollection(ctx, in.ID, userID)
	if err != nil {
		return nil, err
	}
	listIn, err := collectionListInput(row)
	if err != nil {
		return nil, err
	}
	listIn.Collection = row.ID
	f, _, err := s.prepareAssetSearch(ctx, &listIn)
	if err != nil {
		return nil, err
	}
	total, err := s.countAssets(ctx, f)
	if err != nil {
		return nil, huma.Error500InternalServerError("count collection", err)
	}
	out := &CollectionCountOutput{}
	out.Body.Total = total
	return out, nil
}

// --- GET /api/v1/collections/{id}/assets ---

// CollectionAssetsInput pages and orders a collection's assets with the
// same rules as GET /api/v1/assets.
type CollectionAssetsInput struct {
	ID     int64  `path:"id"`
	Limit  int64  `query:"limit" default:"50" minimum:"1" maximum:"500"`
	Offset int64  `query:"offset" default:"0" minimum:"0"`
	Sort   string `query:"sort" enum:"newest,relevance,name_asc,name_desc,created_asc,created_desc,captured_asc,captured_desc,size_asc,size_desc,camera_asc,camera_desc,quality"`
}

func (s *Server) handleCollectionAssets(ctx context.Context, in *CollectionAssetsInput) (*ListAssetsOutput, error) {
	userID, err := s.collectionReader(ctx)
	if err != nil {
		return nil, err
	}
	row, err := s.visibleCollection(ctx, in.ID, userID)
	if err != nil {
		return nil, err
	}
	listIn, err := collectionListInput(row)
	if err != nil {
		return nil, err
	}
	listIn.Limit, listIn.Offset, listIn.Sort = in.Limit, in.Offset, in.Sort
	listIn.Collection = row.ID
	return s.handleListAssets(ctx, &listIn)
}

// --- POST /api/v1/collections, PUT/DELETE /api/v1/collections/{id} ---

type collectionBody struct {
	Name   string         `json:"name" minLength:"1" maxLength:"80"`
	Query  map[string]any `json:"query"`
	Shared bool           `json:"shared,omitempty"`
}

// normalize trims the name and validates and canonicalises the query.
func (b collectionBody) normalize() (name, queryJSON string, shared int64, err error) {
	name = strings.TrimSpace(b.Name)
	if name == "" || utf8.RuneCountInString(name) > collectionNameMaxRunes {
		return "", "", 0, huma.Error422UnprocessableEntity("name must be 1 to 80 characters")
	}
	in, err := validateListParams(b.Query)
	if err != nil {
		return "", "", 0, err
	}
	raw, err := json.Marshal(listParamsMap(in))
	if err != nil {
		return "", "", 0, huma.Error500InternalServerError("encode collection query", err)
	}
	if b.Shared {
		shared = 1
	}
	return name, string(raw), shared, nil
}

type CreateCollectionInput struct {
	Body collectionBody
}

type CollectionOutput struct {
	Body collectionDTO
}

func (s *Server) handleCreateCollection(ctx context.Context, in *CreateCollectionInput) (*CollectionOutput, error) {
	name, queryJSON, shared, err := in.Body.normalize()
	if err != nil {
		return nil, err
	}
	userID, err := s.collectionEditor(ctx)
	if err != nil {
		return nil, err
	}
	var row sqlcgen.SavedSearch
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		row, err = q.CreateSavedSearch(ctx, sqlcgen.CreateSavedSearchParams{
			UserID: userID, Name: name, QueryJson: queryJSON, Shared: shared,
		})
		return err
	})
	if isUniqueViolation(err) {
		return nil, huma.Error409Conflict("you already have a collection with that name")
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("create collection", err)
	}
	return s.collectionWritten(ctx, audit.EventCollectionCreated, row)
}

type UpdateCollectionInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Name   string         `json:"name" minLength:"1" maxLength:"80"`
		Query  map[string]any `json:"query"`
		Shared bool           `json:"shared,omitempty"`
		Token  string         `json:"token,omitempty" maxLength:"64" doc:"preview token; needed to change a publishing collection's filters"`
	}
}

// handleUpdateCollection replaces a collection's name, query and shared
// flag. Only the owner may; a shared collection of another user is a 403,
// a private one a 404. A publishing collection is changed by any admin who
// can see it, and by nobody else.
func (s *Server) handleUpdateCollection(ctx context.Context, in *UpdateCollectionInput) (*CollectionOutput, error) {
	name, queryJSON, shared, err := collectionBody{Name: in.Body.Name, Query: in.Body.Query, Shared: in.Body.Shared}.normalize()
	if err != nil {
		return nil, err
	}
	userID, err := s.collectionEditor(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := s.visibleCollection(ctx, in.ID, userID)
	if err != nil {
		return nil, err
	}
	publishing := existing.PublishEnabled == 1
	if err := s.checkCollectionWriter(ctx, existing, userID); err != nil {
		return nil, err
	}
	var preview *rulePreview
	if publishing {
		if shared == 0 {
			return nil, huma.Error422UnprocessableEntity("a publishing collection stays shared; switch publishing off first")
		}
		if queryJSON != existing.QueryJson {
			if preview, err = s.confirmRuleChange(ctx, in.ID, userID, in.Body.Token, ruleChange{query: &queryJSON}); err != nil {
				return nil, err
			}
		}
	}
	var row sqlcgen.SavedSearch
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := recheckRuleTx(ctx, q, existing, userID, preview); err != nil {
			return err
		}
		// A rename sends the filters back: without a token they must still be
		// the stored ones, or it would undo another change.
		if publishing && preview == nil {
			current, err := q.GetVisibleSavedSearch(ctx, sqlcgen.GetVisibleSavedSearchParams{ID: in.ID, UserID: userID})
			if err != nil {
				return err
			}
			if current.QueryJson != queryJSON {
				return huma.Error409Conflict(msgRuleChanged)
			}
		}
		var err error
		row, err = q.UpdateSavedSearch(ctx, sqlcgen.UpdateSavedSearchParams{
			ID: in.ID, UserID: existing.UserID, Name: name, QueryJson: queryJSON, Shared: shared,
		})
		if err != nil || preview == nil {
			return err
		}
		return q.MarkPublishDirtyLibrary(ctx)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("collection not found")
	}
	if isUniqueViolation(err) {
		return nil, huma.Error409Conflict("you already have a collection with that name")
	}
	if err != nil {
		return nil, publishError("update collection", err)
	}
	return s.collectionWritten(ctx, audit.EventCollectionUpdated, row)
}

// handleDeleteCollection deletes a collection: the owner's own, or, for an
// admin, a shared one. A private collection of another user is a 404,
// even for an admin. A publishing one takes an admin.
func (s *Server) handleDeleteCollection(ctx context.Context, in *CollectionPathInput) (*OKOutput, error) {
	userID, err := s.collectionEditor(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := s.visibleCollection(ctx, in.ID, userID)
	if err != nil {
		return nil, err
	}
	if existing.UserID != userID && !s.callerIsAdmin(ctx) {
		return nil, huma.Error403Forbidden("only the owner or an admin may delete a shared collection")
	}
	admin := s.callerIsAdmin(ctx)
	var deleted int64
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		// Re-read on the writer: publishing may have been switched on since.
		current, err := q.GetVisibleSavedSearch(ctx, sqlcgen.GetVisibleSavedSearchParams{ID: in.ID, UserID: userID})
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error404NotFound("collection not found")
		}
		if err != nil {
			return err
		}
		if current.PublishEnabled == 1 {
			if !admin {
				return huma.Error403Forbidden(msgRuleAdminOnly)
			}
			if err := q.MarkPublishDirtyLibrary(ctx); err != nil {
				return err
			}
		}
		// Items first: their foreign key is RESTRICT.
		if err := q.DeleteSavedSearchItems(ctx, sqlcgen.DeleteSavedSearchItemsParams{SavedSearchID: in.ID, UserID: userID}); err != nil {
			return err
		}
		deleted, err = q.DeleteSavedSearch(ctx, sqlcgen.DeleteSavedSearchParams{ID: in.ID, UserID: userID})
		return err
	})
	if err != nil {
		return nil, publishError("delete collection", err)
	}
	if deleted == 0 {
		return nil, huma.Error404NotFound("collection not found")
	}
	row := sqlcgen.SavedSearch{
		ID: existing.ID, UserID: existing.UserID, Name: existing.Name, QueryJson: existing.QueryJson,
		Shared: existing.Shared, CreatedAt: existing.CreatedAt, UpdatedAt: existing.UpdatedAt,
	}
	if err := s.writeCollectionAudit(ctx, audit.EventCollectionDeleted, row); err != nil {
		return nil, err
	}
	return okOutput(), nil
}

// --- POST /api/v1/collections/{id}/items ---

type CollectionItemsInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Add    []int64 `json:"add,omitempty" maxItems:"500" doc:"node ids to include"`
		Remove []int64 `json:"remove,omitempty" maxItems:"500" doc:"node ids to exclude"`
		Token  string  `json:"token,omitempty" maxLength:"64" doc:"preview token; needed for a publishing collection"`
	}
}

// checkItemChange bounds one items request.
func checkItemChange(add, remove []int64) error {
	if len(add) > collectionItemsMax || len(remove) > collectionItemsMax {
		return huma.Error422UnprocessableEntity(fmt.Sprintf("add and remove take at most %d ids each", collectionItemsMax))
	}
	for _, id := range add {
		if slices.Contains(remove, id) {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("id %d is in both add and remove", id))
		}
	}
	return nil
}

// resolveItemModes maps the current version of each id to the mode asked
// for. Two ids of one version chain are the same asset, which cannot be in
// both.
func resolveItemModes(ctx context.Context, q *sqlcgen.Queries, add, remove []int64) (map[int64]string, error) {
	modes := map[int64]string{}
	for _, side := range []struct {
		mode string
		ids  []int64
	}{{collectionItemInclude, add}, {collectionItemExclude, remove}} {
		for _, id := range side.ids {
			live, err := currentVersionID(ctx, q, id)
			if err != nil {
				return nil, err
			}
			if m, ok := modes[live]; ok && m != side.mode {
				return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("id %d names an asset that is in both add and remove", id))
			}
			modes[live] = side.mode
		}
	}
	return modes, nil
}

// checkCollectionWriter is who may change a collection: its owner, or for a
// publishing one any admin.
func (s *Server) checkCollectionWriter(ctx context.Context, row sqlcgen.GetVisibleSavedSearchRow, userID int64) error {
	if row.PublishEnabled == 1 {
		if !s.callerIsAdmin(ctx) {
			return huma.Error403Forbidden(msgRuleAdminOnly)
		}
		return nil
	}
	if row.UserID != userID {
		return huma.Error403Forbidden("only the owner may change a collection")
	}
	return nil
}

// confirmRuleChange previews a change to a publishing collection and checks
// the token the person got from their own preview.
func (s *Server) confirmRuleChange(ctx context.Context, id, userID int64, token string, change ruleChange) (*rulePreview, error) {
	if token == "" {
		return nil, huma.Error422UnprocessableEntity(msgRuleTokenMissing)
	}
	p, err := s.previewRule(ctx, id, userID, change)
	if err != nil {
		return nil, err
	}
	if p.token != token {
		return nil, huma.Error409Conflict(msgRuleChanged)
	}
	return &p, nil
}

// recheckRuleTx re-reads a collection on the writer before it is changed: it
// may have been deleted, switched to publishing, or changed since preview.
func recheckRuleTx(ctx context.Context, q *sqlcgen.Queries, seen sqlcgen.GetVisibleSavedSearchRow, userID int64, preview *rulePreview) error {
	row, err := q.GetVisibleSavedSearch(ctx, sqlcgen.GetVisibleSavedSearchParams{ID: seen.ID, UserID: userID})
	if errors.Is(err, sql.ErrNoRows) {
		return huma.Error404NotFound("collection not found")
	}
	if err != nil {
		return err
	}
	if row.PublishEnabled != seen.PublishEnabled {
		return huma.Error409Conflict(msgRuleChanged)
	}
	if preview == nil {
		return nil
	}
	return checkRuleUnchangedTx(ctx, q, row, preview.before)
}

// uniqueNodeIDs drops repeats, keeping the first-seen order.
func uniqueNodeIDs(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// currentVersionID follows superseded_by from id to the node the list can
// show, so an id read before a rescan still picks the asset. An unknown id
// is a 422.
func currentVersionID(ctx context.Context, q *sqlcgen.Queries, id int64) (int64, error) {
	node, err := q.GetMediaNodeByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, huma.Error422UnprocessableEntity(fmt.Sprintf("unknown asset id %d", id))
	}
	for err == nil && node.SupersededBy.Valid {
		node, err = q.GetMediaNodeByID(ctx, node.SupersededBy.Int64)
	}
	if err != nil {
		return 0, err
	}
	return node.ID, nil
}

// handleCollectionItems hand-picks assets into (add) and out of (remove) a
// collection. Only the owner, and only a person, may (for a publishing
// collection, an admin). A node is included or
// excluded, never both: each side replaces the other.
func (s *Server) handleCollectionItems(ctx context.Context, in *CollectionItemsInput) (*CollectionOutput, error) {
	add, remove := uniqueNodeIDs(in.Body.Add), uniqueNodeIDs(in.Body.Remove)
	if len(add)+len(remove) == 0 {
		return nil, huma.Error422UnprocessableEntity("add or remove must name at least one id")
	}
	if err := checkItemChange(in.Body.Add, in.Body.Remove); err != nil {
		return nil, err
	}
	userID, err := s.collectionEditor(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := s.visibleCollection(ctx, in.ID, userID)
	if err != nil {
		return nil, err
	}
	if err := s.checkCollectionWriter(ctx, existing, userID); err != nil {
		return nil, err
	}
	var preview *rulePreview
	if existing.PublishEnabled == 1 {
		if preview, err = s.confirmRuleChange(ctx, in.ID, userID, in.Body.Token, ruleChange{add: add, remove: remove}); err != nil {
			return nil, err
		}
	}
	// Rows actually written per mode, for the audit: re-adding an included
	// node or naming two versions of one asset changes less than was asked.
	changed := map[string]int64{}
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := recheckRuleTx(ctx, q, existing, userID, preview); err != nil {
			return err
		}
		// Resolve both sides before writing.
		modes, err := resolveItemModes(ctx, q, add, remove)
		if err != nil {
			return err
		}
		for id, mode := range modes {
			rows, err := q.UpsertSavedSearchItem(ctx, sqlcgen.UpsertSavedSearchItemParams{
				SavedSearchID: in.ID, NodeID: id, Mode: mode, AddedByUserID: userID,
			})
			if err != nil {
				return err
			}
			changed[mode] += rows
			if preview != nil && rows > 0 {
				if err := dirty.MarkTx(ctx, q, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
	var statusErr huma.StatusError
	if errors.As(err, &statusErr) {
		return nil, statusErr
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("change collection items", err)
	}
	if s.audit != nil {
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), audit.EventCollectionItemsChanged, "collection", strconv.FormatInt(in.ID, 10), map[string]any{
			"added": changed[collectionItemInclude], "removed": changed[collectionItemExclude],
		}); err != nil {
			return nil, huma.Error500InternalServerError("write audit", err)
		}
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	full, err := s.visibleCollection(ctx, in.ID, userID)
	if err != nil {
		return nil, err
	}
	return &CollectionOutput{Body: toCollectionDTO(full)}, nil
}

// callerIsAdmin reports whether the request's principal is an admin, by
// the same rule as the settings routes.
func (s *Server) callerIsAdmin(ctx context.Context) bool {
	p, ok := auth.From(ctx)
	if !ok {
		return false
	}
	var allowedGroups []string
	if cfg := s.cfg(); cfg != nil {
		allowedGroups = cfg.Authz.Groups
	}
	localView, _ := auth.FromUser(ctx)
	return auth.IsAdmin(p, allowedGroups, localView)
}

// collectionWritten audits a create or update and returns the row with
// its owner's name.
func (s *Server) collectionWritten(ctx context.Context, event string, row sqlcgen.SavedSearch) (*CollectionOutput, error) {
	if err := s.writeCollectionAudit(ctx, event, row); err != nil {
		return nil, err
	}
	full, err := s.visibleCollection(ctx, row.ID, row.UserID)
	if err != nil {
		return nil, err
	}
	return &CollectionOutput{Body: toCollectionDTO(full)}, nil
}

func (s *Server) writeCollectionAudit(ctx context.Context, event string, row sqlcgen.SavedSearch) error {
	if s.audit != nil {
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), event, "collection", strconv.FormatInt(row.ID, 10), map[string]any{
			"name": row.Name, "query": json.RawMessage(row.QueryJson), "shared": row.Shared == 1, "ownerUserId": row.UserID,
		}); err != nil {
			return huma.Error500InternalServerError("write audit", err)
		}
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return nil
}
