package httpapi

// Location suggestions: a location proposed for an asset that has none of
// its own, matched by capture time against the clips shot alongside it (see
// internal/geotag for the rule). The proposals are reviewed here; only a
// person's confirm writes a location, and only then.

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/geo"
	"github.com/s3ntin3l8/branchdam/internal/geotag"
	"github.com/s3ntin3l8/branchdam/internal/naming"
)

// locationSuggestionNodeDTO is one side of a suggestion: the asset the
// point is proposed for, or the clip it was taken from.
type locationSuggestionNodeDTO struct {
	ID             int64  `json:"id"`
	FileName       string `json:"fileName"`
	FilePath       string `json:"filePath"`
	ThumbState     string `json:"thumbState"`
	ThumbUpdatedAt int64  `json:"thumbUpdatedAt,omitempty"`
	CapturedAtUnix *int64 `json:"capturedAtUnix,omitempty"`
	// CaptureUtcOffsetMin is the UTC offset at the place of capture, in
	// minutes east; absent when unknown.
	CaptureUtcOffsetMin *int64  `json:"captureUtcOffsetMin,omitempty"`
	CameraModel         *string `json:"cameraModel,omitempty"`
}

// locationSuggestionDTO is a proposal in the review queue.
type locationSuggestionDTO struct {
	ID          int64   `json:"id"`
	NodeID      int64   `json:"nodeId"`
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	City        string  `json:"city"`
	Country     string  `json:"country"`
	CountryCode string  `json:"countryCode"`
	// BasisNodeID is the clip the point was taken from.
	BasisNodeID int64 `json:"basisNodeId"`
	// Mode is "nearest" (the point of the clip closest in time) or
	// "interpolated" (a point between BasisNode, shot before, and
	// BasisAfterNode, shot after).
	Mode string `json:"mode"`
	// CaptureDeltaSeconds is how far the asset was shot from its closest
	// basis clip (the smaller of the two gaps for an interpolated one).
	CaptureDeltaSeconds *int64 `json:"captureDeltaSeconds,omitempty"`
	// State is NEEDS_REVIEW, CONFIRMED or REJECTED.
	State string `json:"state"`
	// Located says whether the asset carries a location now. A proposal
	// whose asset was located since it was made -- a scan found GPS in
	// the file, or a person set the place by hand -- is stale: the
	// confirm would be refused with a conflict, so the row offers only
	// a rejection.
	Located      bool   `json:"located"`
	EvidenceJSON string `json:"evidenceJson"`
	CreatedAt    int64  `json:"createdAt"`
	// Node is the asset the location is proposed for; BasisNode is the
	// clip it came from.
	Node      locationSuggestionNodeDTO `json:"node"`
	BasisNode locationSuggestionNodeDTO `json:"basisNode"`
	// BasisAfterNode is the clip shot after the asset, for an interpolated
	// proposal.
	BasisAfterNode *locationSuggestionNodeDTO `json:"basisAfterNode,omitempty"`
	// FrameSet is set when the asset is a timelapse or panorama set's first
	// frame: one confirm locates every frame of the set.
	FrameSet *frameSetDTO `json:"frameSet,omitempty"`
}

// AssetLocationSuggestionOutput is an asset's pending proposal, or null.
type AssetLocationSuggestionOutput struct {
	Body *locationSuggestionDTO
}

// handleGetAssetLocationSuggestion returns the asset's proposal awaiting
// review, or null. It uses the access check of GET /assets/{id}/location.
func (s *Server) handleGetAssetLocationSuggestion(ctx context.Context, in *AssetPathInput) (*AssetLocationSuggestionOutput, error) {
	if err := s.enrichmentNode(ctx, in.ID); err != nil {
		return nil, err
	}
	row, err := s.db.Reader.GetPendingLocationSuggestionForNode(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return &AssetLocationSuggestionOutput{}, nil
	}
	if err != nil {
		return nil, huma.Error500InternalServerError("get location suggestion", err)
	}
	// Same columns as a queue row; the conversion fails to compile if the
	// two queries drift apart.
	dto := s.locationSuggestionDTOFor(sqlcgen.ListLocationSuggestionsRow(row))
	return &AssetLocationSuggestionOutput{Body: &dto}, nil
}

