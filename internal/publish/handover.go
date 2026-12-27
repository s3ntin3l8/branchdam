package publish

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/immich"
)

// Immich ties albums and favourites to its own asset id, so before the copy of
// a replaced file is removed they are copied to the edit that takes its place
// (docs/curation.md 4.5). The copy stays until Immich confirmed that, except
// without an Immich API or with a version that cannot copy.

// AssetAPI is what a hand-over calls (immich.Client).
type AssetAPI interface {
	FindAssetByPath(ctx context.Context, originalPath string, includeTrashed bool) (string, bool, error)
	AssetStacked(ctx context.Context, id string) (bool, error)
	CopyAsset(ctx context.Context, sourceID, targetID string, stack bool) error
}

// Immich is the running Immich connection.
type Immich struct {
	API AssetAPI
	// Path maps the path of a published copy to the path Immich sees.
	Path func(string) (string, bool)
}

// WithImmich lets the worker carry albums over to an edit. fn is read on
// every hand-over; configured reports whether an Immich API is set up, and
// API is nil while it cannot be used.
func WithImmich(fn func() (im Immich, configured bool)) Option {
	return func(w *Worker) { w.immich = fn }
}

const (
	noteHandedOver  = "albums and favourite were copied to the edit"
	noteNoAPI       = "albums and favourite were not carried over: no Immich API is configured"
	noteNoCopyRoute = "albums and favourite were not carried over: this Immich version cannot copy them"

	failurePrefix = "copy albums to the edit: "

	pollBase = 5 * time.Second
	pollMax  = 5 * time.Minute
	// After this many polls a wait is shown as a problem, about half an hour in.
	pollPatience = 10
)

// replacement says what takes the place of a file that is left out.
type replacement struct {
	// by are the published files that show instead, ordered by id.
	by []int64
	// after is the still a motion video is removed after, or 0.
	after int64
}

// replacements finds, among the decisions of one group, the files left out
// because another one takes their place. files is in the order of members.
func replacements(members []Member, files []Decision) map[int64]replacement {
	out := map[int64]replacement{}
	index := make(map[int64]int, len(members))
	for i, m := range members {
		index[m.ID] = i
	}
	for i, m := range members {
		reason := files[i].Reason
		if files[i].Published || (reason != ReasonReplacedByEdit && reason != ReasonOlderVersion) {
			continue
		}
		if m.MotionOf != 0 {
			j, ok := index[m.MotionOf]
			if !ok {
				continue
			}
			still := m.MotionOf
			// A RAW still stands for its camera JPEG.
			if members[j].Raw {
				for _, other := range members {
					if other.Original && !other.Raw && other.MotionOf == 0 {
						still = other.ID
						break
					}
				}
			}
			out[m.ID] = replacement{after: still}
			continue
		}
		var by []int64
		for k, other := range members {
			if !files[k].Published || other.MotionOf != 0 {
				continue
			}
			sameEdit := other.EditOf == m.EditOf && other.EditName == m.EditName
			if (reason == ReasonOlderVersion && sameEdit) || (reason == ReasonReplacedByEdit && !other.Original) {
				by = append(by, other.ID)
			}
		}
		slices.Sort(by)
		// An original stays replaced while its edit is hidden for review,
		// with nothing in by. An older version without a successor does not.
		if len(by) > 0 || reason == ReasonReplacedByEdit {
			out[m.ID] = replacement{by: by}
		}
	}
	return out
}

