package httpapi

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/clock"

	"github.com/zeebo/blake3"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// DefaultMaxUploadSizeBytes defines the default upper limit for uploaded files (50 GiB).
const DefaultMaxUploadSizeBytes int64 = 50 * 1024 * 1024 * 1024

const uploadExifProbeTimeout = 30 * time.Second

// errNoGuard is returned when an upload write is attempted without a
// storage.Guard: every storage write must route through it (AGENTS.md
// invariant 3), so there is no raw-os fallback.
var errNoGuard = errors.New("storage guard unconfigured")

// removeFile deletes path through the Guard. A path the Guard refuses
// (unknown location, read-only tier) is an error, never a raw os.Remove:
// "outside every configured location" is exactly what a symlink escape
// looks like.
func (s *Server) removeFile(path string) error {
	if path == "" {
		return nil
	}
	if s.guard == nil {
		return errNoGuard
	}
	err := s.guard.Remove(path)
	if err == nil || errors.Is(err, os.ErrNotExist) || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Server) mkdirAll(path string, perm os.FileMode) error {
	if s.guard == nil {
		return errNoGuard
	}
	return s.guard.MkdirAll(path, perm)
}

// UploadParams contains parameters for ingesting an uploaded file stream.
type UploadParams struct {
	Filename            string
	Body                io.Reader
	StorageLocationID   int64  // 0 means auto-select (prefer writable TIER3_MASTER_ARCHIVE)
	RelativePath        string // custom relative subpath if not using naming template
	ApplyNamingTemplate bool
	CameraModel         string
	CapturedAtUnix      int64
	// SourceFolder is the card folder the file came from (untrusted; used only
	// when naming.FrameSet accepts it).
	SourceFolder   string
	ExpectedBlake3 string
	SourcePathHash string
	MaxBytes       int64 // Maximum allowed bytes (<= 0 defaults to DefaultMaxUploadSizeBytes)
	UserID         int64 // attribution: caller's user ID; 0 -> NULL (no attribution)
	// CreatorAgentID, when set, records the uploading paired device as the
	// node's creator (node_creators) in the SAME transaction as the insert,
	// so an upload can never succeed without its creator being recorded.
	CreatorAgentID string
	// AnswerTrashedAsDedup is set for uploads from a paired device (agent
	// machine principal). When no live node holds the bytes but a trashed,
	// unpurged one does, the upload creates nothing and is answered as
	// deduplicated onto that trashed node: a device re-offering content the
	// server trashed must not bring it back. A browser upload leaves it unset
	// and still creates a new live node (restore is a deliberate web action).
	AnswerTrashedAsDedup bool
}

// UploadResult contains the result of a successful upload.
type UploadResult struct {
	NodeID       int64
	NodeUUID     string
	FilePath     string
	FileName     string
	FileExt      string
	SizeBytes    int64
	FastHash     *string
	FullHash     *string
	Blake3Hash   string
	RelativePath string
	IsDedup      bool
	// LifecycleState is the matched node's state on a dedup answer
	// (ACTIVE, HIDDEN or TRASHED); empty on a new upload.
	LifecycleState string
	Asset          assetDTO
}

// resolveTargetStorageLocation finds the target storage location for uploads.
func (s *Server) resolveTargetStorageLocation(ctx context.Context, locationID int64) (*storage.StorageLocationRow, *storage.StorageLocationRow, error) {
	if s.db == nil {
		return nil, nil, ErrDatabaseUnavailable
	}

	if locationID < 0 {
		return nil, nil, fmt.Errorf("%w: location id %d cannot be negative", ErrInvalidStorageLocation, locationID)
	}

	locs, err := s.db.Reader.ListStorageLocations(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list storage locations: %w", err)
	}

	var targetLoc *storage.StorageLocationRow
	var exportLoc *storage.StorageLocationRow
	var foundSpecified bool

	for _, loc := range locs {
		locCopy := loc
		row := storage.StorageLocationRow{
			ID:       locCopy.ID,
			Name:     locCopy.Name,
			RootPath: locCopy.RootPath,
			Tier:     locCopy.Tier,
			ReadOnly: locCopy.ReadOnly != 0,
		}
		if locCopy.Tier == "TIER2_EXPORTS" && locCopy.ReadOnly == 0 && locCopy.IsActive != 0 {
			exp := row
			exportLoc = &exp
		}
		if locationID > 0 && locCopy.ID == locationID {
			foundSpecified = true
			if locCopy.IsActive == 0 {
				return nil, nil, fmt.Errorf("%w: location %q (id %d) is inactive", ErrStorageLocationInactive, locCopy.Name, locationID)
			}
			if locCopy.ReadOnly != 0 {
				return nil, nil, &StorageLocationReadOnlyError{Location: locCopy.Name, Tier: locCopy.Tier}
			}
			if locCopy.Tier != "TIER3_MASTER_ARCHIVE" {
				return nil, nil, fmt.Errorf("%w: location %q (id %d) has tier %s, uploads must target TIER3_MASTER_ARCHIVE", ErrInvalidStorageLocation, locCopy.Name, locationID, locCopy.Tier)
			}
			tgt := row
			targetLoc = &tgt
		} else if locationID == 0 && locCopy.Tier == "TIER3_MASTER_ARCHIVE" && locCopy.ReadOnly == 0 && locCopy.IsActive != 0 {
			if targetLoc == nil {
				tgt := row
				targetLoc = &tgt
			}
		}
	}

	if locationID > 0 && !foundSpecified {
		return nil, nil, fmt.Errorf("%w: location with id %d not found", ErrStorageLocationNotFound, locationID)
	}

	if targetLoc == nil {
		return nil, nil, ErrNoWritableLocation
	}
	if targetLoc.ReadOnly {
		return nil, nil, &StorageLocationReadOnlyError{Location: targetLoc.Name, Tier: targetLoc.Tier}
	}
	if targetLoc.Tier != "TIER3_MASTER_ARCHIVE" {
		return nil, nil, fmt.Errorf("%w: target location %q has tier %s, uploads must target TIER3_MASTER_ARCHIVE", ErrInvalidStorageLocation, targetLoc.Name, targetLoc.Tier)
	}

	return targetLoc, exportLoc, nil
}

// backfillDedupUploaderIfMissing sets uploaded_by_user_id on a node a dedup
// hit returned unchanged, when the request carries a live, resolved
// uploader identity the pre-existing row didn't have. This is a deliberate
// exception to pipeline.Commit's write-once rescan behavior (commit.go's
// doc comment on uploadedByUserID): a rescan has no uploader identity to
// offer, whereas a dedup'd upload arrives on a request that does. The
// query's IS NULL guard preserves "first real attribution wins" and makes
// this safe to call unconditionally on every dedup hit. Best-effort: a
// failure here must not turn a successful dedup response into a 5xx.
func (s *Server) backfillDedupUploaderIfMissing(ctx context.Context, nodeID int64, userID int64) {
	if s.db == nil || userID == 0 {
		return
	}
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		return q.BackfillMediaNodeUploader(ctx, sqlcgen.BackfillMediaNodeUploaderParams{
			ID:               nodeID,
			UploadedByUserID: sql.NullInt64{Int64: userID, Valid: true},
		})
	})
	if err != nil && s.log != nil {
		s.log.Warn("upload: dedup uploader backfill failed", "nodeID", nodeID, "err", err.Error())
	}
}

