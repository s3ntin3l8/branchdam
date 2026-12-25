package graph

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// filenameStemCandidateCap bounds ListLiveNodesByFilenameStem's result set --
// defense in depth on top of (not instead of) versionSuffixRe's own bound
// (internal/pipeline/commit.go), which narrows but does not close the
// over-collapse bug class: an unpadded 1-2 digit hyphen-numbering scheme
// can still produce a large same-stem batch (see versionSuffixRe's doc
// comment). High enough to never fire on any legitimate shoot (even a
// large one), low enough that hitting it is worth a WARN log rather than
// scoring an unbounded candidate set every scan.
const FilenameStemCandidateCap = 500
const filenameStemCandidateCap = FilenameStemCandidateCap

// documentIDCandidateCap bounds ListLiveNodesByDocumentID's result set.
//
// A document_id names one original document, so a legitimate group of
// live nodes sharing one is small -- the xmpOriginalDocumentID resolver
// scores each of them as a candidate parent at confidence 0.95. The cap
// bounds what a pathological group (a file with a forged or colliding
// document_id) can cost. Hitting it means candidate parents were
// dropped, so it is worth a WARN rather than a silent truncation.
const DocumentIDCandidateCap = 500
const documentIDCandidateCap = DocumentIDCandidateCap

// fileNameCandidateCap bounds ListLiveNodesByFileName's result set.
//
// A file name is NOT unique: the same name appears in many directories
// and phone cameras reuse names, so a legitimate group can be large.
// The consumer (the project-sidecar resolver's filename fallback) only
// uses a match when it is EXACTLY one node and skips an ambiguous one
// otherwise, so a cap greater than one cannot turn an ambiguous match
// into a wrong one -- truncating a group of N to a cap of M (M > 1)
// still leaves "more than one", which is still skipped.
const FileNameCandidateCap = 500
const fileNameCandidateCap = FileNameCandidateCap

// querier is the subset of sqlcgen.Querier lookup.go needs -- narrowed so
// this package doesn't need the full generated interface just to read two
// query results.
type querier interface {
	ListLiveNodesByDocumentID(ctx context.Context, arg sqlcgen.ListLiveNodesByDocumentIDParams) ([]sqlcgen.MediaNode, error)
	ListLiveNodesByFilenameStem(ctx context.Context, arg sqlcgen.ListLiveNodesByFilenameStemParams) ([]sqlcgen.MediaNode, error)
	ListTier3Candidates(ctx context.Context, arg sqlcgen.ListTier3CandidatesParams) ([]sqlcgen.MediaNode, error)
	GetLiveNodeByPath(ctx context.Context, filePath string) (sqlcgen.MediaNode, error)
	ListLiveNodesByPreviousPath(ctx context.Context, arg sqlcgen.ListLiveNodesByPreviousPathParams) ([]sqlcgen.MediaNode, error)
	ListLiveNodesByFileName(ctx context.Context, arg sqlcgen.ListLiveNodesByFileNameParams) ([]sqlcgen.MediaNode, error)
	GetNodeMetadataValue(ctx context.Context, arg sqlcgen.GetNodeMetadataValueParams) (string, error)
	ListEditorTagsByNodes(ctx context.Context, nodeIds string) ([]sqlcgen.ListEditorTagsByNodesRow, error)
	GetStorageLocationByID(ctx context.Context, id int64) (sqlcgen.StorageLocation, error)
	ListEdgesByTarget(ctx context.Context, targetNodeID int64) ([]sqlcgen.MediaEdge, error)
	GetMediaNodeByID(ctx context.Context, id int64) (sqlcgen.MediaNode, error)
	IsImmichCopy(ctx context.Context, nodeID int64) (int64, error)
}

// dbLookup implements Lookup against a real *sqlcgen.Queries (i.e.
// *db.DB.Reader).
type dbLookup struct {
	q querier
}

// NewLookup wraps reader (a *db.DB's Reader field) as a Lookup.
func NewLookup(reader querier) Lookup {
	return &dbLookup{q: reader}
}

