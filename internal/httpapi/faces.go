package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
)

// Face recognition routes (docs/people.md). Reads are open to any signed-in
// person and to MCP read tokens (PAT group tags-read). Writes need a person:
// bearer tokens and devices are refused, and non-admins may
// make them like tag and location writes (isUserEnrichment). Rescan and wipe
// are admin-only. Embeddings never appear in any response.

// isFacesReadAPI reports the face GET routes an MCP read token may use.
func isFacesReadAPI(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return false
	}
	// Face crops, name suggestions and the same-person list are person-only.
	if strings.HasSuffix(path, "/crop") || path == "/api/v1/faces/name-suggestions" || path == "/api/v1/faces/same-person" {
		return false
	}
	if strings.HasPrefix(path, "/api/v1/faces/") && path != "/api/v1/faces/" {
		return true
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/assets/")
	parts := strings.Split(rest, "/")
	return ok && len(parts) == 2 && parts[0] != "" && parts[1] == "faces"
}

// isFacesWriteAPI reports the face writes a non-admin person may make.
// /api/v1/faces/rescan and DELETE /api/v1/faces stay admin-only.
func isFacesWriteAPI(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/v1/faces/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	switch {
	case len(parts) == 2 && parts[0] == "same-person" && parts[1] == "dismiss":
		return true
	case len(parts) == 2 && parts[0] == "review" && parts[1] == "bulk":
		return true
	case len(parts) == 2 && parts[0] == "clusters" && parts[1] != "":
		return true // PUT name, DELETE forget
	case len(parts) == 3 && parts[0] == "clusters" && parts[1] != "":
		return parts[2] == "merge" || parts[2] == "hide" || parts[2] == "unhide"
	case len(parts) == 3 && parts[0] == "name-suggestions" && parts[1] != "":
		return parts[2] == "accept" || parts[2] == "dismiss"
	case len(parts) == 3 && parts[0] == "appearances" && parts[1] != "":
		return parts[2] == "confirm" || parts[2] == "reject" || parts[2] == "move"
	}
	return false
}

func faceBearer(ctx context.Context) bool {
	p, _ := auth.From(ctx)
	return p.AuthProvider == auth.AuthProviderPAT || p.AuthProvider == auth.AuthProviderOAuth
}

func requireFacePerson(ctx context.Context) error {
	p, ok := auth.From(ctx)
	if !ok || !p.Authenticated || p.Kind != auth.KindUser {
		return huma.Error401Unauthorized("authentication required")
	}
	if faceBearer(ctx) {
		return huma.Error403Forbidden("face review requires a person")
	}
	return nil
}

func faceNameForReader(name string, hidden int64, bearer bool) string {
	if hidden == 1 && bearer {
		return ""
	}
	return name
}

func faceError(err error, what string) error {
	var se huma.StatusError
	if errors.As(err, &se) { // Auth errors are already shaped.
		return err
	}
	switch {
	case errors.Is(err, faces.ErrNotFound):
		return huma.Error404NotFound(what + " not found")
	case errors.Is(err, faces.ErrInvalidName):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, faces.ErrNotAProposal), errors.Is(err, faces.ErrSameCluster), errors.Is(err, faces.ErrModelMismatch),
		errors.Is(err, faces.ErrNamesDiffer):
		return huma.Error409Conflict(err.Error())
	}
	return huma.Error500InternalServerError(what, err)
}

// --- DTOs -----------------------------------------------------------------

type faceClusterDTO struct {
	ID      int64  `json:"id"`
	Name    string `json:"name,omitempty"`
	Hidden  bool   `json:"hidden"`
	Count   int64  `json:"count"`
	Review  int64  `json:"review"`
	CoverID int64  `json:"coverAppearanceId,omitempty"`
}

type faceAppearanceDTO struct {
	ID          int64   `json:"id"`
	AssetID     int64   `json:"assetId"`
	AssetUUID   string  `json:"assetUuid"`
	FileName    string  `json:"fileName"`
	BestFrameMs int64   `json:"bestFrameMs"`
	FirstMs     int64   `json:"firstMs"`
	LastMs      int64   `json:"lastMs"`
	Frames      int64   `json:"frames"`
	State       string  `json:"state"`
	AssignedBy  string  `json:"assignedBy,omitempty"`
	Similarity  float64 `json:"similarity"`
}