// locationRelativePath returns filePath relative to its storage location's
// root, slash-separated -- the path a client places its local copy at. It
// returns "" whenever that cannot be stated safely (no location row, the file
// is the root itself or lies outside it), so an absolute or ".."-climbing path
// never reaches the wire.
func locationRelativePath(root sql.NullString, filePath string) string {
	if !root.Valid || root.String == "" || filePath == "" {
		return ""
	}
	rel, err := filepath.Rel(filepath.Clean(root.String), filepath.Clean(filePath))
	// filepath.IsLocal accepts "." (the root itself), which names no file.
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return ""
	}
	return filepath.ToSlash(rel)
}

// nodeRelativePath is the location-relative path of a node found by content
// hash. It tries the location's root_path as stored, then the Guard's
// symlink-resolved root for the same location: a scan stores file paths under
// the resolved root, an upload under the stored one, so either may be the
// prefix. "" when neither root contains the file.
func (s *Server) nodeRelativePath(node sqlcgen.GetMediaNodeByContentHashRow) string {
	if rel := locationRelativePath(node.LocationRootPath, node.FilePath); rel != "" {
		return rel
	}
	if s.guard == nil {
		return ""
	}
	for _, loc := range s.guard.Locations() {
		if loc.ID == node.StorageLocationID {
			return locationRelativePath(sql.NullString{String: loc.RootPath, Valid: true}, node.FilePath)
		}
	}
	return ""
}

// dedupUploadResult constructs a unified UploadResult and assetDTO for deduplicated upload responses.
// bytesWritten represents the bytes transferred to disk during this specific request (0 for pre-write hits,
// whereas Asset.SizeBytes always reflects the existing media node's stored size).
// relativePath is the existing node's location-relative path (nodeRelativePath).
//
// Blake3Hash is the node's current full_hash, never the offered one: the node
// may have matched on ingest_full_hash because its file was rewritten since.
// It is empty while a rewritten file still awaits its hash backfill.
func dedupUploadResult(existing sqlcgen.GetMediaNodeByContentHashRow, relativePath string, bytesWritten int64) *UploadResult {
	var blake3Hash string
	if existing.FullHash != nil {
		blake3Hash = *existing.FullHash
	}
	return &UploadResult{
		NodeID:         existing.ID,
		NodeUUID:       existing.NodeUuid,
		FilePath:       existing.FilePath,
		FileName:       filepath.Base(existing.FilePath),
		FileExt:        filepath.Ext(existing.FilePath),
		SizeBytes:      bytesWritten,
		Blake3Hash:     blake3Hash,
		RelativePath:   relativePath,
		IsDedup:        true,
		LifecycleState: existing.LifecycleState,
		Asset: assetDTO{
			ID:             existing.ID,
			NodeUUID:       existing.NodeUuid,
			FilePath:       existing.FilePath,
			FileName:       filepath.Base(existing.FilePath),
			FileExt:        filepath.Ext(existing.FilePath),
			SizeBytes:      existing.SizeBytes,
			LifecycleState: existing.LifecycleState,
			IndexingStatus: existing.IndexingStatus,
		},
	}
}

// trashedDedup answers an offer of bytes that no live node holds but a
// trashed, unpurged node does (agent uploads only). It writes nothing and
// never backfills the uploader: the node stays trashed and untouched.
// Only sql.ErrNoRows is a miss: any other lookup error is returned, so a
// database fault never lets the upload fall through to creating a live node.
func (s *Server) trashedDedup(ctx context.Context, params UploadParams, hash string, bytesWritten int64) (*UploadResult, error) {
	if !params.AnswerTrashedAsDedup || s.db == nil || hash == "" {
		return nil, nil
	}
	trashed, err := s.db.Reader.GetTrashedNodeByContentHash(ctx, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up trashed node by content hash: %w", err)
	}
	existing := sqlcgen.GetMediaNodeByContentHashRow(trashed)
	return dedupUploadResult(existing, s.nodeRelativePath(existing), bytesWritten), nil
}