// captureDeltaSeconds is the gap the review queue sorts by: how far the
// asset was shot from the nearest of its basis clips. An interpolated
// proposal has two (before and after), so the smaller gap counts; an
// undated clip is ignored, and nil means no dated pair at all. It is the
// same rule as ListLocationSuggestions' sort = 'delta'.
func captureDeltaSeconds(node, basis, basisAfter sql.NullInt64) *int64 {
	if !node.Valid {
		return nil
	}
	var best *int64
	for _, other := range []sql.NullInt64{basis, basisAfter} {
		if !other.Valid {
			continue
		}
		d := other.Int64 - node.Int64
		if d < 0 {
			d = -d
		}
		if best == nil || d < *best {
			best = &d
		}
	}
	return best
}

func toLocationSuggestionDTO(row sqlcgen.ListLocationSuggestionsRow) locationSuggestionDTO {
	dto := locationSuggestionDTO{
		ID: row.ID, NodeID: row.NodeID,
		Lat: row.Lat, Lon: row.Lon,
		BasisNodeID: row.BasisNodeID,
		State:       row.State, EvidenceJSON: row.EvidenceJson,
		Located:   row.NodeLocated,
		CreatedAt: row.CreatedAt,
		Node: locationSuggestionNodeDTO{
			ID: row.NodeID, FileName: row.FileName, FilePath: row.FilePath,
			ThumbState: row.ThumbState, ThumbUpdatedAt: thumbStamp(row.ThumbVersion, row.NodeUpdatedAt),
		},
		BasisNode: locationSuggestionNodeDTO{
			ID: row.BasisNodeID, FileName: row.BasisFileName, FilePath: row.BasisFilePath,
			ThumbState: row.BasisThumbState, ThumbUpdatedAt: thumbStamp(row.BasisThumbVersion, row.BasisUpdatedAt),
		},
	}
	dto.Mode = "nearest"
	if row.BasisAfterNodeID.Valid {
		dto.Mode = "interpolated"
		after := locationSuggestionNodeDTO{
			ID: row.BasisAfterNodeID.Int64, FileName: row.BasisAfterFileName.String, FilePath: row.BasisAfterFilePath.String,
			ThumbState: row.BasisAfterThumbState.String, ThumbUpdatedAt: thumbStamp(row.BasisAfterThumbVersion.String, row.BasisAfterUpdatedAt.Int64),
		}
		if row.BasisAfterCapturedAtUnix.Valid {
			v := row.BasisAfterCapturedAtUnix.Int64
			after.CapturedAtUnix = &v
		}
		if row.BasisAfterCaptureUtcOffsetMin.Valid {
			v := row.BasisAfterCaptureUtcOffsetMin.Int64
			after.CaptureUtcOffsetMin = &v
		}
		dto.BasisAfterNode = &after
	}
	if row.CapturedAtUnix.Valid {
		v := row.CapturedAtUnix.Int64
		dto.Node.CapturedAtUnix = &v
	}
	if row.CameraModel.Valid {
		v := row.CameraModel.String
		dto.Node.CameraModel = &v
	}
	if row.CaptureUtcOffsetMin.Valid {
		v := row.CaptureUtcOffsetMin.Int64
		dto.Node.CaptureUtcOffsetMin = &v
	}
	if row.BasisCapturedAtUnix.Valid {
		v := row.BasisCapturedAtUnix.Int64
		dto.BasisNode.CapturedAtUnix = &v
	}
	if row.BasisCaptureUtcOffsetMin.Valid {
		v := row.BasisCaptureUtcOffsetMin.Int64
		dto.BasisNode.CaptureUtcOffsetMin = &v
	}
	dto.CaptureDeltaSeconds = captureDeltaSeconds(row.CapturedAtUnix, row.BasisCapturedAtUnix, row.BasisAfterCapturedAtUnix)
	// The suggestion stores the coordinates; the city comes from the
	// offline geocoder, like every other location in the app.
	if p, ok := geo.Lookup(row.Lat, row.Lon); ok {
		dto.City = p.City
		dto.Country = p.Country
		dto.CountryCode = p.CountryCode
	}
	return dto
}

