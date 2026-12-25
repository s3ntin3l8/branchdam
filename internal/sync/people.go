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

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/immich"
	"github.com/s3ntin3l8/branchdam/internal/tags"
)

// SetPeopleEvents connects edge-change notifications and UI refreshes before Start.
func (sv *Supervisor) SetPeopleEvents(events <-chan struct{}, notify func()) {
	sv.peopleEvents, sv.peopleNotify = events, notify
}

// PeopleStatus describes the Immich people import. It is held in memory only,
// so a restart forgets it. Times are unix seconds, 0 when there is none.
type PeopleStatus struct {
	Configured     bool
	Running        bool // importing, or a triggered pass is waiting to start
	LastStartedAt  int64
	LastFinishedAt int64
	LastError      string // empty when the last finished import worked
	Imported       int    // people with at least one asset tagged
	Unmatched      int    // Immich assets with no matching live file
}

// PeopleSyncStatus reports the current or last Immich people import.
func (sv *Supervisor) PeopleSyncStatus() PeopleStatus {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	status := sv.peopleStatus
	status.Configured = sv.immichClient != nil
	status.Running = status.Running || sv.peopleQueued
	return status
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
	sv.peopleQueued = true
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
	if client == nil {
		sv.peopleQueued = false
	}
	sv.mu.Unlock()
	if client == nil {
		return
	}
	sv.runPeopleImport(ctx, importCtx, client, params) //nolint:contextcheck // the import stops with the current worker, so a Reload cancels it
}

// runPeopleImport runs one import, records its outcome for PeopleStatus and
// nudges open views. A cancelled import (Reload or shutdown) keeps the
// previous outcome.
func (sv *Supervisor) runPeopleImport(ctx, importCtx context.Context, client peopleClient, params immichParams) {
	sv.mu.Lock()
	sv.peopleQueued = false
	sv.peopleStatus.Running = true
	sv.peopleStatus.LastStartedAt = clock.Now().Unix()
	sv.mu.Unlock()

	result, err := sv.importPeople(importCtx, client, params.exportPath, params.libraryPathPrefix)
	cancelled := err != nil && (importCtx.Err() != nil || errors.Is(err, context.Canceled))

	sv.mu.Lock()
	sv.peopleStatus.Running = false
	if !cancelled {
		sv.peopleStatus.LastFinishedAt = clock.Now().Unix()
		sv.peopleStatus.Imported, sv.peopleStatus.Unmatched = result.imported, result.unmatched
		sv.peopleStatus.LastError = ""
		if err != nil {
			sv.peopleStatus.LastError = err.Error()
		}
	}
	sv.mu.Unlock()

	if err != nil && ctx.Err() == nil {
		sv.log.Warn("sync: import Immich people", "err", err)
	}
	if sv.peopleNotify != nil {
		sv.peopleNotify()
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

type personMatch struct{ original, path, name, personID string }

type peopleImport struct{ imported, unmatched int }

// importPeople stages the complete network snapshot before replacing a batch in one transaction.
// A failed page leaves the previous snapshot intact. Human rows and tombstones win.
func (sv *Supervisor) importPeople(ctx context.Context, client peopleClient, export, prefix string) (peopleImport, error) {
	people, err := client.ListPeople(ctx)
	if err != nil {
		return peopleImport{}, err
	}
	matches := make([]personMatch, 0)
	// Keyed by Immich path: one asset counts once, however many people are in it.
	unmatched := make(map[string]struct{})
	for _, person := range people {
		person.Name = strings.TrimSpace(person.Name)
		if person.IsHidden || strings.TrimSpace(person.Name) == "" || utf8.RuneCountInString(person.Name) > 128 {
			continue
		}
		for page := 1; ; page++ {
			assets, err := client.ListAssetsForPerson(ctx, person.ID, page)
			if err != nil {
				return peopleImport{}, err
			}
			for _, asset := range assets.Items {
				path, ok := mapPeoplePath(asset.OriginalPath, prefix, export)
				if !ok {
					unmatched[asset.OriginalPath] = struct{}{}
					continue
				}
				matches = append(matches, personMatch{asset.OriginalPath, path, person.Name, person.ID})
			}
			if assets.NextPage == "" {
				break
			}
			next, err := strconv.Atoi(assets.NextPage)
			if err != nil || next != page+1 {
				return peopleImport{}, fmt.Errorf("immich: invalid next page %q", assets.NextPage)
			}
		}
	}

	// Stage path lookups and include old nodes so removals apply even to an empty snapshot.
	nodeIDs, err := sv.database.Reader.ListImmichPeopleNodes(ctx)
	if err != nil {
		return peopleImport{}, err
	}
	byNode := make(map[int64][]personMatch)
	for _, match := range matches {
		node, err := sv.database.Reader.GetLiveNodeByPath(ctx, match.path)
		if errors.Is(err, sql.ErrNoRows) {
			unmatched[match.original] = struct{}{}
			continue
		}
		if err != nil {
			return peopleImport{}, err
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
		return peopleImport{}, context.Canceled
	}
	imported := make(map[string]struct{})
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
						unmatched[match.original] = struct{}{}
						continue
					}
					if err != nil {
						return err
					}
					if node.ID != id {
						unmatched[match.original] = struct{}{}
						continue
					}
					if err := q.InsertNodePerson(ctx, sqlcgen.InsertNodePersonParams{Source: "immich", NodeID: id, PersonName: match.name, ImmichPersonID: sql.NullString{String: match.personID, Valid: true}}); err != nil {
						return err
					}
					// A name someone removed from the file was not written.
					hidden, err := q.IsNodePersonHidden(ctx, sqlcgen.IsNodePersonHiddenParams{NodeID: id, PersonName: match.name})
					if err != nil {
						return err
					}
					if !hidden {
						imported[match.personID] = struct{}{}
					}
				}
			}
			return nil
		})
		if err != nil {
			return peopleImport{}, err
		}
	}
	if err := sv.refreshPeopleLineage(ctx); err != nil {
		return peopleImport{}, err
	}
	sv.log.Debug("sync: Immich people paths unmatched", "count", len(unmatched))
	return peopleImport{len(imported), len(unmatched)}, nil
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