// processUploadedStream is the unified ingest pipeline for agent and web uploads.
// It handles storage location resolution, naming, streaming disk writes, Blake3 checksumming,
// inserts the media node and metadata in DB, links lineage, and broadcasts SSE.
func (s *Server) processUploadedStream(ctx context.Context, params UploadParams) (*UploadResult, error) {
	// Pre-write dedup check: trust-the-agent optimization for authenticated clients
	// providing a trusted X-Blake3-Hash pre-flight header. If a live node already has
	// this hash, skip writing bytes to disk entirely and return HTTP 200 + DEDUPLICATED.
	// For streaming uploads without pre-flight headers, BLAKE3 is computed unconditionally
	// during streaming and deduplicated post-write.
	if params.ExpectedBlake3 != "" && s.db != nil {
		cleanHash := strings.ToLower(strings.TrimSpace(params.ExpectedBlake3))
		// ByContentHash: an offer of bytes, so a rewritten node's ingest hash counts.
		if existing, err := s.db.Reader.GetMediaNodeByContentHash(ctx, &cleanHash); err == nil {
			s.backfillDedupUploaderIfMissing(ctx, existing.ID, params.UserID)
			return dedupUploadResult(existing, s.nodeRelativePath(existing), 0), nil
		}
		// A trashed hit answers before any byte is read or staged.
		res, err := s.trashedDedup(ctx, params, cleanHash, 0)
		if err != nil {
			return nil, err
		}
		if res != nil {
			return res, nil
		}
	}

	targetLoc, exportLoc, err := s.resolveTargetStorageLocation(ctx, params.StorageLocationID)
	if err != nil {
		return nil, err
	}

	cleanFilename, err := cleanUploadFilename(params.Filename)
	if err != nil {
		return nil, err
	}
	if mediatype.IsHousekeepingFile(cleanFilename) {
		return nil, ErrSkippedFile
	}

	clientCameraModel := strings.TrimSpace(params.CameraModel)
	if clientCameraModel != "" {
		if _, err := normalizeCameraModel(clientCameraModel); err != nil {
			return nil, err
		}
	}

	safeArchiveDir, err := filepath.Abs(targetLoc.RootPath)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve archive root: %w", err)
	}
	if s.guard == nil {
		return nil, errNoGuard
	}

	var (
		relPath        string
		cleanRel       string
		targetPath     string
		targetFileName string
		outFile        *os.File
		partPath       string
	)

	if !params.ApplyNamingTemplate {
		if params.RelativePath != "" {
			relPath, err = resolveUploadRelativePath(params.RelativePath, cleanFilename)
			if err != nil {
				return nil, err
			}
		} else {
			relPath = cleanFilename
		}
		cleanRel, targetPath, err = validateTargetPath(safeArchiveDir, relPath)
		if err != nil {
			return nil, err
		}
		if err := s.mkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			return nil, fmt.Errorf("failed to create directory: %w", err)
		}

		targetFileName = filepath.Base(targetPath)
		ext := filepath.Ext(targetFileName)
		stem := strings.TrimSuffix(targetFileName, ext)
		baseDirRel := filepath.Dir(cleanRel)
		collisionCount := 0
		for {
			exists, existsErr := s.guard.Exists(targetPath)
			if existsErr != nil {
				return nil, fmt.Errorf("failed to check target path: %w", existsErr)
			}
			if !exists {
				outFile, partPath, err = s.createStagingPart(filepath.Dir(targetPath))
				if err != nil {
					return nil, err
				}
				break
			}
			collisionCount++
			var advErr error
			cleanRel, targetPath, _, advErr = advanceCollisionPath(safeArchiveDir, baseDirRel, stem, ext, collisionCount)
			if advErr != nil {
				return nil, advErr
			}
		}
	} else {
		if err := s.mkdirAll(safeArchiveDir, 0o755); err != nil {
			return nil, fmt.Errorf("failed to create archive root directory: %w", err)
		}
		outFile, partPath, err = s.createStagingPart(safeArchiveDir)
		if err != nil {
			return nil, err
		}
	}

	hasher := blake3.New()
	var partWriter io.Writer = outFile
	if s.wrapUploadWriter != nil {
		partWriter = s.wrapUploadWriter(partWriter)
	}
	multiWriter := io.MultiWriter(partWriter, hasher)

	maxAllowed := params.MaxBytes
	if maxAllowed <= 0 {
		maxAllowed = DefaultMaxUploadSizeBytes
	}

	limitReader := io.LimitReader(params.Body, maxAllowed+1)
	bytesWritten, err := io.Copy(multiWriter, limitReader)
	if err != nil {
		_ = outFile.Close()
		_ = s.removeFile(partPath)
		return nil, fmt.Errorf("failed to write stream: %w", err)
	}
	if bytesWritten > maxAllowed {
		_ = outFile.Close()
		_ = s.removeFile(partPath)
		return nil, ErrFileTooLarge
	}

	computedBlake3 := hex.EncodeToString(hasher.Sum(nil))
	expectedBlake3 := strings.ToLower(strings.TrimSpace(params.ExpectedBlake3))
	if expectedBlake3 != "" && computedBlake3 != expectedBlake3 {
		_ = outFile.Close()
		_ = s.removeFile(partPath)
		return nil, &ChecksumMismatchError{Expected: expectedBlake3, Got: computedBlake3}
	}

	if s.db != nil {
		// ByContentHash: an offer of bytes, so a rewritten node's ingest hash counts.
		if existing, err := s.db.Reader.GetMediaNodeByContentHash(ctx, &computedBlake3); err == nil {
			_ = outFile.Close()
			_ = s.removeFile(partPath)
			s.backfillDedupUploaderIfMissing(ctx, existing.ID, params.UserID)
			return dedupUploadResult(existing, s.nodeRelativePath(existing), bytesWritten), nil
		}
		res, err := s.trashedDedup(ctx, params, computedBlake3, bytesWritten)
		if err != nil {
			_ = outFile.Close()
			_ = s.removeFile(partPath)
			return nil, err
		}
		if res != nil {
			_ = outFile.Close()
			_ = s.removeFile(partPath)
			return res, nil
		}
	}

	if err := outFile.Sync(); err != nil {
		_ = outFile.Close()
		_ = s.removeFile(partPath)
		return nil, fmt.Errorf("failed to sync staging file: %w", err)
	}
	if err := outFile.Close(); err != nil {
		_ = s.removeFile(partPath)
		return nil, fmt.Errorf("failed to close staging file: %w", err)
	}

	cameraModel := clientCameraModel
	capturedAtUnix := params.CapturedAtUnix
	var capturedAt time.Time
	// captureSource names where a fallback capturedAt came from (client,
	// filename or upload_time). It stays empty for an EXIF time, whose
	// source ProcessFile records itself.
	var captureSource string

	// A companion goes next to its master, so an archive re-path must not
	// move that master between the lookup and the placement.
	placeWithMaster := params.ApplyNamingTemplate && naming.IsCompanion(cleanFilename)
	releaseRewrite := func() {}
	releaseFrameSet := func() {}
	// Closures: both funcs are reassigned below.
	defer func() { releaseRewrite(); releaseFrameSet() }()
	if placeWithMaster {
		pipeline.FileRewriteLock.RLock()
		releaseRewrite = sync.OnceFunc(pipeline.FileRewriteLock.RUnlock)
	}

	placedWithMaster := false
	if params.ApplyNamingTemplate {
		if placeWithMaster {
			if masterDirRel, ok := s.findCompanionMasterDir(ctx, targetLoc, cleanFilename, params.SourceFolder, params.CreatorAgentID, params.UserID); ok {
				relPath = filepath.Clean(filepath.Join(masterDirRel, cleanFilename))
				placedWithMaster = true
			}
		}
		if relPath == "" {
			namingTpl := naming.DefaultPathTemplate
			if cfg := s.cfg(); cfg != nil && cfg.Ingest.NamingTemplate != "" {
				namingTpl = cfg.Ingest.NamingTemplate
			}
			// EXIF outranks the client's time and the filename, so the file
			// is always probed before the date is chosen (it also supplies
			// the make, model and lens the template and camera names need).
			exifRes := s.probeStagedExif(ctx, partPath)
			var cameraMake, lensModel string
			if exifRes != nil {
				cameraMake = strings.TrimSpace(exifRes.Make)
				lensModel = exifRes.LensModel
			}
			if cameraModel == "" && exifRes != nil {
				cameraModel = strings.TrimSpace(exifRes.Model)
			}
			if exifRes != nil && exifRes.CapturedAt != nil && !exifRes.CapturedAt.IsZero() {
				capturedAt = exifRes.CapturedAt.UTC()
			}
			if cameraModel == "" {
				cameraModel = "unknown_camera"
			}
			if capturedAt.IsZero() {
				capturedAt, captureSource = fallbackCaptureTime(capturedAtUnix, cleanFilename)
			}
			var sourceFolder string
			_, isFrame := naming.FrameSet(params.SourceFolder, cleanFilename)
			if isFrame {
				sourceFolder = params.SourceFolder
			}
			relPath = naming.RenderPath(namingTpl, naming.TemplateVars{
				CapturedAt:   capturedAt,
				CameraMake:   cameraMake,
				CameraModel:  s.cameraNames().Name(cameraMake, cameraModel),
				LensModel:    lensModel,
				OriginalName: cleanFilename,
				SourceFolder: sourceFolder,
			})
			if isFrame {
				// A frame-named sidecar with no master already holds the
				// read lock; joinFrameSet takes it again, in its own order.
				releaseRewrite()
				relPath, releaseRewrite, releaseFrameSet = s.joinFrameSet(ctx, targetLoc, cleanFilename, relPath)
			}
		}

		cleanRel, targetPath, err = validateTargetPath(safeArchiveDir, relPath)
		if err != nil {
			_ = s.removeFile(partPath)
			return nil, err
		}
		if err := s.mkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			_ = s.removeFile(partPath)
			return nil, fmt.Errorf("failed to create directory: %w", err)
		}
	}

	if cameraModel == "" {
		cameraModel = "unknown_camera"
	}
	if capturedAt.IsZero() {
		capturedAt, captureSource = fallbackCaptureTime(capturedAtUnix, cleanFilename)
	}

	cleanRel, targetPath, targetFileName, err = s.placeStagedFile(safeArchiveDir, partPath, targetPath, cleanRel)
	releaseRewrite()
	if err != nil {
		return nil, err
	}
	ext := filepath.Ext(targetFileName)

	info, err := os.Lstat(targetPath)
	if err != nil {
		_ = s.removeFile(targetPath)
		return nil, fmt.Errorf("failed to stat uploaded file: %w", err)
	}

	perceptualHashEnabled := true
	autoInheritEnabled := true
	autoExportEnabled := true
	fullHashPolicy := ""
	if cfg := s.cfg(); cfg != nil {
		perceptualHashEnabled = cfg.Workers.PerceptualHash
		autoInheritEnabled = cfg.Metadata.AutoInherit
		autoExportEnabled = cfg.Immich.AutoExport
		fullHashPolicy = cfg.Workers.FullHashPolicy
	}
	scanDeps := pipeline.ScanDeps{
		DB:                    s.db,
		Guard:                 s.guard,
		Prober:                s.prober,
		Engine:                s.engine,
		FullHashPolicy:        fullHashPolicy,
		DisablePerceptualHash: !perceptualHashEnabled,
		Log:                   s.log,
		AutoInheritMetadata:   autoInheritEnabled,
		CaptureZones:          s.captureZones,
		CameraNames:           s.cameraNames,
		StartedByUserID:       params.UserID,
	}
	targetStorageLoc := storage.Location{
		ID:       targetLoc.ID,
		Name:     targetLoc.Name,
		RootPath: targetLoc.RootPath,
		Tier:     targetLoc.Tier,
		ReadOnly: targetLoc.ReadOnly,
	}
	rec := indexer.Record{
		Path:    targetPath,
		Size:    info.Size(),
		ModTime: info.ModTime(),
	}

	procResult, err := pipeline.ProcessFile(ctx, scanDeps, targetStorageLoc, rec, pipeline.WithPrecomputedFullHash(computedBlake3))
	if err != nil {
		_ = s.removeFile(targetPath)
		return nil, fmt.Errorf("failed to process uploaded file: %w", err)
	}
	if procResult.CameraModel == "" && cameraModel != "unknown_camera" {
		procResult.SetCameraModel(s.cameraNames(), cameraModel)
	}
	if procResult.CapturedAt == nil || procResult.CapturedAt.IsZero() {
		t := capturedAt
		procResult.CapturedAt = &t
		if captureSource != "" {
			procResult.CapturedAtSource = captureSource
			if captureSource == probe.CaptureSourceFilename {
				// A filename time has no offset: resolve it like an EXIF
				// time without one, then keep its own source.
				procResult.CapturedAtSource = probe.CaptureSourceExifLocal
				pipeline.ResolveCaptureZone(procResult, s.captureZones(), pipeline.ZoneInput{})
				procResult.CapturedAtSource = probe.CaptureSourceFilename
			}
		}
	}
	if params.ApplyNamingTemplate && !placedWithMaster {
		procResult.UploadCameraModel = s.cameraNames().Name(procResult.Make, cameraModel)
		uploadTs := capturedAt.Unix()
		procResult.UploadCapturedAtUnix = &uploadTs
	}
	if params.SourcePathHash != "" {
		h := strings.ToLower(strings.TrimSpace(params.SourcePathHash))
		if hashing.IsValidHex(h, 64) {
			procResult.SourcePathHash = h
		}
	}
	procResult.CreatorAgentID = params.CreatorAgentID
	procResult.IngestOverNonLive = true

	stats, err := pipeline.Commit(ctx, s.db, targetLoc.ID, []pipeline.Result{*procResult}, params.UserID, s.log)
	releaseFrameSet() // committed: the next frame's lookup sees this one
	if err != nil {
		_ = s.removeFile(targetPath)
		if s.db != nil && computedBlake3 != "" {
			// ByContentHash: still answering the offer; a full_hash holder wins.
			if existing, lookupErr := s.db.Reader.GetMediaNodeByContentHash(ctx, &computedBlake3); lookupErr == nil {
				s.backfillDedupUploaderIfMissing(ctx, existing.ID, params.UserID)
				return dedupUploadResult(existing, s.nodeRelativePath(existing), bytesWritten), nil
			}
			if res, tErr := s.trashedDedup(ctx, params, computedBlake3, bytesWritten); tErr == nil && res != nil {
				return res, nil
			}
		}
		return nil, fmt.Errorf("failed to record media node: %w", err)
	}
	if stats.Duplicates > 0 {
		_ = s.removeFile(targetPath)
		// ByContentHash: still answering the offer; a full_hash holder wins.
		if existing, lookupErr := s.db.Reader.GetMediaNodeByContentHash(ctx, &computedBlake3); lookupErr == nil {
			s.backfillDedupUploaderIfMissing(ctx, existing.ID, params.UserID)
			return dedupUploadResult(existing, s.nodeRelativePath(existing), bytesWritten), nil
		}
		res, tErr := s.trashedDedup(ctx, params, computedBlake3, bytesWritten)
		if tErr != nil {
			return nil, tErr
		}
		if res != nil {
			return res, nil
		}
		return nil, fmt.Errorf("uploaded file deduplicated but existing node not found")
	}

	insertedNode, err := s.db.Reader.GetLiveNodeByPath(ctx, targetPath)
	if err != nil {
		_ = s.removeFile(targetPath)
		return nil, fmt.Errorf("failed to load committed media node: %w", err)
	}

	if autoExportEnabled && exportLoc != nil && isStandaloneDisplayable(ext) {
		s.createImmichExport(ctx, exportLoc, cleanRel, targetPath, targetFileName, procResult, insertedNode, params.UserID)
	}

	pipeline.ResolveNodeEdges(ctx, scanDeps, targetPath, nil)
	if refreshed, rErr := s.db.Reader.GetLiveNodeByPath(ctx, targetPath); rErr == nil {
		insertedNode = refreshed
	}

	if s.hub != nil {
		s.hub.Broadcast()
	}

	var nullFast *string
	if procResult.FastHash != "" {
		fh := procResult.FastHash
		nullFast = &fh
	}

	return &UploadResult{
		NodeID:       insertedNode.ID,
		NodeUUID:     insertedNode.NodeUuid,
		FilePath:     targetPath,
		FileName:     targetFileName,
		FileExt:      insertedNode.FileExt,
		SizeBytes:    bytesWritten,
		FastHash:     nullFast,
		FullHash:     &computedBlake3,
		Blake3Hash:   computedBlake3,
		RelativePath: cleanRel,
		Asset:        toAssetDTO(insertedNode),
	}, nil
}

