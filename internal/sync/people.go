package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/immich"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

// SetPeopleEvents connects edge-change notifications and UI refreshes before Start.
func (sv *Supervisor) SetPeopleEvents(events <-chan struct{}, notify func()) {
	sv.peopleEvents, sv.peopleNotify = events, notify
}

// TriggerPeopleSync queues a pass on the joined supervisor worker.
func (sv *Supervisor) TriggerPeopleSync() bool {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	if sv.rootCtx == nil || sv.rootCtx.Err() != nil || sv.closing || sv.immichClient == nil {
		return false
	}
	select {
	case sv.peopleKick <- struct{}{}:
	default:
	}
	return true
}

func (sv *Supervisor) peopleLoop(ctx context.Context) {
	defer sv.peopleWG.Done()
	timer := time.NewTicker(6 * time.Hour)
	defer timer.Stop()
	// Coalesce scan/edge events. Lineage nomination writes only differences.
	debounce := time.NewTicker(time.Second)
	defer debounce.Stop()
	dirty := true
	// The first pass also backfills embedded tags for every node: files
	// indexed before the tag projection existed carry keywords but no rows.
	backfilled := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-sv.peopleEvents:
			dirty = true
		case <-debounce.C:
			if dirty {
				dirty = false
				if err := sv.refreshPeopleLineage(ctx); err != nil && ctx.Err() == nil {
					sv.log.Warn("sync: people lineage", "err", err)
				}
				if err := sv.refreshTagLineage(ctx, !backfilled); err != nil {
					if ctx.Err() == nil {
						sv.log.Warn("sync: tag lineage", "err", err)
					}
				} else {
					backfilled = true
				}
			}
		case <-timer.C:
			sv.importPeopleTick(ctx)
		case <-sv.peopleKick:
			sv.importPeopleTick(ctx)
		}
	}
}

func (sv *Supervisor) importPeopleTick(ctx context.Context) {
	sv.mu.Lock()
	client, params, importCtx := sv.immichClient, sv.running, sv.workerCtx
	sv.mu.Unlock()
	if client == nil {
		return
	}
	if _, err := sv.importPeople(importCtx, client, params.exportPath, params.libraryPathPrefix); err != nil && ctx.Err() == nil { //nolint:contextcheck // the import stops with the current worker, so a Reload cancels it
		sv.log.Warn("sync: import Immich people", "err", err)
	}
}

// mapPeoplePath accepts only descendants of the configured mount, never guessed basenames.
func mapPeoplePath(original, prefix, export string) (string, bool) {
	if export == "" {
		export = "/storage/exports/immich"
	}
	if prefix == "" {
		prefix = export
	}
	if !filepath.IsAbs(original) || !filepath.IsAbs(prefix) || !filepath.IsAbs(export) {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(prefix), filepath.Clean(original))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.Join(export, rel), true
}

type peopleClient interface {
	ListPeople(context.Context) ([]immich.Person, error)
	ListAssetsForPerson(context.Context, string, int) (immich.AssetPage, error)
}

type personMatch struct{ path, name, personID string }