type assetFaceDTO struct {
	ID          int64      `json:"id"`
	ClusterID   int64      `json:"clusterId,omitempty"`
	Name        string     `json:"name,omitempty"`
	Hidden      bool       `json:"hidden"`
	BestFrameMs int64      `json:"bestFrameMs"`
	FirstMs     int64      `json:"firstMs"`
	LastMs      int64      `json:"lastMs"`
	Frames      int64      `json:"frames"`
	State       string     `json:"state"`
	AssignedBy  string     `json:"assignedBy,omitempty"`
	Similarity  float64    `json:"similarity"`
	Box         [4]float64 `json:"box"` // x1, y1, x2, y2 as fractions of the frame
	// SeenMs lists the sampled times (ms, ascending) at which this face was
	// found; SampleStepMs is the spacing between sampled frames in the clip.
	// Both are samples: a gap between two times is unseen, not absent. Omitted
	// for a hidden person and for an appearance with no frame rows yet.
	SeenMs       []int64 `json:"seenMs,omitempty"`
	SampleStepMs int64   `json:"sampleStepMs,omitempty"`
}

type faceReviewDTO struct {
	AppearanceID int64   `json:"appearanceId"`
	AssetID      int64   `json:"assetId"`
	AssetUUID    string  `json:"assetUuid"`
	FileName     string  `json:"fileName"`
	ClusterID    int64   `json:"clusterId"`
	Name         string  `json:"name"`
	Similarity   float64 `json:"similarity"`
	BestFrameMs  int64   `json:"bestFrameMs"`
}

// --- reads ----------------------------------------------------------------

type FaceStatusOutput struct {
	Body struct {
		Enabled    bool   `json:"enabled"`
		Configured bool   `json:"configured"`
		Reachable  bool   `json:"reachable"`
		Model      string `json:"model"`
		// ModelMismatch: face data exists from another model; the worker
		// scans nothing until it is wiped (DELETE /api/v1/faces).
		ModelMismatch bool             `json:"modelMismatch"`
		Scans         map[string]int64 `json:"scans"`
		// Backlog counts originals the worker still has to scan (0 while
		// face recognition is off): new or
		// changed files, retries, and videos waiting for a rescan after a
		// sampling change.
		Backlog int64 `json:"backlog"`
		Review  int64 `json:"review"`
	}
}

func (s *Server) handleFaceStatus(ctx context.Context, _ *struct{}) (*FaceStatusOutput, error) {
	out := &FaceStatusOutput{}
	out.Body.Scans = map[string]int64{}
	if c := s.cfg(); c != nil {
		out.Body.Enabled = c.Faces.Enabled
		out.Body.Model = c.Faces.Model
		out.Body.Configured = strings.TrimSpace(c.Faces.MLURL) != ""
		if out.Body.Enabled && out.Body.Configured {
			out.Body.Reachable = s.upstream.faces.get(ctx, c.Faces.MLURL, func(ctx context.Context) bool {
				pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				return faces.NewClient(c.Faces.MLURL, c.Faces.Model, 0).Ping(pctx) == nil
			})
		}
	}
	if out.Body.Model != "" {
		n, err := s.db.Reader.CountFaceAppearancesOtherModel(ctx, out.Body.Model)
		if err != nil {
			return nil, huma.Error500InternalServerError("face status", err)
		}
		out.Body.ModelMismatch = n > 0
	}
	rows, err := s.db.Reader.CountFaceScanStates(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("face status", err)
	}
	for _, r := range rows {
		out.Body.Scans[r.State] = r.Count
	}
	if c := s.cfg(); c != nil && c.Faces.Enabled {
		sampling := faces.Sampling(c.Faces.FrameIntervalSec, c.Faces.MaxFramesPerClip)
		if out.Body.Backlog, err = s.db.Reader.CountFaceScanBacklog(ctx, sqlcgen.CountFaceScanBacklogParams{
			Model: c.Faces.Model, Sampling: sampling,
		}); err != nil {
			return nil, huma.Error500InternalServerError("face status", err)
		}
	}
	if out.Body.Review, err = s.db.Reader.CountFaceReviewQueue(ctx); err != nil {
		return nil, huma.Error500InternalServerError("face status", err)
	}
	return out, nil
}

// smallFaceHeight is the face height, as a fraction of the frame height,
// below which hideSmall leaves out an unnamed person seen once: a stranger
// far in the background, too small to recognise.
const smallFaceHeight = 0.05

type ListFaceClustersInput struct {
	// Named filters by whether the person has a name: all, yes or no.
	Named  string `query:"named" enum:"all,yes,no" default:"all"`
	Hidden bool   `query:"hidden"`
	// IncludeHidden lists hidden people after all the visible ones, in the
	// same paged list. It cannot be combined with hidden.
	IncludeHidden  bool  `query:"includeHidden"`
	MinAppearances int64 `query:"minAppearances" minimum:"0" default:"2"`
	// HideSmall leaves out unnamed people whose only face is lower than
	// smallFaceHeight.
	HideSmall bool  `query:"hideSmall"`
	Limit     int64 `query:"limit" minimum:"1" maximum:"200" default:"100"`
	Offset    int64 `query:"offset" minimum:"0" default:"0"`
}