// cleanUploadFilename normalises an upload's original filename. It refuses
// separators and parent-directory segments (which would escape the target
// directory or smuggle a .part staging marker into the archive) and generates a
// name when the client sent none. Shared by the single-request upload and the
// resumable (tus) route, which validates it at creation, before any byte is
// transferred.
func cleanUploadFilename(raw string) (string, error) {
	rawFilename := strings.TrimSpace(raw)
	if strings.Contains(rawFilename, "/") || strings.Contains(rawFilename, "\\") || strings.Contains(rawFilename, "..") {
		return "", ErrInvalidFilename
	}
	cleanFilename := filepath.Base(filepath.Clean(rawFilename))
	if cleanFilename == "" || cleanFilename == "." || cleanFilename == "/" || cleanFilename == "\\" {
		cleanFilename = "upload_" + strconv.FormatInt(clock.Real().UnixNano(), 10) + ".bin"
	}
	if strings.Contains(cleanFilename, "/") || strings.Contains(cleanFilename, "\\") || strings.Contains(cleanFilename, "..") {
		return "", ErrInvalidFilename
	}
	if strings.HasSuffix(strings.ToLower(cleanFilename), ".part") {
		return "", ErrInvalidFilename
	}
	return cleanFilename, nil
}

// normalizeCameraModel trims and validates the camera model used by the naming
// template, defaulting to "unknown_camera".
func normalizeCameraModel(raw string) (string, error) {
	cameraModel := strings.TrimSpace(raw)
	if cameraModel == "" {
		return "unknown_camera", nil
	}
	if strings.Contains(cameraModel, "/") || strings.Contains(cameraModel, "\\") || strings.Contains(cameraModel, "..") {
		return "", ErrInvalidCameraModel
	}
	return cameraModel, nil
}