// importPeople stages the complete network snapshot before replacing a batch in one transaction.
// A failed page leaves the previous snapshot intact. Human rows and tombstones win.
func (sv *Supervisor) importPeople(ctx context.Context, client peopleClient, export, prefix string) (int, error) {
	people, err := client.ListPeople(ctx)
	if err != nil {
		return 0, err
	}
	matches := make([]personMatch, 0)
	unmatched := 0
	for _, person := range people {
		person.Name = strings.TrimSpace(person.Name)
		if person.IsHidden || strings.TrimSpace(person.Name) == "" || utf8.RuneCountInString(person.Name) > 128 {
			continue
		}
		for page := 1; ; page++ {
			assets, err := client.ListAssetsForPerson(ctx, person.ID, page)
			if err != nil {
				return 0, err
			}
			for _, asset := range assets.Items {
				path, ok := mapPeoplePath(asset.OriginalPath, prefix, export)
				if !ok {
					unmatched++
					continue
				}
				matches = append(matches, personMatch{path, person.Name, person.ID})
			}
			if assets.NextPage == "" {
				break
			}
			next, err := strconv.Atoi(assets.NextPage)
			if err != nil || next != page+1 {
				return 0, fmt.Errorf("immich: invalid next page %q", assets.NextPage)
			}
		}
	}

	// Stage path lookups and include old nodes so removals apply even to an empty snapshot.
	nodeIDs, err := sv.database.Reader.ListImmichPeopleNodes(ctx)
	if err != nil {
		return 0, err
	}
	byNode := make(map[int64][]personMatch)
	for _, match := range matches {
		node, err := sv.database.Reader.GetLiveNodeByPath(ctx, match.path)
		if errors.Is(err, sql.ErrNoRows) {
			unmatched++
			continue
		}
		if err != nil {
			return 0, err
		}
		byNode[node.ID] = append(byNode[node.ID], match)
		nodeIDs = append(nodeIDs, node.ID)
	}
	slices.Sort(nodeIDs)
	nodeIDs = slices.Compact(nodeIDs)
	// Refuse a snapshot fetched under settings that changed while the network was in flight.
	sv.mu.Lock()
	stale := sv.rootCtx != nil && (sv.rootCtx.Err() != nil || sv.closing || sv.immichClient != client || sv.running.exportPath != export || sv.running.libraryPathPrefix != prefix)
	sv.mu.Unlock()
	if stale {
		return 0, context.Canceled
	}
	const batchSize = 200
	for start := 0; start < len(nodeIDs); start += batchSize {
		batch := nodeIDs[start:min(start+batchSize, len(nodeIDs))]
		err = sv.database.InTx(ctx, func(q *sqlcgen.Queries) error {
			for _, id := range batch {
				if err := q.DeleteImmichNodePeople(ctx, id); err != nil {
					return err
				}
				for _, match := range byNode[id] {
					// Recheck on the writer: a move during staging must not tag the wrong node.
					node, err := q.GetLiveNodeByPath(ctx, match.path)
					if errors.Is(err, sql.ErrNoRows) {
						unmatched++
						continue
					}
					if err != nil {
						return err
					}
					if node.ID != id {
						unmatched++
						continue
					}
					if err := q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{Source: "immich", NodeID: id, PersonName: match.name, ImmichPersonID: sql.NullString{String: match.personID, Valid: true}}); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	if err := sv.refreshPeopleLineage(ctx); err != nil {
		return 0, err
	}
	sv.log.Debug("sync: Immich people paths unmatched", "count", unmatched)
	if sv.peopleNotify != nil {
		sv.peopleNotify()
	}
	return unmatched, nil
}

func refreshPeopleLineageTx(ctx context.Context, q *sqlcgen.Queries) (bool, error) {
	removed, err := q.DeleteStalePeopleLineage(ctx)
	if err != nil {
		return false, err
	}
	added, err := q.InsertPeopleLineage(ctx)
	if err != nil {
		return false, err
	}
	// A face-recognised name that lost to an Immich or lineage row on the
	// same node (or that Immich now dropped) is re-projected here, so the
	// node is never left without the name until the next face change.
	facesChanged, err := faces.RefreshPeopleTx(ctx, q)
	return removed+added > 0 || facesChanged, err
}

func (sv *Supervisor) refreshPeopleLineage(ctx context.Context) error {
	var changed bool
	err := sv.database.InTx(ctx, func(q *sqlcgen.Queries) (err error) { changed, err = refreshPeopleLineageTx(ctx, q); return err })
	if err == nil && changed && sv.peopleNotify != nil {
		sv.peopleNotify()
	}
	return err
}

// refreshTagLineageTx re-derives every lineage tag (internal/tags): tags
// follow active, accepted edges down from master to proxies and exports.
func refreshTagLineageTx(ctx context.Context, q *sqlcgen.Queries) (bool, error) {
	return tags.RefreshLineageTx(ctx, q)
}

// refreshTagLineage runs refreshTagLineageTx. withEmbedded first re-derives
// the embedded (file keyword) tags of every node that carries keywords, the
// one-time backfill after start, one writer transaction per batch so the
// single writer is never held for the whole library.
func (sv *Supervisor) refreshTagLineage(ctx context.Context, withEmbedded bool) error {
	var changed bool
	if withEmbedded {
		ids, err := sv.database.Reader.ListEmbeddedTagCandidates(ctx)
		if err != nil {
			return err
		}
		const batchSize = 200
		for start := 0; start < len(ids); start += batchSize {
			batch := ids[start:min(start+batchSize, len(ids))]
			var c bool
			if err := sv.database.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
				c, err = tags.RefreshEmbeddedTx(ctx, q, batch)
				return err
			}); err != nil {
				return err
			}
			changed = changed || c
		}
	}
	err := sv.database.InTx(ctx, func(q *sqlcgen.Queries) (err error) {
		var c bool
		c, err = refreshTagLineageTx(ctx, q)
		changed = changed || c
		return err
	})
	if err == nil && changed && sv.peopleNotify != nil {
		sv.peopleNotify()
	}
	return err
}