type ListFaceClustersOutput struct {
	Body struct {
		Clusters []faceClusterDTO `json:"clusters"`
		// BelowMinAppearances counts the unnamed people left out for having
		// fewer than minAppearances faces (but at least one), so the people
		// page can say they exist. 0 when named=yes.
		BelowMinAppearances int64 `json:"belowMinAppearances"`
		// SmallSeenOnce counts the people hideSmall leaves out under the
		// other filters, or would leave out when it is not set.
		SmallSeenOnce int64 `json:"smallSeenOnce"`
		// Total counts the people matching the filters, ignoring limit and
		// offset.
		Total int64 `json:"total"`
	}
}

func (s *Server) handleListFaceClusters(ctx context.Context, in *ListFaceClustersInput) (*ListFaceClustersOutput, error) {
	if in.Hidden && in.IncludeHidden {
		return nil, huma.Error422UnprocessableEntity("hidden and includeHidden cannot both be set")
	}
	named := int64(-1)
	switch in.Named {
	case "yes":
		named = 1
	case "no":
		named = 0
	}
	hidden := int64(0)
	if in.Hidden {
		hidden = 1
	}
	includeHidden := int64(0)
	if in.IncludeHidden {
		includeHidden = 1
	}
	hideSmall := int64(0)
	if in.HideSmall {
		hideSmall = 1
	}
	rows, err := s.db.Reader.ListFaceClusterSummaries(ctx, sqlcgen.ListFaceClusterSummariesParams{
		IncludeHidden: includeHidden, Hidden: hidden, Named: named, MinCount: in.MinAppearances,
		HideSmall: hideSmall, SmallHeight: smallFaceHeight, Lim: in.Limit, Off: in.Offset,
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list people", err)
	}
	out := &ListFaceClustersOutput{}
	out.Body.Total, err = s.db.Reader.CountFaceClusters(ctx, sqlcgen.CountFaceClustersParams{
		IncludeHidden: includeHidden, Hidden: hidden, Named: named, MinCount: in.MinAppearances,
		HideSmall: hideSmall, SmallHeight: smallFaceHeight,
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list people", err)
	}
	// Above one appearance, minAppearances already leaves out everyone seen once.
	if named != 1 && in.MinAppearances <= 1 {
		out.Body.SmallSeenOnce, err = s.db.Reader.CountSmallSeenOnceFaceClusters(ctx, sqlcgen.CountSmallSeenOnceFaceClustersParams{
			IncludeHidden: includeHidden, Hidden: hidden, SmallHeight: smallFaceHeight,
		})
		if err != nil {
			return nil, huma.Error500InternalServerError("list people", err)
		}
	}
	if named != 1 && in.MinAppearances > 1 {
		out.Body.BelowMinAppearances, err = s.db.Reader.CountUnnamedFaceClustersBelowMin(ctx, sqlcgen.CountUnnamedFaceClustersBelowMinParams{
			IncludeHidden: includeHidden, Hidden: hidden, MinCount: in.MinAppearances,
		})
		if err != nil {
			return nil, huma.Error500InternalServerError("list people", err)
		}
	}
	out.Body.Clusters = make([]faceClusterDTO, len(rows))
	bearer := faceBearer(ctx)
	for i, r := range rows {
		out.Body.Clusters[i] = faceClusterDTO{
			ID: r.ID, Name: faceNameForReader(r.PersonName.String, r.Hidden, bearer), Hidden: r.Hidden == 1,
			Count: r.Count, Review: r.Review, CoverID: r.CoverID,
		}
	}
	return out, nil
}

type FaceClusterPathInput struct {
	ID int64 `path:"id"`
}

type ListFaceClusterAppearancesInput struct {
	ID     int64 `path:"id"`
	Limit  int64 `query:"limit" minimum:"1" maximum:"200" default:"100"`
	Offset int64 `query:"offset" minimum:"0" default:"0"`
}

type FaceClusterDetailOutput struct {
	Body struct {
		Cluster     faceClusterDTO      `json:"cluster"`
		Appearances []faceAppearanceDTO `json:"appearances"`
	}
}

func (s *Server) handleFaceClusterAppearances(ctx context.Context, in *ListFaceClusterAppearancesInput) (*FaceClusterDetailOutput, error) {
	c, err := s.db.Reader.GetFaceClusterSummary(ctx, in.ID)
	if err != nil {
		return nil, faceError(notFoundIfNoRows(err), "person")
	}
	rows, err := s.db.Reader.ListFaceClusterAppearances(ctx, sqlcgen.ListFaceClusterAppearancesParams{
		ClusterID: nullInt(in.ID), Limit: in.Limit, Offset: in.Offset,
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list appearances", err)
	}
	out := &FaceClusterDetailOutput{}
	out.Body.Cluster = faceClusterDTO{ID: c.ID, Name: faceNameForReader(c.PersonName.String, c.Hidden, faceBearer(ctx)), Hidden: c.Hidden == 1,
		Count: c.Count, Review: c.Review, CoverID: c.CoverID}
	out.Body.Appearances = make([]faceAppearanceDTO, len(rows))
	for i, r := range rows {
		out.Body.Appearances[i] = faceAppearanceDTO{
			ID: r.ID, AssetID: r.NodeID, AssetUUID: r.NodeUuid, FileName: r.FileName,
			BestFrameMs: r.BestFrameMs, FirstMs: r.FirstMs, LastMs: r.LastMs, Frames: r.Frames,
			State: r.State, AssignedBy: r.AssignedBy.String, Similarity: r.Similarity,
		}
	}
	return out, nil
}

type AssetFacesOutput struct {
	Body struct {
		Faces []assetFaceDTO `json:"faces"`
	}
}

func (s *Server) handleAssetFaces(ctx context.Context, in *AssetPathInput) (*AssetFacesOutput, error) {
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	rows, err := s.db.Reader.ListNodeFaceAppearances(ctx, in.ID)
	if err != nil {
		return nil, huma.Error500InternalServerError("asset faces", err)
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		if r.Hidden == 0 {
			ids = append(ids, r.ID)
		}
	}
	seen, steps, err := s.faceSightings(ctx, s.db.Reader, ids, []int64{in.ID})
	if err != nil {
		return nil, err
	}
	out := &AssetFacesOutput{}
	out.Body.Faces = make([]assetFaceDTO, len(rows))
	for i, r := range rows {
		name := r.PersonName.String
		if r.Hidden == 1 {
			name = "" // a hidden person's name is not shown (nor sent to assistants)
		}
		out.Body.Faces[i] = assetFaceDTO{
			ID: r.ID, ClusterID: r.ClusterID.Int64, Name: name, Hidden: r.Hidden == 1,
			BestFrameMs: r.BestFrameMs, FirstMs: r.FirstMs, LastMs: r.LastMs, Frames: r.Frames,
			State: r.State, AssignedBy: r.AssignedBy.String, Similarity: r.Similarity,
			Box: [4]float64{r.X1, r.Y1, r.X2, r.Y2},
		}
		if ms := seen[r.ID]; r.Hidden == 0 && len(ms) > 0 {
			out.Body.Faces[i].SeenMs, out.Body.Faces[i].SampleStepMs = ms, steps[in.ID]
		}
	}
	return out, nil
}

// faceSightings reads the sampled times of the given appearances (ascending
// per appearance) and the sample step of the given nodes' scans, in two
// queries. Callers pass only appearances they already show.
func (s *Server) faceSightings(ctx context.Context, q *sqlcgen.Queries, appearanceIDs, nodeIDs []int64) (map[int64][]int64, map[int64]int64, error) {
	seen, steps := map[int64][]int64{}, map[int64]int64{}
	if len(appearanceIDs) == 0 {
		return seen, steps, nil
	}
	rawA, err := json.Marshal(appearanceIDs)
	if err != nil {
		return nil, nil, huma.Error500InternalServerError("face sightings", err)
	}
	rows, err := q.ListFaceAppearanceFrameMs(ctx, string(rawA))
	if err != nil {
		return nil, nil, huma.Error500InternalServerError("face sightings", err)
	}
	for _, r := range rows {
		seen[r.AppearanceID] = append(seen[r.AppearanceID], r.FrameMs)
	}
	if len(seen) == 0 {
		return seen, steps, nil
	}
	rawN, err := json.Marshal(nodeIDs)
	if err != nil {
		return nil, nil, huma.Error500InternalServerError("face sightings", err)
	}
	st, err := q.ListFaceSampleSteps(ctx, string(rawN))
	if err != nil {
		return nil, nil, huma.Error500InternalServerError("face sightings", err)
	}
	for _, r := range st {
		steps[r.NodeID] = r.SampleStepMs
	}
	return seen, steps, nil
}

type FaceReviewInput struct {
	Limit  int64 `query:"limit" minimum:"1" maximum:"200" default:"50"`
	Offset int64 `query:"offset" minimum:"0" default:"0"`
}

type FaceReviewOutput struct {
	Body struct {
		Items []faceReviewDTO `json:"items"`
		Total int64           `json:"total"`
	}
}

func (s *Server) handleFaceReview(ctx context.Context, in *FaceReviewInput) (*FaceReviewOutput, error) {
	rows, err := s.db.Reader.ListFaceReviewQueue(ctx, sqlcgen.ListFaceReviewQueueParams{Limit: in.Limit, Offset: in.Offset})
	if err != nil {
		return nil, huma.Error500InternalServerError("face review", err)
	}
	out := &FaceReviewOutput{}
	if out.Body.Total, err = s.db.Reader.CountFaceReviewQueue(ctx); err != nil {
		return nil, huma.Error500InternalServerError("face review", err)
	}
	out.Body.Items = make([]faceReviewDTO, len(rows))
	bearer := faceBearer(ctx)
	for i, r := range rows {
		out.Body.Items[i] = faceReviewDTO{
			AppearanceID: r.ID, AssetID: r.NodeID, AssetUUID: r.NodeUuid, FileName: r.FileName,
			ClusterID: r.ClusterID.Int64, Name: faceNameForReader(r.PersonName.String, r.Hidden, bearer),
			Similarity: r.Similarity, BestFrameMs: r.BestFrameMs,
		}
	}
	return out, nil
}

// handleFaceCrop serves a face crop JPEG. Registered on the mux (Huma is
// JSON-only), like thumbnails. No side effects.
func (s *Server) handleFaceCrop(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || s.faceCrops == nil || faceBearer(r.Context()) {
		http.NotFound(w, r)
		return
	}
	// A forgotten face's crop is never served, even if a file outlived it;
	// nor one whose asset is trashed, archived or superseded (a restored
	// asset shows its faces again) or has a reserved path.
	a, err := s.db.Reader.GetFaceAppearance(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if node, err := s.db.Reader.GetMediaNodeByID(r.Context(), a.NodeID); err != nil ||
		node.LifecycleState == "ARCHIVED" || node.LifecycleState == "TRASHED" || node.SupersededBy.Valid ||
		s.reservedCache(node.FilePath) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(s.faceCrops.Path(id))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", "image/jpeg")
	// Ids are never reused (AUTOINCREMENT), so a crop never changes; a
	// forgotten person's crop is deleted, and private caching keeps it off
	// shared proxies.
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = io.Copy(w, f)
}

func notFoundIfNoRows(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return faces.ErrNotFound
	}
	return err
}

func nullInt(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: true} }

// --- writes ---------------------------------------------------------------

// faceWrite runs fn in a writer transaction for a person, then audits and
// broadcasts. Crops of deleted appearances are removed after the commit.
func (s *Server) faceWrite(ctx context.Context, event, resourceID string, details map[string]any, fn func(q *sqlcgen.Queries) ([]int64, error)) error {
	if faceBearer(ctx) {
		return huma.Error403Forbidden("face review requires a person")
	}
	if _, err := s.locationEditor(ctx); err != nil {
		return err
	}
	var deleted []int64
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		deleted, err = fn(q)
		return err
	})
	if err != nil {
		return err
	}
	if s.faceCrops != nil {
		if err := s.faceCrops.Delete(deleted...); err != nil {
			s.log.Warn("faces: delete crops (the startup sweep retries)", "err", err)
		}
	}
	if event == "" { // the caller audits once it knows what happened
		return nil
	}
	return s.writeFaceAudit(ctx, event, resourceID, details)
}