func (l *dbLookup) ByOriginalDocumentID(ctx context.Context, documentID string) ([]Node, error) {
	rows, err := l.q.ListLiveNodesByDocumentID(ctx, sqlcgen.ListLiveNodesByDocumentIDParams{
		DocumentID: sql.NullString{String: documentID, Valid: documentID != ""},
		Limit:      documentIDCandidateCap,
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == documentIDCandidateCap {
		// Exactly at the cap: it may have truncated a larger result set, or
		// there may genuinely be exactly this many live matches -- the
		// distinction isn't knowable from a LIMIT'd query, so this logs
		// conservatively rather than silently under-resolving either way.
		slog.Warn("graph live-node lookup hit the candidate cap",
			"lookup", "original_document_id",
			"document_id", documentID,
			"cap", documentIDCandidateCap,
		)
	}
	return l.withEditorTags(ctx, toNodes(rows)), nil
}

func (l *dbLookup) ByFilenameStem(ctx context.Context, stem string) ([]Node, error) {
	rows, err := l.q.ListLiveNodesByFilenameStem(ctx, sqlcgen.ListLiveNodesByFilenameStemParams{
		FilenameStem: sql.NullString{String: stem, Valid: stem != ""},
		Limit:        filenameStemCandidateCap,
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == filenameStemCandidateCap {
		// Exactly at the cap: it may have truncated a larger result set, or
		// the stem may genuinely have exactly this many live matches -- the
		// distinction isn't knowable from a LIMIT'd query, so this logs
		// conservatively rather than silently under-resolving either way.
		slog.Warn("graph: filename_stem candidate lookup hit its cap, results may be truncated",
			"stem", stem, "cap", filenameStemCandidateCap)
	}
	return l.withEditorTags(ctx, toNodes(rows)), nil
}

// withEditorTags fills Software and CreatorTool of the still nodes, so a
// resolver can tell a camera original from an editor's export whichever side
// of the pair is the candidate.
func (l *dbLookup) withEditorTags(ctx context.Context, nodes []Node) []Node {
	var stills []*Node
	for i := range nodes {
		if mediatype.IsImage(nodes[i].FileExt) {
			stills = append(stills, &nodes[i])
		}
	}
	loadEditorTags(ctx, l.q, stills...)
	return nodes
}

func (l *dbLookup) BySpatialTemporal(ctx context.Context, cameraSerial, cameraModel string, capturedAt time.Time, window time.Duration, excludeID int64) ([]Node, error) {
	if (cameraSerial == "" && cameraModel == "") || capturedAt.IsZero() {
		return nil, nil
	}
	if window < 0 {
		window = -window
	}
	minUnix := capturedAt.Add(-window).Unix()
	maxUnix := capturedAt.Add(window).Unix()

	rows, err := l.q.ListTier3Candidates(ctx, sqlcgen.ListTier3CandidatesParams{
		Serial:    sql.NullString{String: cameraSerial, Valid: cameraSerial != ""},
		Model:     sql.NullString{String: cameraModel, Valid: cameraModel != ""},
		FromUnix:  sql.NullInt64{Int64: minUnix, Valid: true},
		ToUnix:    sql.NullInt64{Int64: maxUnix, Valid: true},
		ExcludeID: excludeID,
	})
	if err != nil {
		return nil, err
	}
	nodes := toNodes(rows)
	if cameraModel != "" {
		// The editor-export path compares the editors named in the files'
		// own tags; read them for the still candidates only.
		var stills []*Node
		for i := range nodes {
			if mediatype.IsImage(nodes[i].FileExt) {
				stills = append(stills, &nodes[i])
			}
		}
		loadEditorTags(ctx, l.q, stills...)
	}
	return nodes, nil
}

func (l *dbLookup) ByPath(ctx context.Context, filePath string) (*Node, error) {
	if filePath == "" {
		return nil, nil
	}
	row, err := l.q.GetLiveNodeByPath(ctx, filePath)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	n := ToNode(row)
	l.populatePHashSource(ctx, &n)
	return &n, nil
}

// previousPathCandidateCap bounds ListLiveNodesByPreviousPath's result set.
const previousPathCandidateCap = 500

func (l *dbLookup) ByPreviousPath(ctx context.Context, filePath string) ([]Node, error) {
	if filePath == "" {
		return nil, nil
	}
	rows, err := l.q.ListLiveNodesByPreviousPath(ctx, sqlcgen.ListLiveNodesByPreviousPathParams{
		FilePath: filePath,
		Limit:    previousPathCandidateCap,
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == previousPathCandidateCap {
		slog.Warn("graph live-node lookup hit the candidate cap",
			"lookup", "previous_path",
			"file_path", filePath,
			"cap", previousPathCandidateCap,
		)
	}
	return toNodes(rows), nil
}

func (l *dbLookup) ByFileName(ctx context.Context, fileName string) ([]Node, error) {
	if fileName == "" {
		return nil, nil
	}
	rows, err := l.q.ListLiveNodesByFileName(ctx, sqlcgen.ListLiveNodesByFileNameParams{
		FileName: fileName,
		Limit:    fileNameCandidateCap,
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == fileNameCandidateCap {
		// Exactly at the cap: it may have truncated a larger result set, or
		// there may genuinely be exactly this many live matches -- the
		// distinction isn't knowable from a LIMIT'd query, so this logs
		// conservatively. Either way the result is NOT exactly one row, so
		// the caller still treats the reference as ambiguous and skips it:
		// a truncated group cannot become a wrong single match.
		slog.Warn("graph live-node lookup hit the candidate cap",
			"lookup", "file_name",
			"file_name", fileName,
			"cap", fileNameCandidateCap,
		)
	}
	return toNodes(rows), nil
}

func (l *dbLookup) IsPublishedCopy(ctx context.Context, nodeID int64) (bool, error) {
	v, err := l.q.IsImmichCopy(ctx, nodeID)
	return v != 0, err
}

func (l *dbLookup) DerivedParents(ctx context.Context, childID int64) ([]Node, error) {
	edges, err := l.q.ListEdgesByTarget(ctx, childID)
	if err != nil {
		return nil, err
	}
	var out []Node
	for _, e := range edges {
		// This resolver's own frame edges are never anchors: feeding them
		// back would widen the walk on every resolution.
		if e.RelationshipType != "DERIVED_FROM" || e.ReviewState == "REJECTED" || e.Resolver == panoramaFramesResolver {
			continue
		}
		row, err := l.q.GetMediaNodeByID(ctx, e.SourceNodeID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		if row.LifecycleState == "ARCHIVED" || row.LifecycleState == "TRASHED" {
			continue
		}
		out = append(out, ToNode(row))
	}
	return out, nil
}

func (l *dbLookup) GetStorageLocationByID(ctx context.Context, id int64) (sqlcgen.StorageLocation, error) {
	return l.q.GetStorageLocationByID(ctx, id)
}

// ToNode converts a database sqlcgen.MediaNode row into a graph.Node value.
func ToNode(r sqlcgen.MediaNode) Node {
	n := Node{
		ID:                r.ID,
		StorageLocationID: r.StorageLocationID,
		FilePath:          r.FilePath,
		FileName:          r.FileName,
		FileExt:           r.FileExt,
	}
	if r.OriginalDocumentID.Valid {
		n.OriginalDocumentID = r.OriginalDocumentID.String
	}
	if r.DocumentID.Valid {
		n.DocumentID = r.DocumentID.String
	}
	if r.CameraModel.Valid {
		n.CameraModel = r.CameraModel.String
	}
	if r.FilenameStem.Valid {
		n.FilenameStem = r.FilenameStem.String
	}
	if r.CapturedAtCorrectedUnix.Valid {
		t := time.Unix(r.CapturedAtCorrectedUnix.Int64, 0).UTC()
		n.CapturedAt = &t
	}
	if r.Phash.Valid {
		ph := r.Phash.Int64
		n.PHash = &ph
	}
	if r.CameraSerial.Valid {
		n.CameraSerial = r.CameraSerial.String
	}
	if r.LensModel.Valid {
		n.LensModel = r.LensModel.String
	}
	return n
}

// editorTagReader is the one query loadEditorTags needs.
type editorTagReader interface {
	ListEditorTagsByNodes(ctx context.Context, nodeIds string) ([]sqlcgen.ListEditorTagsByNodesRow, error)
}

// loadEditorTags fills Software and CreatorTool of the given nodes from
// node_metadata with one batched read, however many nodes there are. A node
// with a missing row, or a failed read, keeps the field empty, which the
// editor-export path treats as "no editor named". Fields already set are kept.
func loadEditorTags(ctx context.Context, q editorTagReader, nodes ...*Node) {
	byID := make(map[int64]*Node, len(nodes))
	ids := make([]int64, 0, len(nodes))
	for _, n := range nodes {
		if n.Software != "" && n.CreatorTool != "" {
			continue
		}
		if _, dup := byID[n.ID]; dup {
			continue
		}
		byID[n.ID] = n
		ids = append(ids, n.ID)
	}
	if len(ids) == 0 {
		return
	}
	payload, err := json.Marshal(ids)
	if err != nil {
		return
	}
	rows, err := q.ListEditorTagsByNodes(ctx, string(payload))
	if err != nil {
		return
	}
	for _, r := range rows {
		n := byID[r.NodeID]
		if n == nil {
			continue
		}
		switch r.Key {
		case "EXIF:Software":
			if n.Software == "" {
				n.Software = r.Value
			}
		case "XMP:CreatorTool":
			if n.CreatorTool == "" {
				n.CreatorTool = r.Value
			}
		}
	}
}

func (l *dbLookup) populatePHashSource(ctx context.Context, n *Node) {
	if n.PHash == nil || n.PHashSource != "" {
		return
	}
	if src, err := l.q.GetNodeMetadataValue(ctx, sqlcgen.GetNodeMetadataValueParams{
		NodeID: n.ID,
		Source: "internal",
		Key:    "internal:phash_source",
	}); err == nil {
		n.PHashSource = src
	}
}

func toNodes(rows []sqlcgen.MediaNode) []Node {
	out := make([]Node, len(rows))
	for i, r := range rows {
		out[i] = ToNode(r)
	}
	return out
}
