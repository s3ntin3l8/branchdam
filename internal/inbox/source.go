package inbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// Edits and finals are filed the same way whatever they come from: an inbox
// item, or a render already in exports (move.go). filing is one such file, and
// provenance what happens to its source.

type filing struct {
	// item names the file: its path, file name, size and mtime. For an inbox
	// item it is the row, otherwise its ID is the node the file is.
	item sqlcgen.InboxItem
	info fs.FileInfo
	// hash is the full hash of the file as it arrived.
	hash      string
	stageName string
	from      provenance
}

// placedFile is one file filed in the archive.
type placedFile struct {
	nodeID int64
	path   string
	// hash is the full hash of the filed bytes.
	hash string
	info fs.FileInfo
}

type provenance interface {
	// release runs first in the commit transaction.
	release(ctx context.Context, q *sqlcgen.Queries) error
	// setOrigin records where the file of item, now node nodeID, came from.
	setOrigin(ctx context.Context, q *sqlcgen.Queries, item sqlcgen.InboxItem, nodeID int64) error
	// record marks the sources filed, in the commit transaction.
	record(ctx context.Context, q *sqlcgen.Queries, video placedFile, manifest *placedFile, reason string) error
	// finish runs after the commit. An error leaves the sources in place.
	finish(ctx context.Context, video placedFile, manifest *placedFile) error
}

// inboxSource is a file, and maybe its manifest, waiting in the inbox. It is
// removed once it is filed.
type inboxSource struct {
	p        *Poller
	box      storage.Location
	item     sqlcgen.InboxItem
	info     fs.FileInfo
	hash     string
	manifest *renderManifest
}

func (p *Poller) inboxFiling(box storage.Location, item sqlcgen.InboxItem, info fs.FileInfo, hash string) filing {
	return filing{
		item: item, info: info, hash: hash, stageName: fmt.Sprintf(".inbox-%d.part", item.ID),
		from: &inboxSource{p: p, box: box, item: item, info: info, hash: hash},
	}
}

// withManifest adds the inbox manifest that is filed with the film.
func (in filing) withManifest(m renderManifest) filing {
	if s, ok := in.from.(*inboxSource); ok && m.info != nil {
		s.manifest = &m
	}
	return in
}

func (s *inboxSource) release(context.Context, *sqlcgen.Queries) error { return nil }

func (s *inboxSource) setOrigin(ctx context.Context, q *sqlcgen.Queries, item sqlcgen.InboxItem, nodeID int64) error {
	return q.SetInboxNodeOrigin(ctx, sqlcgen.SetInboxNodeOriginParams{NodeID: nodeID, AgentID: item.AgentID})
}

func (s *inboxSource) record(ctx context.Context, q *sqlcgen.Queries, video placedFile, manifest *placedFile,
	reason string,
) error {
	file := func(item sqlcgen.InboxItem, hash string, nodeID int64) error {
		rows, err := q.FileInboxItem(ctx, sqlcgen.FileInboxItemParams{
			ID: item.ID, FromState: item.State, SizeBytes: item.SizeBytes, MtimeNs: item.MtimeNs,
			Reason:      sql.NullString{String: reason, Valid: true},
			FullHash:    sql.NullString{String: hash, Valid: true},
			FiledNodeID: sql.NullInt64{Int64: nodeID, Valid: true},
		})
		if err == nil && rows == 0 {
			err = ErrItemChanged
		}
		return err
	}
	// The hash of the file as it arrived: lineage tags change the filed one.
	if err := file(s.item, s.hash, video.nodeID); err != nil {
		return err
	}
	if manifest != nil && s.manifest != nil {
		return file(s.manifest.item, manifest.hash, manifest.nodeID)
	}
	return nil
}

func (s *inboxSource) finish(ctx context.Context, video placedFile, manifest *placedFile) error {
	err := s.remove(ctx, s.item, s.info, video)
	if manifest != nil && s.manifest != nil {
		err = errors.Join(err, s.remove(ctx, s.manifest.item, s.manifest.info, *manifest))
	}
	return err
}

// remove takes a filed file out of the inbox, or records that it is still
// there.
func (s *inboxSource) remove(ctx context.Context, item sqlcgen.InboxItem, info fs.FileInfo, filed placedFile) error {
	err := errors.New("the inbox file changed after it was filed")
	if s.p.inInbox(s.box, item.Path) && unchanged(item.Path, info) {
		if err = s.p.fault("remove"); err == nil {
			err = s.p.removeFiled(s.box, item, info, filed.path, filed.info)
		}
	}
	if err == nil {
		return nil
	}
	s.p.log.Warn("inbox: remove filed file", "item", item.ID, "err", err)
	return s.p.removeFailed(context.WithoutCancel(ctx), item.ID)
}

// manifestNameFor names the manifest of video filed as filed, in the form it
// arrived in: <video>.dam.json or <stem>.dam.json.
func manifestNameFor(filed, video, manifest string) string {
	if strings.EqualFold(manifest[:len(manifest)-len(manifestSuffix)], video) {
		return filed + manifestSuffix
	}
	return strings.TrimSuffix(filed, filepath.Ext(filed)) + manifestSuffix
}