// resolveUploadRelativePath validates a client-supplied relative subpath (used
// instead of the naming template) and appends the filename when the subpath
// does not already name the file.
func resolveUploadRelativePath(rawRel, cleanFilename string) (string, error) {
	cleanedRel := filepath.Clean(rawRel)
	cleanedRel = strings.TrimPrefix(cleanedRel, string(filepath.Separator))
	cleanedRel = strings.TrimPrefix(cleanedRel, "/")
	cleanedRel = strings.TrimPrefix(cleanedRel, "\\")
	if !filepath.IsLocal(cleanedRel) {
		return "", fmt.Errorf("%w: cannot escape root", ErrInvalidPath)
	}
	if filepath.Base(cleanedRel) == cleanFilename {
		return cleanedRel, nil
	}
	return filepath.Join(cleanedRel, cleanFilename), nil
}

func advanceCollisionPath(safeArchiveDir, baseDirRel, stem, ext string, collisionCount int) (cleanRel, targetPath, targetFileName string, err error) {
	suffixedName := fmt.Sprintf("%s_%d%s", stem, collisionCount, ext)
	nextCleanRel := filepath.Clean(filepath.Join(baseDirRel, suffixedName))
	if !filepath.IsLocal(nextCleanRel) {
		return "", "", "", ErrPathEscapes
	}
	nextTargetPath := filepath.Join(safeArchiveDir, nextCleanRel)
	nextRel, relErr := filepath.Rel(safeArchiveDir, nextTargetPath)
	if relErr != nil || !filepath.IsLocal(nextRel) {
		return "", "", "", ErrPathEscapes
	}
	return nextCleanRel, filepath.Join(safeArchiveDir, nextRel), suffixedName, nil
}

func (s *Server) createImmichExport(
	ctx context.Context,
	exportLoc *storage.StorageLocationRow,
	cleanRel, targetPath, targetFileName string,
	procResult *pipeline.Result,
	archiveNode sqlcgen.MediaNode,
	userID int64,
) {
	safeExportDir, err := filepath.Abs(exportLoc.RootPath)
	if err != nil {
		if s.log != nil {
			s.log.Warn("failed to resolve export root directory", "err", err)
		}
		return
	}
	exportRel := filepath.Clean(filepath.Join("immich", cleanRel))
	if !filepath.IsLocal(exportRel) {
		return
	}
	dest := filepath.Join(safeExportDir, exportRel)
	rel, err := filepath.Rel(safeExportDir, dest)
	if err != nil || !filepath.IsLocal(rel) {
		return
	}
	exportDest := filepath.Join(safeExportDir, rel)
	if err := s.mkdirAll(filepath.Dir(exportDest), 0o755); err != nil {
		if s.log != nil {
			s.log.Warn("failed to create Immich export directory", "err", sanitizeForLog(err.Error()))
		}
		return
	}
	if _, statErr := os.Lstat(exportDest); statErr == nil {
		return
	}
	if err := s.linkOrCopyFile(targetPath, exportDest, safeExportDir, archiveNode.NodeUuid); err != nil {
		if s.log != nil {
			// Filesystem and Guard errors can include the upload-derived path.
			reason := "storage operation failed"
			var errno syscall.Errno
			if errors.As(err, &errno) {
				reason = errno.Error()
			}
			s.log.Warn("failed to create Immich export hardlink or copy",
				"export_root", sanitizeForLog(safeExportDir), "node_uuid", archiveNode.NodeUuid, "err", reason)
		}
		return
	}
	expID, err := clock.NewV7()
	if err != nil {
		_ = s.removeFile(exportDest)
		return
	}
	exportMtime := procResult.ModTime.Unix()
	if expInfo, statErr := os.Lstat(exportDest); statErr == nil {
		exportMtime = expInfo.ModTime().Unix()
	}
	var nullFast *string
	if procResult.FastHash != "" {
		fh := procResult.FastHash
		nullFast = &fh
	}
	var capturedAtUnix int64
	if procResult.CapturedAt != nil && !procResult.CapturedAt.IsZero() {
		capturedAtUnix = procResult.CapturedAt.Unix()
	}
	stem := naming.Stem(targetFileName)

	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		// The export hardlink/copy stores no full_hash, so it does not
		// conflict with the ux_media_nodes_live_full_hash unique index on
		// the master archive node; its indexing status follows from that.
		var exportFullHash *string
		exportNode, expInsErr := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          expID.String(),
			StorageLocationID: exportLoc.ID,
			FilePath:          exportDest,
			FileName:          targetFileName,
			FileExt:           procResult.FileExt,
			SizeBytes:         procResult.Size,
			MtimeUnix:         exportMtime,
			FastHash:          nullFast,
			FullHash:          exportFullHash,
			IndexingStatus:    pipeline.IndexingStatusFor(exportFullHash),
			GraphStatus:       "LINKED",
			LifecycleState:    "ACTIVE",
			FilenameStem:      sql.NullString{String: stem, Valid: stem != ""},
			CapturedAtUnix:    sql.NullInt64{Int64: capturedAtUnix, Valid: capturedAtUnix > 0},
			CameraMake:        sql.NullString{String: procResult.Make, Valid: procResult.Make != ""},
			CameraModel:       sql.NullString{String: procResult.CameraModel, Valid: procResult.CameraModel != ""},
			UploadedByUserID:  sql.NullInt64{Int64: userID, Valid: userID != 0},
		})
		if expInsErr != nil {
			return fmt.Errorf("insert export media node: %w", expInsErr)
		}
		if _, edgeErr := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID:     archiveNode.ID,
			TargetNodeID:     exportNode.ID,
			RelationshipType: "FINAL_EXPORT",
			Confidence:       1.0,
			Tier:             1,
			Resolver:         "immich_export",
			EvidenceJson:     `{"reason":"immich_hardlink_export"}`,
			ReviewState:      "AUTO_ACCEPTED",
		}); edgeErr != nil {
			return fmt.Errorf("create export edge: %w", edgeErr)
		}
		if procResult.CapturedAt != nil && !procResult.CapturedAt.IsZero() && procResult.CapturedAtSource != "" {
			_ = q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{
				NodeID: exportNode.ID, Source: "internal", Key: probe.CaptureTimeSourceMetadataKey, Value: procResult.CapturedAtSource,
			})
		}
		if err := captureoffset.Enqueue(ctx, q, exportNode.ID); err != nil {
			return fmt.Errorf("queue export capture offset: %w", err)
		}
		return nil
	})
	if err != nil {
		_ = s.removeFile(exportDest)
		if s.log != nil {
			s.log.Warn("failed to record Immich export node", "err", sanitizeForLog(err.Error()))
		}
	}
}

