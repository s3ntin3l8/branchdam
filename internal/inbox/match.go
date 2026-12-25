package inbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// original is an archive file an export can be an edit of.
type original = sqlcgen.GetEditOriginalRow

// Candidate is one possible original of a held file, as stored in
// inbox_items.candidates_json.
type Candidate struct {
	NodeID   int64  `json:"nodeId"`
	FileName string `json:"fileName"`
	FilePath string `json:"filePath"`
}

// How a candidate was found; recorded as the edge's evidence.
const (
	matchXMP    = "xmp_document_id"
	matchStem   = "stem_capture_time_camera"
	matchManual = "chosen_by_person"
)

// maxListedCandidates bounds candidates_json.
const maxListedCandidates = 20

func isMedia(ext string) bool {
	return mediatype.IsImage(ext) || mediatype.IsRaw(ext) || mediatype.IsVideo(ext)
}

// sameClass keeps a video export to video originals and a still to stills.
func sameClass(exportExt, originalExt string) bool {
	return isMedia(originalExt) && mediatype.IsVideo(exportExt) == mediatype.IsVideo(originalExt)
}

func stemOf(name string) string {
	return strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name)))
}

// stemMatches reports whether export is named after original: the same stem,
// or the original's full stem followed by a separator and a free suffix.
func stemMatches(export, original string) bool {
	rest, ok := strings.CutPrefix(stemOf(export), stemOf(original))
	if !ok {
		return false
	}
	if rest == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

// hasManifest reports whether a video in the inbox has a render manifest
// beside it: that one is a finished film, not an edit.
func hasManifest(path string) bool {
	for _, m := range []string{path + ".dam.json", strings.TrimSuffix(path, filepath.Ext(path)) + ".dam.json"} {
		if _, err := os.Lstat(m); !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

// documentIDs are the XMP ids by which the export names what it came from.
func documentIDs(exif *probe.ExifResult) []string {
	ids := []string{exif.DerivedFromID, exif.OriginalDocumentID}
	for _, key := range []string{"XMP:DerivedFromDocumentID", "XMP:DerivedFromOriginalDocumentID"} {
		ids = append(ids, exif.Raw[key])
	}
	ids = slices.DeleteFunc(ids, func(s string) bool { return s == "" })
	slices.Sort(ids)
	return slices.Compact(ids)
}

// toOriginal turns a matched file into the original it stands for: an edit
// filed before stands for its own original, and a camera JPEG for its RAW.
// ok is false when that original is no longer a live archive file.
func (p *Poller) toOriginal(ctx context.Context, id int64) (original, bool, error) {
	v, err := p.db.Reader.GetEditVersion(ctx, id)
	switch {
	case err == nil:
		id = v.OriginalNodeID
	case !errors.Is(err, sql.ErrNoRows):
		return original{}, false, err
	}
	raw, err := p.db.Reader.GetCameraPairSource(ctx, id)
	switch {
	case err == nil:
		if o, err := p.db.Reader.GetEditOriginal(ctx, raw); err == nil {
			return o, true, nil
		}
	case !errors.Is(err, sql.ErrNoRows):
		return original{}, false, err
	}
	o, err := p.db.Reader.GetEditOriginal(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return original{}, false, nil
	}
	return o, err == nil, err
}

func (p *Poller) originals(ctx context.Context, ids []int64, exportExt string) ([]original, error) {
	var out []original
	seen := map[int64]bool{}
	for _, id := range ids {
		o, ok, err := p.toOriginal(ctx, id)
		if err != nil {
			return nil, err
		}
		if ok && !seen[o.ID] && sameClass(exportExt, o.FileExt) {
			seen[o.ID] = true
			out = append(out, o)
		}
	}
	return out, nil
}

// findOriginals returns the possible originals of the inbox file at path, how
// they were found, and the reason to hold it when there is none.
func (p *Poller) findOriginals(ctx context.Context, box storage.Location, name, path string, info fs.FileInfo, hash string) ([]original, string, string, error) {
	ext := filepath.Ext(name)
	exifCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	exif, err := p.deps.Prober.Exif(exifCtx, path)
	cancel()
	if err != nil {
		p.log.Debug("inbox: metadata unreadable", "err", err)
		return nil, "", ReasonMissingCapture, ctx.Err()
	}
	if ids := documentIDs(exif); len(ids) > 0 {
		encoded, err := json.Marshal(ids)
		if err != nil {
			return nil, "", "", err
		}
		rows, err := p.db.Reader.ListEditOriginalsByDocumentIDs(ctx, sqlcgen.ListEditOriginalsByDocumentIDsParams{
			Ids: string(encoded), MaxRows: p.candidateCap,
		})
		if err != nil {
			return nil, "", "", err
		}
		if int64(len(rows)) >= p.candidateCap {
			return nil, "", ReasonSeveralMatches, nil
		}
		matched := make([]int64, 0, len(rows))
		for _, r := range rows {
			matched = append(matched, r.ID)
		}
		found, err := p.originals(ctx, matched, ext)
		if err != nil || len(found) > 0 {
			return found, matchXMP, "", err
		}
	}

	// Capture time and camera are read exactly as a scan reads them, so they
	// compare with what the archive recorded.
	probed, err := pipeline.ProcessFile(ctx, p.deps, box,
		indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()},
		pipeline.WithPrecomputedFullHash(hash))
	if err != nil {
		return nil, "", "", err
	}
	if probed.CapturedAt == nil || probed.CapturedAt.IsZero() || probed.CameraModel == "" {
		return nil, "", ReasonMissingCapture, nil
	}
	rows, err := p.db.Reader.ListEditOriginalsByCapture(ctx, sqlcgen.ListEditOriginalsByCaptureParams{
		CapturedAtUnix: sql.NullInt64{Int64: probed.CapturedAt.Unix(), Valid: true},
		CameraModel:    probed.CameraModel,
		MaxRows:        p.candidateCap,
	})
	if err != nil {
		return nil, "", "", err
	}
	// A full page may have cut off a second match, so none is certain.
	if int64(len(rows)) >= p.candidateCap {
		return nil, "", ReasonSeveralMatches, nil
	}
	var matched []int64
	for _, r := range rows {
		if stemMatches(name, r.FileName) {
			matched = append(matched, r.ID)
		}
	}
	found, err := p.originals(ctx, matched, ext)
	return found, matchStem, ReasonNoMatch, err
}

func candidatesJSON(found []original) (string, error) {
	list := make([]Candidate, 0, len(found))
	for _, o := range found[:min(len(found), maxListedCandidates)] {
		list = append(list, Candidate{NodeID: o.ID, FileName: o.FileName, FilePath: o.FilePath})
	}
	b, err := json.Marshal(list)
	return string(b), err
}