// ListLocationSuggestionsInput pages the review queue.
type ListLocationSuggestionsInput struct {
	// Limit caps the page size. 50 matches the SPA's page size.
	Limit int64 `query:"limit" default:"50" minimum:"1" maximum:"500"`
	// Offset is the page start. The queue is ordered, not keyset-paged:
	// it holds a handful of proposals a person works through.
	Offset int64 `query:"offset" default:"0" minimum:"0"`
	// State selects pending proposals, reviewed proposals, or both.
	State string `query:"state" default:"pending" enum:"pending,decided,all"`
	// Sort is "confidence" (default: newest first, by review time for
	// state=decided) or "delta" (smallest
	// capture-time gap to the basis first, undated last; for an
	// interpolated proposal the closer of its two basis clips). Pending
	// proposals stay ahead of decided ones either way.
	Sort string `query:"sort" default:"confidence" enum:"confidence,delta"`
}

// ListLocationSuggestionsOutput is one page of the review queue.
type ListLocationSuggestionsOutput struct {
	Body struct {
		Suggestions []locationSuggestionDTO `json:"suggestions"`
		Total       int64                   `json:"total"`
	}
}

// handleListLocationSuggestions returns a page and total for the selected state.
func (s *Server) handleListLocationSuggestions(ctx context.Context, in *ListLocationSuggestionsInput) (*ListLocationSuggestionsOutput, error) {
	var rows []sqlcgen.ListLocationSuggestionsRow
	var total int64
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		rows, err = q.ListLocationSuggestions(ctx, sqlcgen.ListLocationSuggestionsParams{
			Lim: in.Limit, Off: in.Offset, Sort: in.Sort, State: in.State,
		})
		if err != nil {
			return err
		}
		total, err = q.CountLocationSuggestions(ctx, in.State)
		return err
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("list location suggestions", err)
	}
	out := &ListLocationSuggestionsOutput{}
	out.Body.Suggestions = make([]locationSuggestionDTO, len(rows))
	for i, row := range rows {
		out.Body.Suggestions[i] = s.locationSuggestionDTOFor(row)
	}
	if err := fillSuggestionFrameSets(ctx, s.db.Reader, out.Body.Suggestions); err != nil {
		return nil, huma.Error500InternalServerError("load frame sets", err)
	}
	out.Body.Total = total
	return out, nil
}

// fillSuggestionFrameSets marks the proposals made for a frame set's first
// frame.
func fillSuggestionFrameSets(ctx context.Context, q *sqlcgen.Queries, dtos []locationSuggestionDTO) error {
	ids := make([]int64, len(dtos))
	for i, dto := range dtos {
		ids[i] = dto.NodeID
	}
	sets, err := loadFrameSets(ctx, q, ids)
	if err != nil {
		return err
	}
	for i := range dtos {
		set := sets[dtos[i].NodeID]
		if kind, _, ok := naming.FrameFile(dtos[i].Node.FileName); ok && len(set.frames) > 0 {
			dtos[i].FrameSet = &frameSetDTO{Kind: kind, FrameCount: 1 + len(set.frames), FoldedCount: set.folded}
		}
	}
	return nil
}

// LocationSuggestionIDInput addresses one proposal.
type LocationSuggestionIDInput struct {
	ID int64 `path:"id"`
}

// ConfirmLocationSuggestionInput confirms one proposal, optionally at a
// point the reviewer moved it to.
type ConfirmLocationSuggestionInput struct {
	ID   int64 `path:"id"`
	Body *struct {
		Lat float64 `json:"lat" minimum:"-90" maximum:"90"`
		Lon float64 `json:"lon" minimum:"-180" maximum:"180"`
	}
}