func isStandaloneDisplayable(ext string) bool {
	switch strings.ToLower(ext) {
	case ".jpg", ".jpeg", ".heic", ".png", ".webp", ".mp4", ".mov":
		return true
	default:
		return false
	}
}

func (s *Server) linkOrCopyFile(src, dst, exportRoot, nodeUUID string) error {
	if s.guard == nil {
		return errNoGuard
	}
	cleanSrc := filepath.Clean(src)
	cleanDst := filepath.Clean(dst)

	link := s.guard.Link
	if s.linkImmichExport != nil {
		link = s.linkImmichExport
	}
	linkErr := link(cleanSrc, cleanDst)
	if linkErr == nil {
		return nil
	}
	if errors.Is(linkErr, os.ErrExist) {
		return linkErr
	}
	// A Guard refusal (read-only tier, path outside every location) is not a
	// cross-device failure: don't fall back to copying into it.
	var roErr *storage.ErrReadOnlyTier
	var unknownErr *storage.ErrUnknownLocation
	if errors.As(linkErr, &roErr) || errors.As(linkErr, &unknownErr) {
		return linkErr
	}

	if s.log != nil {
		// The relative destination can include upload header values.
		s.log.Warn("Immich export hardlink failed, falling back to byte copy",
			"export_root", sanitizeForLog(exportRoot), "node_uuid", nodeUUID)
	}

	// Fallback to staged non-truncating copy on cross-device link failure:
	// stage as .part (ignored by indexer walkers), sync, then atomically link
	// into place so a crash mid-copy never leaves a truncated asset under its
	// final name.
	srcFile, err := s.guard.OpenRead(cleanSrc)
	if err != nil {
		return fmt.Errorf("open export source: %w", err)
	}
	defer func() { _ = srcFile.Close() }()

	partDst := filepath.Join(filepath.Dir(cleanDst), ".upload-"+stagingToken()+".part")
	dstFile, err := s.guard.CreateExcl(partDst, 0o644)
	if err != nil {
		return fmt.Errorf("create staged export: %w", err)
	}

	if _, err := io.Copy(dstFile, srcFile); err != nil {
		_ = dstFile.Close()
		_ = s.guard.Remove(partDst)
		return fmt.Errorf("copy export: %w", err)
	}
	if err := dstFile.Sync(); err != nil {
		_ = dstFile.Close()
		_ = s.guard.Remove(partDst)
		return fmt.Errorf("sync staged export: %w", err)
	}
	if err := dstFile.Close(); err != nil {
		_ = s.guard.Remove(partDst)
		return fmt.Errorf("close staged export: %w", err)
	}
	if err := s.guard.Link(partDst, cleanDst); err != nil {
		_ = s.guard.Remove(partDst)
		return fmt.Errorf("place staged export: %w", err)
	}
	_ = s.guard.Remove(partDst)
	return nil
}

func stagingToken() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return strconv.FormatInt(clock.Real().UnixNano(), 36)
}

func isLinkUnsupportedErr(err error) bool { return storage.IsLinkUnsupported(err) }

func isRenameNoReplaceUnsupportedErr(err error) bool {
	return storage.IsRenameNoReplaceUnsupported(err)
}

func validateTargetPath(safeArchiveDir, relPath string) (cleanRel, targetPath string, err error) {
	cleanRel = filepath.Clean(relPath)
	if !filepath.IsLocal(cleanRel) {
		return "", "", fmt.Errorf("%w: invalid rendered path", ErrInvalidPath)
	}
	targetPath = filepath.Join(safeArchiveDir, cleanRel)
	rel, err := filepath.Rel(safeArchiveDir, targetPath)
	if err != nil || !filepath.IsLocal(rel) {
		return "", "", ErrPathEscapes
	}
	return cleanRel, filepath.Join(safeArchiveDir, rel), nil
}

func (s *Server) createStagingPart(dir string) (*os.File, string, error) {
	for {
		candidatePart := filepath.Join(dir, ".upload-"+stagingToken()+".part")
		f, createErr := s.guard.CreateExcl(candidatePart, 0o644)
		if createErr == nil {
			return f, candidatePart, nil
		}
		if !errors.Is(createErr, os.ErrExist) {
			return nil, "", fmt.Errorf("failed to create staging file: %w", createErr)
		}
	}
}

func (s *Server) probeStagedExif(ctx context.Context, partPath string) *probe.ExifResult {
	if s.prober == nil || !s.prober.HasExiftool() {
		return nil
	}
	exifCtx, cancel := context.WithTimeout(ctx, uploadExifProbeTimeout)
	defer cancel()
	res, err := s.prober.Exif(exifCtx, partPath)
	if err != nil {
		if s.log != nil {
			s.log.Debug("upload: exif probe failed on staged file, falling back", "err", sanitizeForLog(err.Error()))
		}
		return nil
	}
	return res
}

func (s *Server) targetRelativePath(targetLoc *storage.StorageLocationRow, filePath string) string {
	if rel := locationRelativePath(sql.NullString{String: targetLoc.RootPath, Valid: true}, filePath); rel != "" {
		return rel
	}
	if s.guard == nil {
		return ""
	}
	for _, loc := range s.guard.Locations() {
		if loc.ID == targetLoc.ID {
			return locationRelativePath(sql.NullString{String: loc.RootPath, Valid: true}, filePath)
		}
	}
	return ""
}

