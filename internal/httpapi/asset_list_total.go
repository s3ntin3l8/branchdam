package httpapi

import (
	"context"
	"crypto/sha256"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const (
	// listTotalTTL bounds how long a total is kept. Freshness does not rest
	// on it: any commit drops a cached total (db.DataVersion).
	listTotalTTL = 30 * time.Second
	// listTotalMax bounds the number of filter sets kept.
	listTotalMax = 256
	// parallelCounts bounds the totals counted beside their page query, and
	// so the extra reader connections the list takes. It stays below the
	// reader pool's minimum of four.
	parallelCounts = 2
)

// listTotals is the asset list's short-lived cache of totals and the slots
// for counting them in parallel. The zero value is ready.
type listTotals struct {
	mu      sync.Mutex
	entries map[[sha256.Size]byte]listTotal
	running int
}

type listTotal struct {
	version db.DataVersion
	expires time.Time
	total   int64
}

// listTotalKey covers every field of the filters, including any added later,
// except the maps that only annotate the page.
func listTotalKey(f assetFilters) [sha256.Size]byte {
	f.transcriptSources, f.ocrSources = nil, nil
	return sha256.Sum256(fmt.Appendf(nil, "%#v", f))
}

func (c *listTotals) get(key [sha256.Size]byte, version db.DataVersion) (int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || e.version != version || !clock.Real().Before(e.expires) {
		return 0, false
	}
	return e.total, true
}

func (c *listTotals) put(key [sha256.Size]byte, version db.DataVersion, total int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[key]; !ok && len(c.entries) >= listTotalMax {
		clear(c.entries)
	}
	if c.entries == nil {
		c.entries = map[[sha256.Size]byte]listTotal{}
	}
	c.entries[key] = listTotal{version: version, expires: clock.Real().Add(listTotalTTL), total: total}
}

func (c *listTotals) acquire() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running >= parallelCounts {
		return false
	}
	c.running++
	return true
}

func (c *listTotals) release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.running--
}

// listPageAndTotal is one page of the list and the total for its filters.
// The total comes from the cache, or is counted beside the page query while a
// slot is free and after it otherwise. A failed count falls back to the
// number of rows on the page.
func (s *Server) listPageAndTotal(ctx context.Context, f assetFilters, limit, offset int64) ([]sqlcgen.MediaNode, map[int64]pageColumns, int64, error) {
	// Read before counting: a commit during the count leaves the entry
	// stored under a version that no longer matches.
	version, versionErr := s.db.DataVersion(ctx)
	if versionErr != nil {
		s.log.Warn("asset list: total not cached", "err", versionErr)
	}
	key := listTotalKey(f)

	count := func(ctx context.Context) (int64, error) {
		if s.countFault != nil {
			if err := s.countFault(); err != nil {
				return 0, err
			}
		}
		total, err := s.countAssets(ctx, f)
		if err == nil && versionErr == nil {
			s.totals.put(key, version, total)
		}
		return total, err
	}

	var total int64
	var countErr error
	cached := false
	if versionErr == nil {
		total, cached = s.totals.get(key, version)
	}

	countCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	// No query outlives the request, whichever way it ends.
	defer func() {
		cancel()
		wg.Wait()
	}()
	parallel := !cached && s.totals.acquire()
	if parallel {
		wg.Go(func() {
			defer s.totals.release()
			total, countErr = count(countCtx)
		})
	}

	rows, columns, err := s.listAssetPage(ctx, f, limit, offset)
	if err != nil {
		return nil, nil, 0, err
	}
	switch {
	case parallel:
		wg.Wait()
	case !cached:
		total, countErr = count(ctx)
	}
	if countErr != nil {
		total = int64(len(rows))
	}
	return rows, columns, total, nil
}

// unfiltered reports whether f lets through every live node, companions
// aside: what the list shows before any filter is set. A field added to
// assetFilters counts as a filter until it is listed here.
func (f assetFilters) unfiltered() bool {
	f.stack, f.includeCompanions = false, false
	f.sortKey, f.groupBy, f.tzOffsetSec = "", "", 0
	// Only read together with nameQuery, and set even for a blank q.
	f.ftsQuery.String, f.ftsQuery.Valid = "", false
	return reflect.DeepEqual(f, assetFilters{})
}