// handleConfirmLocationSuggestion accepts a proposal: the asset gets the
// proposed location, a person's name on it, and the worker is kicked so
// the lineage picks it up.
func (s *Server) handleConfirmLocationSuggestion(ctx context.Context, in *ConfirmLocationSuggestionInput) (*OKOutput, error) {
	var moved *[2]float64
	if in.Body != nil {
		if err := validCoordinate(in.Body.Lat, in.Body.Lon); err != nil {
			return nil, err
		}
		moved = &[2]float64{in.Body.Lat, in.Body.Lon}
	}
	userID, err := s.locationEditor(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.confirmLocationSuggestion(ctx, in.ID, userID, moved); err != nil {
		return nil, err
	}
	return okOutput(), nil
}

// confirmLocationSuggestion writes the location and marks the proposal
// confirmed, in one transaction. The confirmed asset's own file is stamped
// with the place afterwards, and the worker is kicked, so the lineage of the
// asset gets the location too.
//
// The stamp is one file, so it stays inside the request, exactly like a
// manual location does. A bulk confirm of a whole page is not one file:
// handleBulkLocationSuggestions decides in the request and hands the files
// to the worker instead.
func (s *Server) confirmLocationSuggestion(ctx context.Context, id, userID int64, moved *[2]float64) error {
	nodeID, err := s.decideLocationSuggestion(ctx, id, userID, moved)
	if err != nil {
		return err
	}
	// The confirmed asset's own file gets the place stamped into it, the
	// way a manual location does. Kicking the worker is not a substitute:
	// the geotag pass only re-nominates a node whose location row is
	// stale, and a location a person set is never stale, so the file
	// would keep the empty place it had.
	if s.autoInherit(ctx, nodeID) {
		detachedCtx := context.WithoutCancel(ctx)
		if err := s.db.InTx(detachedCtx, func(q *sqlcgen.Queries) error {
			return q.MarkLocationSuggestionStamped(detachedCtx, nodeID)
		}); err != nil {
			s.log.Warn("confirm location suggestion: mark stamped failed", "nodeID", nodeID, "err", err)
		}
	}
	s.geotag.Kick()
	return nil
}

// decideLocationSuggestion writes the location and marks the proposal
// confirmed, in one transaction, and returns the asset's node id. It does
// not touch the file: the caller decides when the file is stamped.
//
// moved, when set and different from the proposal, is the point written
// instead; the proposal is still CONFIRMED and its evidence records the
// adjustment.
func (s *Server) decideLocationSuggestion(ctx context.Context, id, userID int64, moved *[2]float64) (int64, error) {
	var suggestion sqlcgen.NodeLocationSuggestion
	adjusted := false
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.GetLocationSuggestion(ctx, id)
		if err != nil {
			return err
		}
		suggestion = row
		if err := checkSuggestionActive(ctx, q, row); err != nil {
			return err
		}
		// A proposal whose asset, basis, or after-basis is trashed or
		// archived is hidden from the queue and cannot be confirmed until
		// it is restored.
		if err := assertSuggestionNodesLive(ctx, q, row); err != nil {
			return err
		}
		// A proposal whose asset has been located since is stale: a scan
		// found GPS in the file, or a person set the place by hand.
		// Confirming it would silently replace that point, so the
		// decision is refused instead.
		if err := assertUnlocated(ctx, q, row.NodeID); err != nil {
			return err
		}
		if moved != nil && (moved[0] != row.Lat || moved[1] != row.Lon) {
			lat, lon := moved[0], moved[1]
			adjusted = true
			if err := q.MarkLocationSuggestionAdjusted(ctx, sqlcgen.MarkLocationSuggestionAdjustedParams{
				ID: id, AdjustedLat: lat, AdjustedLon: lon,
			}); err != nil {
				return err
			}
			// A moved pin is a point the person placed, not an estimate.
			err = geotag.SetUserLocationTx(ctx, q, row.NodeID, lat, lon, userID)
		} else {
			err = geotag.SetSuggestedLocationTx(ctx, q, row, userID)
		}
		if err != nil {
			return err
		}
		_, err = q.ConfirmLocationSuggestion(ctx, sqlcgen.ConfirmLocationSuggestionParams{
			ID: id, ReviewedByUserID: sql.NullInt64{Int64: userID, Valid: true},
		})
		return err
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, huma.Error404NotFound("suggestion not found")
		}
		var humaErr huma.StatusError
		if errors.As(err, &humaErr) {
			return 0, humaErr
		}
		return 0, huma.Error500InternalServerError("confirm location suggestion", err)
	}
	if adjusted {
		suggestion.Lat, suggestion.Lon = moved[0], moved[1]
	}
	if err := s.writeLocationSuggestionAudit(ctx, audit.EventLocationSuggestionConfirmed, suggestion); err != nil {
		return 0, err
	}
	return suggestion.NodeID, nil
}