// handOver removes the copy of a replaced file, once what replaces it is
// published and has its albums. Until then the copy stays and the pass is
// repeated with backoff.
func (w *Worker) handOver(ctx context.Context, nodeID int64, rep replacement) error {
	row, err := w.db.Reader.GetPublishedCopyBySource(ctx, nodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get published copy: %w", err)
	}
	node, err := w.db.Reader.GetMediaNodeByID(ctx, nodeID)
	if err != nil {
		return fmt.Errorf("get node %d: %w", nodeID, err)
	}
	info, err := lstatFile(row.Path)
	if err != nil {
		return w.fail(ctx, row, err)
	}
	// Nothing of ours is at the path, or a removal that was already allowed
	// is being finished. Any other state may hide a file Immich has albums for.
	if info == nil || foreign(row) || row.State == StateRemoving {
		return w.unpublish(ctx, row, node)
	}
	if row.HandoverNote != "" && row.NextRetryUnix > clock.Unix() {
		return nil
	}
	if rep.after != 0 {
		still, err := w.db.Reader.GetPublishedCopyBySource(ctx, rep.after)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("get published copy: %w", err)
		}
		if err == nil && still.State != StateRemoved {
			return w.waitHandover(ctx, row, "waiting for the photo of this video to be replaced")
		}
		return w.unpublish(ctx, row, node)
	}

	// The edit is hidden for review. A file that already waits for it stays;
	// otherwise there is nothing to copy to.
	if len(rep.by) == 0 {
		if waiting(row) {
			return w.waitHandover(ctx, row, "waiting for the edit to be published")
		}
		return w.unpublish(ctx, row, node)
	}

	targets := make([]sqlcgen.PublishedCopy, 0, len(rep.by))
	for _, id := range rep.by {
		target, err := w.db.Reader.GetPublishedCopyBySource(ctx, id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("get published copy: %w", err)
		}
		if err != nil || target.State != StatePublished {
			return w.waitHandover(ctx, row, "waiting for the edit to be published")
		}
		targets = append(targets, target)
	}

	var im Immich
	configured := false
	if w.immich != nil {
		im, configured = w.immich()
	}
	if !configured {
		return w.removeReplaced(ctx, row, node, noteNoAPI)
	}
	if im.API == nil {
		return w.failHandover(ctx, row, errors.New("the Immich sync is not running; check the Immich settings"))
	}
	find := func(local string, includeTrashed bool) (string, bool, error) {
		path, ok := im.Path(local)
		if !ok {
			return "", false, fmt.Errorf("%s is not under immich.exportPath", local)
		}
		return im.API.FindAssetByPath(ctx, path, includeTrashed)
	}

	// Only the removal is left.
	done := strings.Fields(row.HandoverDone)
	if !slices.ContainsFunc(targets, func(t sqlcgen.PublishedCopy) bool {
		return !slices.Contains(done, strconv.FormatInt(t.SourceNodeID, 10))
	}) {
		return w.removeReplaced(ctx, row, node, noteHandedOver)
	}

	// A file trashed in Immich still has its albums.
	source, ok, err := find(row.Path, true)
	if err != nil {
		return w.failHandover(ctx, row, err)
	}
	if !ok {
		return w.waitHandover(ctx, row, "Immich does not list the replaced file")
	}
	for i, target := range targets {
		key := strconv.FormatInt(target.SourceNodeID, 10)
		done = strings.Fields(row.HandoverDone)
		if slices.Contains(done, key) {
			continue
		}
		id, ok, err := find(target.Path, false)
		if err != nil {
			return w.failHandover(ctx, row, err)
		}
		if !ok {
			// The scan after publishing may have failed.
			if row.RetryCount > 0 && w.scanner != nil {
				if err := w.scanner.TriggerScan(ctx); err != nil {
					w.log.Warn("publish: trigger immich scan", "err", err)
				}
			}
			return w.waitHandover(ctx, row, "waiting for Immich to list the edit")
		}
		// Read before every attempt: copying a stack twice deletes it. Only
		// one edit takes the stack over.
		stack := false
		if i == 0 {
			stacked, err := im.API.AssetStacked(ctx, id)
			if err != nil {
				return w.failHandover(ctx, row, err)
			}
			stack = !stacked
		}
		err = im.API.CopyAsset(ctx, source, id, stack)
		if errors.Is(err, immich.ErrCopyUnsupported) {
			return w.removeReplaced(ctx, row, node, noteNoCopyRoute)
		}
		if err != nil {
			return w.failHandover(ctx, row, err)
		}
		if err := w.setHandover(ctx, &row, noteHandedOver, strings.Join(append(done, key), " "), "", 0, 0); err != nil {
			return err
		}
		if err := w.interrupted("copied"); err != nil {
			return err
		}
	}
	return w.removeReplaced(ctx, row, node, noteHandedOver)
}

// removeReplaced records how the hand-over ended and removes the copy.
func (w *Worker) removeReplaced(ctx context.Context, row sqlcgen.PublishedCopy, node sqlcgen.MediaNode, note string) error {
	// A removal that failed before keeps its backoff.
	retries := int64(0)
	if row.HandoverNote == note {
		retries = row.RetryCount
	}
	if err := w.setHandover(ctx, &row, note, row.HandoverDone, "", retries, 0); err != nil {
		return err
	}
	return w.unpublish(ctx, row, node)
}

func (w *Worker) setHandover(ctx context.Context, row *sqlcgen.PublishedCopy, note, done, msg string, retries, next int64) error {
	if err := w.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetPublishedCopyHandover(ctx, sqlcgen.SetPublishedCopyHandoverParams{
			ID: row.ID, HandoverNote: note, HandoverDone: done, Error: msg,
			RetryCount: retries, NextRetryUnix: next,
		})
	}); err != nil {
		return fmt.Errorf("record hand-over of %s: %w", row.Path, err)
	}
	row.HandoverNote, row.HandoverDone, row.Error, row.RetryCount, row.NextRetryUnix = note, done, msg, retries, next
	return nil
}

// waiting reports whether a hand-over has started and not ended.
func waiting(row sqlcgen.PublishedCopy) bool {
	switch row.HandoverNote {
	case "", noteHandedOver, noteNoAPI, noteNoCopyRoute:
		return false
	}
	return true
}

// waitHandover polls again later. A long wait is also shown as a problem.
func (w *Worker) waitHandover(ctx context.Context, row sqlcgen.PublishedCopy, why string) error {
	retries := row.RetryCount + 1
	delay := pollMax
	if retries < pollPatience {
		delay = min(pollBase<<(retries-1), pollMax)
	}
	msg := ""
	if retries >= pollPatience {
		msg = why
	}
	if w.handoverDelay != nil {
		delay = w.handoverDelay(retries)
	}
	return w.setHandover(ctx, &row, why, row.HandoverDone, msg, retries, clock.Now().Add(delay).Unix())
}

// failHandover shows why the albums could not be copied and retries later.
// Both files stay visible.
func (w *Worker) failHandover(ctx context.Context, row sqlcgen.PublishedCopy, cause error) error {
	// A stopping server has not failed.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	msg := failurePrefix + cause.Error()
	var httpErr *immich.ErrImmichHTTP
	if errors.As(cause, &httpErr) && httpErr.Status == http.StatusForbidden {
		msg = failurePrefix + "the Immich API key needs the asset.read and asset.copy permissions: " + cause.Error()
	}
	w.log.Warn("publish: hand-over failed, keeping both files", "path", row.Path, "err", cause)
	// Polling does not count against the backoff of failures.
	retries := int64(1)
	if strings.HasPrefix(row.HandoverNote, failurePrefix) {
		retries = row.RetryCount + 1
	}
	next := nextRetry(retries)
	if w.handoverDelay != nil {
		next = clock.Now().Add(w.handoverDelay(retries)).Unix()
	}
	return w.setHandover(ctx, &row, msg, row.HandoverDone, msg, retries, next)
}
