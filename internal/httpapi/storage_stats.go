package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
)

// --- /api/v1/storage-health/locations/{id}/stats ---

const thumbSizeCacheTTL = 10 * time.Minute

type thumbSizeCache struct {
	mu         sync.Mutex
	hasValue   bool
	bytes      int64
	measuredAt time.Time
}

type storageLocationStatsInput struct {
	ID int64 `path:"id"`
}

type storageLocationKindStatsDTO struct {
	Kind  string `json:"kind"`
	Count int64  `json:"count"`
	Bytes int64  `json:"bytes"`
}

type storageLocationLifecycleStatsDTO struct {
	Count int64 `json:"count"`
	Bytes int64 `json:"bytes"`
}

type storageLocationLargestFileDTO struct {
	NodeID   int64  `json:"nodeId"`
	FileName string `json:"fileName"`
	Bytes    int64  `json:"bytes"`
}

type storageServerDataStatsDTO struct {
	DatabaseBytes    int64 `json:"databaseBytes"`
	ThumbnailBytes   int64 `json:"thumbnailBytes"`
	ThumbnailBytesAt int64 `json:"thumbnailBytesAt"`
}

type storageLocationStatsDTO struct {
	Kinds        []storageLocationKindStatsDTO    `json:"kinds"`
	Missing      storageLocationLifecycleStatsDTO `json:"missing"`
	Trashed      storageLocationLifecycleStatsDTO `json:"trashed"`
	LargestFiles []storageLocationLargestFileDTO  `json:"largestFiles"`
	ServerData   storageServerDataStatsDTO        `json:"serverData"`
}

type storageLocationStatsOutput struct {
	Body storageLocationStatsDTO
}

func (s *Server) handleStorageLocationStats(ctx context.Context, in *storageLocationStatsInput) (*storageLocationStatsOutput, error) {
	var extRows []sqlcgen.ListLiveExtStatsByLocationRow
	var lifecycleStats sqlcgen.GetLifecycleSizeStatsByLocationRow
	var largestRows []sqlcgen.ListLargestLiveNodesByLocationRow

	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.GetStorageLocationByID(ctx, in.ID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return huma.Error404NotFound("storage location not found")
			}
			return huma.Error500InternalServerError("get storage location", err)
		}
		var err error
		extRows, err = q.ListLiveExtStatsByLocation(ctx, in.ID)
		if err != nil {
			return huma.Error500InternalServerError("list extension stats", err)
		}
		lifecycleStats, err = q.GetLifecycleSizeStatsByLocation(ctx, in.ID)
		if err != nil {
			return huma.Error500InternalServerError("get lifecycle size stats", err)
		}
		largestRows, err = q.ListLargestLiveNodesByLocation(ctx, in.ID)
		if err != nil {
			return huma.Error500InternalServerError("list largest live nodes", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	byKind := make(map[string]storageLocationKindStatsDTO, len(mediatype.KindOrder))
	for _, row := range extRows {
		k := mediatype.Kind(row.FileExt)
		cur := byKind[k]
		cur.Kind = k
		cur.Count += row.NodeCount
		cur.Bytes += row.TotalBytes
		byKind[k] = cur
	}
	kinds := make([]storageLocationKindStatsDTO, 0, len(byKind))
	for _, k := range mediatype.KindOrder {
		if entry, ok := byKind[k]; ok && entry.Count > 0 {
			kinds = append(kinds, entry)
		}
	}

	largestFiles := make([]storageLocationLargestFileDTO, len(largestRows))
	for i, r := range largestRows {
		largestFiles[i] = storageLocationLargestFileDTO{
			NodeID:   r.ID,
			FileName: r.FileName,
			Bytes:    r.SizeBytes,
		}
	}

	thumbBytes, thumbAt := s.measureThumbnailBytes()

	return &storageLocationStatsOutput{
		Body: storageLocationStatsDTO{
			Kinds: kinds,
			Missing: storageLocationLifecycleStatsDTO{
				Count: lifecycleStats.MissingCount,
				Bytes: lifecycleStats.MissingBytes,
			},
			Trashed: storageLocationLifecycleStatsDTO{
				Count: lifecycleStats.TrashedCount,
				Bytes: lifecycleStats.TrashedBytes,
			},
			LargestFiles: largestFiles,
			ServerData: storageServerDataStatsDTO{
				DatabaseBytes:    s.measureDatabaseBytes(),
				ThumbnailBytes:   thumbBytes,
				ThumbnailBytesAt: thumbAt.Unix(),
			},
		},
	}, nil
}

func (s *Server) measureDatabaseBytes() int64 {
	cfg := s.cfg()
	if cfg == nil || cfg.Database.Path == "" || cfg.Database.Path == ":memory:" {
		return 0
	}
	var total int64
	for _, path := range []string{
		cfg.Database.Path,
		cfg.Database.Path + "-wal",
		cfg.Database.Path + "-shm",
	} {
		if info, err := os.Stat(path); err == nil {
			total += info.Size()
		}
	}
	return total
}

func (s *Server) measureThumbnailBytes() (int64, time.Time) {
	var cacheDir string
	if cfg := s.cfg(); cfg != nil {
		cacheDir = cfg.Thumbnails.CacheDir
	}

	s.thumbSizeCache.mu.Lock()
	defer s.thumbSizeCache.mu.Unlock()

	now := clock.Now()
	if s.thumbSizeCache.hasValue && now.Sub(s.thumbSizeCache.measuredAt) < thumbSizeCacheTTL && now.Sub(s.thumbSizeCache.measuredAt) >= 0 {
		return s.thumbSizeCache.bytes, s.thumbSizeCache.measuredAt
	}

	var total int64
	if cacheDir != "" {
		_ = filepath.WalkDir(cacheDir, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // best-effort size; skip unreadable entries
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil //nolint:nilerr // best-effort size; skip vanished files
			}
			if info.Mode().IsRegular() {
				total += info.Size()
			}
			return nil
		})
	}

	s.thumbSizeCache.bytes = total
	s.thumbSizeCache.measuredAt = now
	s.thumbSizeCache.hasValue = true
	return total, now
}