// checkSuggestionActive verifies a proposal is still open for a decision.
// Proposals expired because the asset has since been located return the
// already-located conflict rather than blaming the capture clock.
func checkSuggestionActive(ctx context.Context, q *sqlcgen.Queries, row sqlcgen.NodeLocationSuggestion) error {
	if row.State != "NEEDS_REVIEW" {
		return huma.Error409Conflict("suggestion was already reviewed")
	}
	current, err := q.LocationSuggestionOffsetsCurrent(ctx, row.ID)
	if err != nil {
		return err
	}
	if !current {
		return huma.Error409Conflict("capture clock changed since the location was suggested")
	}
	if row.ExpiredAt.Valid {
		if err := assertUnlocated(ctx, q, row.NodeID); err != nil {
			return err
		}
		return huma.Error409Conflict("the suggestion expired and is no longer open for review")
	}
	return nil
}

// assertSuggestionNodesLive refuses to confirm a proposal whose asset, basis,
// or after-basis is TRASHED or ARCHIVED. MISSING stays confirmable, matching
// the queue filter.
func assertSuggestionNodesLive(ctx context.Context, q *sqlcgen.Queries, row sqlcgen.NodeLocationSuggestion) error {
	ids := []int64{row.NodeID, row.BasisNodeID}
	if row.BasisAfterNodeID.Valid {
		ids = append(ids, row.BasisAfterNodeID.Int64)
	}
	for _, nodeID := range ids {
		node, err := q.GetMediaNodeByID(ctx, nodeID)
		if err != nil {
			return err
		}
		if node.LifecycleState == "TRASHED" || node.LifecycleState == "ARCHIVED" {
			return huma.Error409Conflict("the asset or its basis is trashed or archived")
		}
	}
	return nil
}

// assertUnlocated refuses a proposal whose asset carries a location already.
// A location a person set outranks a suggestion, and a point copied from a
// parent (lineage) locates the asset just as well: replacing either with the
// proposal would lose the better point.
func assertUnlocated(ctx context.Context, q *sqlcgen.Queries, nodeID int64) error {
	_, err := q.GetNodeLocation(ctx, nodeID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	default:
		return huma.Error409Conflict("the asset already has a location")
	}
}

// handleRejectLocationSuggestion turns a proposal down. The rejected
// (asset, point) is remembered: the worker never proposes it again.
func (s *Server) handleRejectLocationSuggestion(ctx context.Context, in *LocationSuggestionIDInput) (*OKOutput, error) {
	userID, err := s.locationEditor(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.rejectLocationSuggestion(ctx, in.ID, userID); err != nil {
		return nil, err
	}
	return okOutput(), nil
}

// rejectLocationSuggestion marks a proposal rejected, in one transaction.
func (s *Server) rejectLocationSuggestion(ctx context.Context, id, userID int64) error {
	var suggestion sqlcgen.NodeLocationSuggestion
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.GetLocationSuggestion(ctx, id)
		if err != nil {
			return err
		}
		suggestion = row
		if err := checkSuggestionActive(ctx, q, row); err != nil {
			return err
		}
		_, err = q.RejectLocationSuggestion(ctx, sqlcgen.RejectLocationSuggestionParams{
			ID: id, ReviewedByUserID: sql.NullInt64{Int64: userID, Valid: true},
		})
		return err
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return huma.Error404NotFound("suggestion not found")
		}
		var humaErr huma.StatusError
		if errors.As(err, &humaErr) {
			return humaErr
		}
		return huma.Error500InternalServerError("reject location suggestion", err)
	}
	return s.writeLocationSuggestionAudit(ctx, audit.EventLocationSuggestionRejected, suggestion)
}