func (s *Server) findCompanionMasterDir(
	ctx context.Context,
	targetLoc *storage.StorageLocationRow,
	companionFilename, sourceFolder, creatorAgentID string,
	userID int64,
) (string, bool) {
	if s.db == nil || targetLoc == nil {
		return "", false
	}
	stem1 := naming.Stem(companionFilename)
	stem2 := stem1
	if strings.EqualFold(filepath.Ext(companionFilename), ".xmp") {
		inner := strings.TrimSuffix(companionFilename, filepath.Ext(companionFilename))
		if innerStem := naming.Stem(inner); innerStem != "" {
			stem2 = innerStem
		}
	}
	if stem1 == "" && stem2 == "" {
		return "", false
	}

	// Every set has a TIMELAPSE_0001, so a frame's sidecar only follows a
	// master filed for its own card folder.
	frameName := companionFilename
	if _, ok := naming.FrameSet(sourceFolder, frameName); !ok {
		frameName = strings.TrimSuffix(frameName, filepath.Ext(frameName)) // name.ext.xmp
	}
	_, isFrame := naming.FrameSet(sourceFolder, frameName)
	inOwnSet := func(dir string) bool {
		slashDir := filepath.ToSlash(dir)
		folder := path.Base(slashDir)
		return !isFrame || folder == sourceFolder ||
			(strings.HasSuffix(folder, "_"+sourceFolder) && naming.IsRenderedFrameSetFolder(slashDir, frameName))
	}

	// Both queries return newest first. Keep that order for equally good matches.
	bestDir, bestPriority := "", 0
	consider := func(fileName, filePath string) {
		priority := naming.CompanionMasterPriority(fileName, companionFilename)
		if priority > bestPriority {
			if rel := s.targetRelativePath(targetLoc, filePath); rel != "" && inOwnSet(filepath.Dir(rel)) {
				bestDir, bestPriority = filepath.Dir(rel), priority
			}
		}
	}

	if creatorAgentID != "" {
		rows, err := s.db.Reader.ListCompanionMastersByCreatorAgent(ctx, sqlcgen.ListCompanionMastersByCreatorAgentParams{
			StorageLocationID: targetLoc.ID,
			Stem1:             sql.NullString{String: stem1, Valid: stem1 != ""},
			Stem2:             sql.NullString{String: stem2, Valid: stem2 != ""},
			AgentID:           creatorAgentID,
		})
		if err != nil {
			if s.log != nil {
				s.log.Warn("upload: companion master lookup failed",
					"storageLocationID", targetLoc.ID,
					"err", sanitizeForLog(err.Error()))
			}
			return "", false
		}
		for _, row := range rows {
			consider(row.FileName, row.FilePath)
		}
	} else if userID != 0 {
		rows, err := s.db.Reader.ListCompanionMastersByUploaderUser(ctx, sqlcgen.ListCompanionMastersByUploaderUserParams{
			StorageLocationID: targetLoc.ID,
			Stem1:             sql.NullString{String: stem1, Valid: stem1 != ""},
			Stem2:             sql.NullString{String: stem2, Valid: stem2 != ""},
			UserID:            sql.NullInt64{Int64: userID, Valid: true},
		})
		if err != nil {
			if s.log != nil {
				s.log.Warn("upload: companion master lookup failed",
					"storageLocationID", targetLoc.ID,
					"err", sanitizeForLog(err.Error()))
			}
			return "", false
		}
		for _, row := range rows {
			consider(row.FileName, row.FilePath)
		}
	}
	return bestDir, bestPriority != 0
}

// frameSetLocks is a fixed set of mutexes striped by set folder name, so the
// first frame of one new set rarely waits for that of another.
type frameSetLocks struct {
	once    sync.Once
	seed    maphash.Seed
	stripes [64]sync.Mutex
}

func (l *frameSetLocks) forFolder(folder string) *sync.Mutex {
	l.once.Do(func() { l.seed = maphash.MakeSeed() })
	return &l.stripes[maphash.String(l.seed, folder)%uint64(len(l.stripes))]
}

// joinFrameSet moves a timelapse or panorama frame's rendered path into the
// directory its set already has, so a set that crosses a day or month boundary
// stays together. It returns holding pipeline.FileRewriteLock for reading, and
// for a set with no placed frame also the set's lock, so two first frames cannot
// pick different directories. The caller calls releaseRewrite after placing
// the file and releaseSet after committing it.
func (s *Server) joinFrameSet(
	ctx context.Context,
	targetLoc *storage.StorageLocationRow,
	fileName, relPath string,
) (joined string, releaseRewrite, releaseSet func()) {
	folder := path.Base(path.Dir(relPath))
	rewriteLock := func() func() {
		pipeline.FileRewriteLock.RLock()
		return sync.OnceFunc(pipeline.FileRewriteLock.RUnlock)
	}

	releaseRewrite = rewriteLock()
	releaseSet = func() {}
	dir, found := s.findFrameSetDir(ctx, targetLoc, fileName, folder)
	if !found {
		// A set lock is always taken before FileRewriteLock: its holder
		// may still be waiting for that lock behind a re-path.
		releaseRewrite()
		setMu := s.frameSetLocks.forFolder(folder)
		setMu.Lock()
		releaseSet = sync.OnceFunc(setMu.Unlock)
		releaseRewrite = rewriteLock()
		if dir, found = s.findFrameSetDir(ctx, targetLoc, fileName, folder); found {
			releaseSet()
		}
	}
	if found {
		relPath = path.Join(dir, path.Base(relPath))
	}
	return relPath, releaseRewrite, releaseSet
}

// findFrameSetDir returns the location-relative directory of an already placed
// frame of the set whose folder is named folder.
func (s *Server) findFrameSetDir(
	ctx context.Context,
	targetLoc *storage.StorageLocationRow,
	fileName, folder string,
) (string, bool) {
	if s.db == nil {
		return "", false
	}
	// Frames of one kind share their stem up to the number, which keeps the
	// lookup on the stem index instead of the whole location.
	prefix, _, _ := strings.Cut(strings.ToLower(fileName), "_")
	paths, err := s.db.Reader.ListPlacedFrameSetPaths(ctx, sqlcgen.ListPlacedFrameSetPathsParams{
		StemFrom:          sql.NullString{String: prefix + "_", Valid: true},
		StemTo:            sql.NullString{String: prefix + "`", Valid: true}, // "`" follows "_"
		StorageLocationID: targetLoc.ID,
		FolderSegment:     "/" + folder + "/",
	})
	if err != nil {
		if s.log != nil {
			s.log.Warn("upload: frame set lookup failed",
				"storageLocationID", targetLoc.ID, "err", sanitizeForLog(err.Error()))
		}
		return "", false
	}
	for _, filePath := range paths {
		rel := s.targetRelativePath(targetLoc, filePath)
		if rel == "" {
			continue
		}
		if dir := filepath.ToSlash(filepath.Dir(rel)); path.Base(dir) == folder {
			return dir, true
		}
	}
	return "", false
}

func (s *Server) linkStagedFile(src, dst string) error {
	if s.linkUploadFile != nil {
		return s.linkUploadFile(src, dst)
	}
	return s.guard.Link(src, dst)
}

func (s *Server) renameStagedFileNoReplace(src, dst string) error {
	if s.renameNoReplace != nil {
		return s.renameNoReplace(src, dst)
	}
	return s.guard.RenameNoReplace(src, dst)
}

