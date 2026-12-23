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
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/naming"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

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
	if storage.HasTrashSegment(cleanRel) {
		return "", "", fmt.Errorf("%w: reserved directory", ErrInvalidPath)
	}
	targetPath = filepath.Join(safeArchiveDir, cleanRel)
	rel, err := filepath.Rel(safeArchiveDir, targetPath)
	if err != nil || !filepath.IsLocal(rel) {
		return "", "", ErrPathEscapes
	}
	return cleanRel, filepath.Join(safeArchiveDir, rel), nil
}

// validateUploadTarget is validateTargetPath that also refuses a target which
// reaches a reserved directory through a symlink. A target outside every
// location is not reported here; the Guard write that follows refuses it.
func (s *Server) validateUploadTarget(safeArchiveDir, relPath string) (cleanRel, targetPath string, err error) {
	cleanRel, targetPath, err = validateTargetPath(safeArchiveDir, relPath)
	if err == nil && s.guard.IsReserved(targetPath) {
		return "", "", fmt.Errorf("%w: reserved directory", ErrInvalidPath)
	}
	return cleanRel, targetPath, err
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
