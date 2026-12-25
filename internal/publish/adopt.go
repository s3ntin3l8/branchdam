package publish

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"syscall"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const msgUnverified = "this export does not hold the bytes of its original; it is left as it is"

var errNoExport = errors.New("publish: no export file")

// Adoption is one automatic export to take over as a published copy.
type Adoption struct {
	SourceNodeID, CopyNodeID int64
	Path                     string
	method, state, msg       string
	file                     fileID
}

// AdoptionReader is what FindAdoptions reads through.
type AdoptionReader interface {
	ListAdoptableExports(ctx context.Context) ([]sqlcgen.ListAdoptableExportsRow, error)
}

// Adopter reads automatic exports off disk. It writes nothing.
type Adopter struct {
	Guard *storage.Guard
	Log   *slog.Logger
	// seen keeps what an earlier Find read, so a second one, under the
	// caller's lock, only reads exports that appeared in between.
	seen map[int64]Adoption
}

// Find returns one Adoption per source. A file that is not there, or is not
// in a writable export location, is left unmanaged. A file that is not
// verifiably the original's bytes is adopted as a conflict, which nothing
// ever removes or overwrites.
//
// Any failure to read the disk is an error, and so is finding none of the
// exports: activation happens once, so an unmounted share must not leave
// them all unmanaged.
func (a *Adopter) Find(ctx context.Context, q AdoptionReader) ([]Adoption, error) {
	rows, err := q.ListAdoptableExports(ctx)
	if err != nil {
		return nil, fmt.Errorf("list adoptable exports: %w", err)
	}
	if a.seen == nil {
		a.seen = map[int64]Adoption{}
	}
	log := a.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	w := &Worker{guard: a.Guard}
	var out []Adoption
	missing := 0
	// taken is the index in out of each source's adoption.
	taken := map[int64]int{}
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ad, ok := a.seen[r.CopyNodeID]
		if !ok || ad.SourceNodeID != r.SourceNodeID {
			ad, err = w.inspectExport(r)
			var pathErr *fs.PathError
			var errno syscall.Errno
			switch {
			case errors.Is(err, errNoExport):
				missing++
				log.Warn("publish: export stays unmanaged", "copyNodeID", r.CopyNodeID, "err", err)
				continue
			case errors.As(err, &pathErr) || errors.As(err, &errno):
				return nil, fmt.Errorf("read export of node %d: %w", r.SourceNodeID, err)
			case err != nil:
				// The path is not one publishing may write.
				log.Warn("publish: export stays unmanaged", "copyNodeID", r.CopyNodeID, "err", err)
				continue
			}
			a.seen[r.CopyNodeID] = ad
		}
		i, have := taken[r.SourceNodeID]
		switch {
		case !have:
			taken[r.SourceNodeID] = len(out)
			out = append(out, ad)
		case out[i].state == StateConflict && ad.state != StateConflict:
			out[i] = ad
		default:
			log.Warn("publish: a second export of one file stays unmanaged", "nodeID", r.SourceNodeID, "copyNodeID", r.CopyNodeID)
		}
	}
	if missing > 0 && missing == len(rows) {
		return nil, fmt.Errorf("publish: none of the %d exports is on disk; is the exports folder mounted?", missing)
	}
	return out, nil
}

func (w *Worker) inspectExport(r sqlcgen.ListAdoptableExportsRow) (Adoption, error) {
	ad := Adoption{
		SourceNodeID: r.SourceNodeID, CopyNodeID: r.CopyNodeID, Path: r.CopyPath,
		method: methodCopy, state: StatePublished,
	}
	if err := w.checkExportPath(r.CopyPath); err != nil {
		return ad, err
	}
	info, err := lstatFile(r.CopyPath)
	if err != nil {
		return ad, err
	}
	if info == nil || !info.Mode().IsRegular() || r.CopyPath == r.SourcePath {
		return ad, fmt.Errorf("%w at %s", errNoExport, r.CopyPath)
	}
	src, err := lstatFile(r.SourcePath)
	if err != nil {
		return ad, err
	}
	ad.file = fileID{size: info.Size(), mtime: info.ModTime().Unix()}
	linked := src != nil && os.SameFile(info, src)
	if linked {
		ad.method = methodLink
		// The stored hash is of these bytes while the file is unchanged.
		if r.SourceFullHash != "" && src.Size() == r.SourceSize && src.ModTime().Unix() == r.SourceMtime {
			ad.file.hash = r.SourceFullHash
			return ad, nil
		}
	}
	hash, err := w.fullHash(r.CopyPath)
	if err != nil {
		return ad, err
	}
	ad.file.hash = hash
	known := []string{r.SourceFullHash, r.SourceIngestHash, r.ExportedFullHash, r.ExportedIngestHash}
	if linked || slices.Contains(known, hash) {
		return ad, nil
	}
	if src != nil {
		now, err := w.fullHash(r.SourcePath)
		if err != nil {
			return ad, err
		}
		if now == hash {
			return ad, nil
		}
	}
	// An empty hash marks a file publishing did not write, see foreign.
	ad.state, ad.msg, ad.file = StateConflict, msgUnverified, fileID{}
	return ad, nil
}

func nullID(id int64) sql.NullInt64 { return sql.NullInt64{Int64: id, Valid: true} }

// AdoptTx records the adoptions. Sources that have a copy already keep it.
func AdoptTx(ctx context.Context, q *sqlcgen.Queries, adoptions []Adoption) error {
	for _, a := range adoptions {
		if _, err := q.InsertAdoptedCopy(ctx, sqlcgen.InsertAdoptedCopyParams{
			SourceNodeID: a.SourceNodeID, CopyNodeID: nullID(a.CopyNodeID), Path: a.Path,
			Method: a.method, SourceHash: a.file.hash, SizeBytes: a.file.size, MtimeUnix: a.file.mtime,
			State: a.state, Error: a.msg,
		}); err != nil {
			return fmt.Errorf("adopt %s: %w", a.Path, err)
		}
	}
	return nil
}