// BulkLocationSuggestionsInput decides several proposals at once.
type BulkLocationSuggestionsInput struct {
	Body struct {
		// IDs are the proposals to decide.
		IDs []int64 `json:"ids" minItems:"1" maxItems:"500"`
		// Action is "confirm" or "reject".
		Action string `json:"action" enum:"confirm,reject"`
	}
}

// BulkLocationSuggestionsOutput reports what the decisions did.
type BulkLocationSuggestionsOutput struct {
	Body struct {
		OK        bool `json:"ok"`
		Confirmed int  `json:"confirmed"`
		Rejected  int  `json:"rejected"`
		Failed    int  `json:"failed"`
	}
}

// handleBulkLocationSuggestions confirms or rejects several proposals.
// Each one is its own transaction: one that fails (already reviewed, or an
// asset that has been located since) does not undo the others.
//
// The confirmed assets' files are stamped after the request, by the
// geotag worker: a page of proposals is a page of files, and stamping them
// one by one inside the request would outlast the server's write timeout,
// so the browser would see a network error over decisions that were already
// applied. The decisions themselves stay in the request -- they are writes
// to the database, and they are quick.
func (s *Server) handleBulkLocationSuggestions(ctx context.Context, in *BulkLocationSuggestionsInput) (*BulkLocationSuggestionsOutput, error) {
	userID, err := s.locationEditor(ctx)
	if err != nil {
		return nil, err
	}
	out := &BulkLocationSuggestionsOutput{}
	var confirmed []int64
	for _, id := range in.Body.IDs {
		var err error
		switch in.Body.Action {
		case "confirm":
			var nodeID int64
			nodeID, err = s.decideLocationSuggestion(ctx, id, userID, nil)
			if err == nil {
				out.Body.Confirmed++
				confirmed = append(confirmed, nodeID)
			}
		case "reject":
			err = s.rejectLocationSuggestion(ctx, id, userID)
			if err == nil {
				out.Body.Rejected++
			}
		}
		if err != nil {
			out.Body.Failed++
		}
	}
	if len(confirmed) > 0 {
		// The worker stamps the files in its own budget, on a later pass.
		s.geotag.QueueInherit(confirmed)
		// The kick lets the lineage of the confirmed assets pick the
		// location up without waiting for the interval.
		s.geotag.Kick()
	}
	out.Body.OK = out.Body.Failed == 0
	return out, nil
}

// writeLocationSuggestionAudit records the decision. The asset the
// suggestion was for is the resource, so the audit log reads like the
// other location actions.
func (s *Server) writeLocationSuggestionAudit(ctx context.Context, event string, suggestion sqlcgen.NodeLocationSuggestion) error {
	if s.audit != nil {
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), event, "asset",
			strconv.FormatInt(suggestion.NodeID, 10), map[string]any{
				"suggestionId": suggestion.ID,
				"lat":          suggestion.Lat,
				"lon":          suggestion.Lon,
				"basisNodeId":  suggestion.BasisNodeID,
			}); err != nil {
			return huma.Error500InternalServerError("write audit", err)
		}
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return nil
}

// locationSuggestionHintDTO is the pending suggestion of an asset with no
// location, as get_asset and the detail route show it. Place is "city,
// country" like a confirmed place, but it is an inference from files shot
// nearby in time that nobody has confirmed.
type locationSuggestionHintDTO struct {
	ID    int64   `json:"id"`
	Lat   float64 `json:"lat"`
	Lon   float64 `json:"lon"`
	Place string  `json:"place"`
}

// pendingLocationSuggestion returns the asset's pending suggestion, nil when
// it has a location or no pending, unexpired proposal.
func pendingLocationSuggestion(ctx context.Context, q *sqlcgen.Queries, nodeID int64) (*locationSuggestionHintDTO, error) {
	row, err := q.GetPendingLocationSuggestionForNode(ctx, nodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if row.NodeLocated {
		return nil, nil
	}
	return &locationSuggestionHintDTO{
		ID: row.ID, Lat: row.Lat, Lon: row.Lon, Place: suggestedPlaceName(row.Lat, row.Lon),
	}, nil
}