func (s *Server) faceAutoAssign() float64 {
	if cfg := s.cfg(); cfg != nil {
		return float64(cfg.Faces.AutoAssignPercent) / 100
	}
	return 0.60
}

func (s *Server) writeFaceAudit(ctx context.Context, event, resourceID string, details map[string]any) error {
	if s.audit != nil {
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), event, "face", resourceID, details); err != nil {
			return huma.Error500InternalServerError("write audit", err)
		}
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return nil
}

type NameFaceClusterInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"256"`
	}
}

type FaceClusterIDOutput struct {
	Body struct {
		ID int64 `json:"id"`
	}
}

func (s *Server) handleNameFaceCluster(ctx context.Context, in *NameFaceClusterInput) (*FaceClusterIDOutput, error) {
	var kept int64
	var rematch faces.RematchResult
	autoAssign := s.faceAutoAssign()
	err := s.faceWrite(ctx, "", "", nil,
		func(q *sqlcgen.Queries) (_ []int64, err error) {
			kept, err = faces.NameClusterTx(ctx, q, in.ID, in.Body.Name)
			if err != nil {
				return nil, err
			}
			rematch, err = faces.RematchTx(ctx, q, []int64{kept}, autoAssign)
			return nil, err
		})
	if err != nil {
		return nil, faceError(err, "person")
	}
	event, details := faceNamingAudit(in.ID, kept, in.Body.Name)
	details["rematch"] = rematch
	if err := s.writeFaceAudit(ctx, event, strconv.FormatInt(in.ID, 10), details); err != nil {
		return nil, err
	}
	out := &FaceClusterIDOutput{}
	out.Body.ID = kept
	return out, nil
}

func faceNamingAudit(id, kept int64, name string) (string, map[string]any) {
	// Naming a person with a name someone already has merges the two.
	event, details := audit.EventFaceNamed, map[string]any{"name": strings.TrimSpace(name)}
	if kept != id {
		event, details["into"] = audit.EventFaceMerged, kept
	}
	return event, details
}

type MergeFaceClusterInput struct {
	ID   int64 `path:"id"`
	Body struct {
		Into int64 `json:"into"`
	}
}

// handleMergeFaceCluster returns the surviving cluster: into, except that
// a named person is never merged into an unnamed one (that goes the other
// way, keeping the name), nor a hidden unnamed cluster into a visible
// unnamed one (keeping the person hidden).
func (s *Server) handleMergeFaceCluster(ctx context.Context, in *MergeFaceClusterInput) (*FaceClusterIDOutput, error) {
	var kept int64
	var rematch faces.RematchResult
	var rematched bool
	autoAssign := s.faceAutoAssign()
	err := s.faceWrite(ctx, "", "", nil, func(q *sqlcgen.Queries) (_ []int64, err error) {
		kept, err = faces.MergeClustersTx(ctx, q, in.ID, in.Body.Into)
		if err != nil {
			return nil, err
		}
		c, err := q.GetFaceCluster(ctx, kept)
		if err != nil {
			return nil, err
		}
		if c.PersonName.Valid {
			rematch, err = faces.RematchTx(ctx, q, []int64{kept}, autoAssign)
			if err != nil {
				return nil, err
			}
			rematched = true
		}
		return nil, nil
	})
	if err != nil {
		return nil, faceError(err, "person")
	}
	details := map[string]any{"into": in.Body.Into, "kept": kept}
	if rematched {
		details["rematch"] = rematch
	}
	if err := s.writeFaceAudit(ctx, audit.EventFaceMerged, strconv.FormatInt(in.ID, 10), details); err != nil {
		return nil, err
	}
	out := &FaceClusterIDOutput{}
	out.Body.ID = kept
	return out, nil
}

// HideFaceClusterOutput reports how many faces seen once the hide collected.
type HideFaceClusterOutput struct {
	Body struct {
		OK        bool `json:"ok"`
		Collected int  `json:"collected"`
	}
}

func (s *Server) handleHideFaceCluster(ctx context.Context, in *FaceClusterPathInput) (*HideFaceClusterOutput, error) {
	out := &HideFaceClusterOutput{}
	err := s.faceWrite(ctx, "", "", nil, func(q *sqlcgen.Queries) (_ []int64, err error) {
		out.Body.Collected, err = faces.SetHiddenTx(ctx, q, in.ID, true)
		return nil, err
	})
	if err != nil {
		return nil, faceError(err, "person")
	}
	if err := s.writeFaceAudit(ctx, audit.EventFaceHidden, strconv.FormatInt(in.ID, 10),
		map[string]any{"collected": out.Body.Collected}); err != nil {
		return nil, err
	}
	out.Body.OK = true
	return out, nil
}

func (s *Server) handleUnhideFaceCluster(ctx context.Context, in *FaceClusterPathInput) (*OKOutput, error) {
	err := s.faceWrite(ctx, audit.EventFaceUnhidden, strconv.FormatInt(in.ID, 10), nil,
		func(q *sqlcgen.Queries) ([]int64, error) {
			_, err := faces.SetHiddenTx(ctx, q, in.ID, false)
			return nil, err
		})
	if err != nil {
		return nil, faceError(err, "person")
	}
	return okOutput(), nil
}

// handleForgetFaceCluster deletes a person's face data: appearances,
// embeddings, crops and face-derived tags.
func (s *Server) handleForgetFaceCluster(ctx context.Context, in *FaceClusterPathInput) (*OKOutput, error) {
	err := s.faceWrite(ctx, audit.EventFaceForgotten, strconv.FormatInt(in.ID, 10), nil,
		func(q *sqlcgen.Queries) ([]int64, error) { return faces.ForgetClusterTx(ctx, q, in.ID) })
	if err != nil {
		return nil, faceError(err, "person")
	}
	return okOutput(), nil
}

type FaceAppearancePathInput struct {
	ID int64 `path:"id"`
}

func (s *Server) handleConfirmFace(ctx context.Context, in *FaceAppearancePathInput) (*OKOutput, error) {
	var rematch faces.RematchResult
	var rematched bool
	autoAssign := s.faceAutoAssign()
	err := s.faceWrite(ctx, "", "", nil,
		func(q *sqlcgen.Queries) ([]int64, error) {
			a, getErr := q.GetFaceAppearance(ctx, in.ID)
			if err := faces.ConfirmTx(ctx, q, in.ID); err != nil {
				return nil, err
			}
			if getErr == nil && a.ClusterID.Valid {
				var err error
				rematch, err = faces.RematchTx(ctx, q, []int64{a.ClusterID.Int64}, autoAssign)
				if err != nil {
					return nil, err
				}
				rematched = true
			}
			return nil, nil
		})
	if err != nil {
		return nil, faceError(err, "face")
	}
	var details map[string]any
	if rematched {
		details = map[string]any{"rematch": rematch}
	}
	if err := s.writeFaceAudit(ctx, audit.EventFaceConfirmed, strconv.FormatInt(in.ID, 10), details); err != nil {
		return nil, err
	}
	return okOutput(), nil
}

func (s *Server) handleRejectFace(ctx context.Context, in *FaceAppearancePathInput) (*OKOutput, error) {
	var removed faces.Removed
	err := s.faceWrite(ctx, audit.EventFaceRejected, strconv.FormatInt(in.ID, 10), nil,
		func(q *sqlcgen.Queries) (_ []int64, err error) {
			removed, err = faces.RejectTx(ctx, q, in.ID)
			return nil, err
		})
	if err != nil {
		return nil, faceError(err, "face")
	}
	if err := s.auditEmptiedPeople(ctx, removed); err != nil {
		return nil, err
	}
	return okOutput(), nil
}

// auditEmptiedPeople records named people removed because a person's reject
// or move took their last face: their name and tags are gone, like a
// forget (same event and resource id). The write that caused it already
// broadcast, so this only writes the audit row.
func (s *Server) auditEmptiedPeople(ctx context.Context, removed ...faces.Removed) error {
	if s.audit == nil {
		return nil
	}
	for _, r := range removed {
		if r.ID == 0 || r.Name == "" {
			continue
		}
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), audit.EventFaceForgotten, "face",
			strconv.FormatInt(r.ID, 10), map[string]any{"name": r.Name, "reason": "no faces left"}); err != nil {
			return huma.Error500InternalServerError("write audit", err)
		}
	}
	return nil
}

type MoveFaceInput struct {
	ID   int64 `path:"id"`
	Body struct {
		ClusterID int64 `json:"clusterId"`
	}
}

func (s *Server) handleMoveFace(ctx context.Context, in *MoveFaceInput) (*OKOutput, error) {
	var removed faces.Removed
	var rematch faces.RematchResult
	var rematched bool
	autoAssign := s.faceAutoAssign()
	err := s.faceWrite(ctx, "", "", nil,
		func(q *sqlcgen.Queries) (_ []int64, err error) {
			removed, err = faces.MoveTx(ctx, q, in.ID, in.Body.ClusterID)
			if err != nil {
				return nil, err
			}
			c, err := q.GetFaceCluster(ctx, in.Body.ClusterID)
			if err != nil {
				return nil, err
			}
			if c.PersonName.Valid {
				rematch, err = faces.RematchTx(ctx, q, []int64{in.Body.ClusterID}, autoAssign)
				if err != nil {
					return nil, err
				}
				rematched = true
			}
			return nil, nil
		})
	if err != nil {
		return nil, faceError(err, "face")
	}
	details := map[string]any{"clusterId": in.Body.ClusterID}
	if rematched {
		details["rematch"] = rematch
	}
	if err := s.writeFaceAudit(ctx, audit.EventFaceMoved, strconv.FormatInt(in.ID, 10), details); err != nil {
		return nil, err
	}
	if err := s.auditEmptiedPeople(ctx, removed); err != nil {
		return nil, err
	}
	return okOutput(), nil
}

type FaceReviewBulkInput struct {
	Body struct {
		IDs    []int64 `json:"ids" minItems:"1" maxItems:"200"`
		Action string  `json:"action" enum:"confirm,reject"`
	}
}

type FaceReviewBulkOutput struct {
	Body struct {
		Done    int     `json:"done"`
		Skipped []int64 `json:"skipped"`
	}
}

// handleFaceReviewBulk confirms or rejects proposals in one transaction;
// an id that is no longer a proposal is skipped, not an error.
func (s *Server) handleFaceReviewBulk(ctx context.Context, in *FaceReviewBulkInput) (*FaceReviewBulkOutput, error) {
	out := &FaceReviewBulkOutput{}
	out.Body.Skipped = []int64{}
	var removedNames []faces.Removed
	var rematch faces.RematchResult
	var affectedPeople []int64
	seenPeople := map[int64]bool{}
	autoAssign := s.faceAutoAssign()
	event := audit.EventFaceConfirmed
	if in.Body.Action == "reject" {
		event = audit.EventFaceRejected
	}
	err := s.faceWrite(ctx, "", "", nil,
		func(q *sqlcgen.Queries) ([]int64, error) {
			for _, id := range in.Body.IDs {
				a, err := q.GetFaceAppearance(ctx, id)
				if err != nil || a.State != faces.StateNeedsReview {
					out.Body.Skipped = append(out.Body.Skipped, id)
					continue
				}
				if in.Body.Action == "confirm" {
					err = faces.ConfirmNoRefreshTx(ctx, q, id)
					if err == nil && a.ClusterID.Valid && !seenPeople[a.ClusterID.Int64] {
						seenPeople[a.ClusterID.Int64] = true
						affectedPeople = append(affectedPeople, a.ClusterID.Int64)
					}
				} else {
					var r faces.Removed
					r, err = faces.RejectNoRefreshTx(ctx, q, id)
					removedNames = append(removedNames, r)
				}
				if err != nil {
					return nil, err
				}
				out.Body.Done++
			}
			if _, err := faces.RefreshPeopleTx(ctx, q); err != nil { // once for the whole batch
				return nil, err
			}
			if len(affectedPeople) > 0 {
				var err error
				rematch, err = faces.RematchTx(ctx, q, affectedPeople, autoAssign)
				if err != nil {
					return nil, err
				}
			}
			return nil, nil
		})
	if err != nil {
		return nil, faceError(err, "face")
	}
	details := map[string]any{"ids": in.Body.IDs, "bulk": true}
	if len(affectedPeople) > 0 {
		details["rematch"] = rematch
	}
	if err := s.writeFaceAudit(ctx, event, "", details); err != nil {
		return nil, err
	}
	if err := s.auditEmptiedPeople(ctx, removedNames...); err != nil {
		return nil, err
	}
	return out, nil
}

type FaceRescanInput struct {
	Body struct {
		// AssetID rescans one asset; 0 rescans every asset.
		AssetID int64 `json:"assetId,omitempty"`
	}
}

// handleFaceRescan (admin) forgets scan bookkeeping so the worker scans
// again; existing appearances are replaced asset by asset as it goes.
func (s *Server) handleFaceRescan(ctx context.Context, in *FaceRescanInput) (*OKOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if in.Body.AssetID > 0 {
			_, err := q.DeleteFaceScanState(ctx, in.Body.AssetID)
			return err
		}
		_, err := q.DeleteAllFaceScanStates(ctx)
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("rescan faces", err)
	}
	if err := s.writeFaceAudit(ctx, audit.EventFaceRescan, strconv.FormatInt(in.Body.AssetID, 10), nil); err != nil {
		return nil, err
	}
	s.faces.Kick()
	return okOutput(), nil
}

type FaceRematchOutput struct {
	Body faces.RematchResult
}

// handleFaceRematch (admin) re-runs matching on existing unnamed faces
// against every named, visible person using the current auto-assign threshold.
func (s *Server) handleFaceRematch(ctx context.Context, _ *struct{}) (*FaceRematchOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	var res faces.RematchResult
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		res, err = faces.RematchTx(ctx, q, nil, s.faceAutoAssign())
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("rematch faces", err)
	}
	if err := s.writeFaceAudit(ctx, audit.EventFaceRematch, "", map[string]any{
		"assigned":        res.Assigned,
		"proposed":        res.Proposed,
		"removedClusters": res.RemovedClusters,
	}); err != nil {
		return nil, err
	}
	return &FaceRematchOutput{Body: res}, nil
}

// handleFaceWipe (admin) deletes all face data. Turn faces.enabled off first
// or the worker starts over.
func (s *Server) handleFaceWipe(ctx context.Context, _ *struct{}) (*OKOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := faces.WipeTx(ctx, q)
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("wipe faces", err)
	}
	if s.faceCrops != nil {
		_ = s.faceCrops.DeleteAll()
	}
	if err := s.writeFaceAudit(ctx, audit.EventFaceWiped, "", nil); err != nil {
		return nil, err
	}
	return okOutput(), nil
}