func (s *Server) copyStagedToDir(srcPart, targetDir string) (string, error) {
	srcFile, err := s.guard.OpenRead(srcPart)
	if err != nil {
		return "", fmt.Errorf("open staged file for cross-mount copy: %w", err)
	}
	defer func() { _ = srcFile.Close() }()

	dstFile, dstPart, err := s.createStagingPart(targetDir)
	if err != nil {
		return "", fmt.Errorf("create staged file in target directory: %w", err)
	}
	if _, err := io.Copy(dstFile, srcFile); err != nil {
		_ = dstFile.Close()
		_ = s.removeFile(dstPart)
		return "", fmt.Errorf("copy staged file to target directory: %w", err)
	}
	if err := dstFile.Sync(); err != nil {
		_ = dstFile.Close()
		_ = s.removeFile(dstPart)
		return "", fmt.Errorf("sync copied staged file: %w", err)
	}
	if err := dstFile.Close(); err != nil {
		_ = s.removeFile(dstPart)
		return "", fmt.Errorf("close copied staged file: %w", err)
	}
	return dstPart, nil
}

func (s *Server) copyStagedToTargetExcl(partPath, targetPath string) error {
	srcFile, err := s.guard.OpenRead(partPath)
	if err != nil {
		return fmt.Errorf("open staged file for exclusive copy: %w", err)
	}
	defer func() { _ = srcFile.Close() }()

	dstFile, err := s.guard.CreateExcl(targetPath, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dstFile, srcFile); err != nil {
		_ = dstFile.Close()
		_ = s.removeFile(targetPath)
		return fmt.Errorf("copy staged file to target path: %w", err)
	}
	if err := dstFile.Sync(); err != nil {
		_ = dstFile.Close()
		_ = s.removeFile(targetPath)
		return fmt.Errorf("sync target file: %w", err)
	}
	if err := dstFile.Close(); err != nil {
		_ = s.removeFile(targetPath)
		return fmt.Errorf("close target file: %w", err)
	}
	return nil
}

// placeStagedFile atomically claims targetPath without overwriting a concurrent
// writer: Guard.Link uses os.Link, which fails with os.ErrExist if targetPath
// appeared between Exists and Link. On cross-device links (EXDEV), it copies
// through a .part in targetPath's directory first; on filesystems without
// hard-link support (exFAT, some SMB/FUSE mounts), it falls back to
// Guard.RenameNoReplace (renameat2 with RENAME_NOREPLACE), and if that is
// unsupported by the filesystem or OS, to Guard.CreateExcl + copy.
func (s *Server) placeStagedFile(safeArchiveDir, partPath, targetPath, cleanRel string) (string, string, string, error) {
	targetFileName := filepath.Base(targetPath)
	ext := filepath.Ext(targetFileName)
	stem := strings.TrimSuffix(targetFileName, ext)
	baseDirRel := filepath.Dir(cleanRel)
	collisionCount := 0
	useRenameFallback := false
	useExclCopyFallback := false
	copiedToTargetDir := false

	for {
		exists, existsErr := s.guard.Exists(targetPath)
		if existsErr != nil {
			_ = s.removeFile(partPath)
			return "", "", "", fmt.Errorf("failed to check target path: %w", existsErr)
		}
		if exists {
			collisionCount++
			var advErr error
			cleanRel, targetPath, targetFileName, advErr = advanceCollisionPath(safeArchiveDir, baseDirRel, stem, ext, collisionCount)
			if advErr != nil {
				_ = s.removeFile(partPath)
				return "", "", "", advErr
			}
			continue
		}

		if !useRenameFallback && !useExclCopyFallback {
			linkErr := s.linkStagedFile(partPath, targetPath)
			if linkErr == nil {
				_ = s.removeFile(partPath)
				return cleanRel, targetPath, targetFileName, nil
			}
			if errors.Is(linkErr, os.ErrExist) {
				collisionCount++
				var advErr error
				cleanRel, targetPath, targetFileName, advErr = advanceCollisionPath(safeArchiveDir, baseDirRel, stem, ext, collisionCount)
				if advErr != nil {
					_ = s.removeFile(partPath)
					return "", "", "", advErr
				}
				continue
			}
			if errors.Is(linkErr, syscall.EXDEV) && !copiedToTargetDir {
				finalPart, copyErr := s.copyStagedToDir(partPath, filepath.Dir(targetPath))
				if copyErr != nil {
					_ = s.removeFile(partPath)
					return "", "", "", copyErr
				}
				_ = s.removeFile(partPath)
				partPath = finalPart
				copiedToTargetDir = true
				continue
			}
			if !isLinkUnsupportedErr(linkErr) {
				_ = s.removeFile(partPath)
				return "", "", "", fmt.Errorf("failed to place staged file: %w", linkErr)
			}
			useRenameFallback = true
		}

		if !useExclCopyFallback {
			renameErr := s.renameStagedFileNoReplace(partPath, targetPath)
			if renameErr == nil {
				return cleanRel, targetPath, targetFileName, nil
			}
			if errors.Is(renameErr, os.ErrExist) {
				collisionCount++
				var advErr error
				cleanRel, targetPath, targetFileName, advErr = advanceCollisionPath(safeArchiveDir, baseDirRel, stem, ext, collisionCount)
				if advErr != nil {
					_ = s.removeFile(partPath)
					return "", "", "", advErr
				}
				continue
			}
			if errors.Is(renameErr, syscall.EXDEV) && !copiedToTargetDir {
				finalPart, copyErr := s.copyStagedToDir(partPath, filepath.Dir(targetPath))
				if copyErr != nil {
					_ = s.removeFile(partPath)
					return "", "", "", copyErr
				}
				_ = s.removeFile(partPath)
				partPath = finalPart
				copiedToTargetDir = true
				continue
			}
			if !isRenameNoReplaceUnsupportedErr(renameErr) {
				_ = s.removeFile(partPath)
				return "", "", "", fmt.Errorf("failed to rename staged file: %w", renameErr)
			}
			useExclCopyFallback = true
		}

		copyErr := s.copyStagedToTargetExcl(partPath, targetPath)
		if copyErr == nil {
			_ = s.removeFile(partPath)
			return cleanRel, targetPath, targetFileName, nil
		}
		if errors.Is(copyErr, os.ErrExist) {
			collisionCount++
			var advErr error
			cleanRel, targetPath, targetFileName, advErr = advanceCollisionPath(safeArchiveDir, baseDirRel, stem, ext, collisionCount)
			if advErr != nil {
				_ = s.removeFile(partPath)
				return "", "", "", advErr
			}
			continue
		}
		_ = s.removeFile(partPath)
		return "", "", "", fmt.Errorf("failed to copy staged file: %w", copyErr)
	}
}

// fallbackCaptureTime dates a file with no EXIF capture time: the client's
// X-Capture-Timestamp, else a date in a known camera or messenger file name,
// else the upload time. The source is the probe.CaptureSource* value to
// record. A filename time is a wall-clock time labelled UTC here; the caller
// resolves its zone.
func fallbackCaptureTime(clientUnix int64, fileName string) (time.Time, string) {
	if clientUnix > 0 {
		return time.Unix(clientUnix, 0).UTC(), probe.CaptureSourceClient
	}
	if t, ok := naming.CaptureTimeFromFilename(fileName); ok {
		return t, probe.CaptureSourceFilename
	}
	return time.Unix(clock.Now().Unix(), 0).UTC(), probe.CaptureSourceUploadTime
}
