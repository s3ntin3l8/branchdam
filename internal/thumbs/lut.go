package thumbs

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/s3ntin3l8/branchdam/internal/probe"
)

const (
	// MaxLUTBytes is the maximum accepted size of an uploaded .cube LUT (4 MB).
	MaxLUTBytes = 4 << 20
	// MinLUT3DSize and MaxLUT3DSize bound the LUT_3D_SIZE cube dimension.
	MinLUT3DSize = 2
	MaxLUT3DSize = 65
)

// ErrInvalidLUT is returned by ValidateCubeLUT and SaveLUT when an uploaded
// .cube file fails validation.
var ErrInvalidLUT = errors.New("thumbs: invalid .cube LUT")

// LUTStatus describes the current state of a configurable display LUT profile.
type LUTStatus struct {
	Profile    string
	Label      string
	Configured bool
	FileName   string
	SizeBytes  int64
	UpdatedAt  int64
}

var lutProfiles = []struct {
	profile string
	label   string
}{
	{profile: probe.ColorProfileDLogM, label: "D-Log M"},
}

// SupportedLUTProfile reports whether profile is a configurable LUT profile
// and returns its human-readable label.
func SupportedLUTProfile(profile string) (string, bool) {
	for _, p := range lutProfiles {
		if p.profile == profile {
			return p.label, true
		}
	}
	return "", false
}

// ValidateCubeLUT validates that data is a text Adobe .cube 3D LUT within
// MaxLUTBytes, with LUT_3D_SIZE in [2, 65], exact N^3 RGB rows, and all
// values finite and within [DOMAIN_MIN, DOMAIN_MAX] (default [0, 1]).
func ValidateCubeLUT(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("%w: file is empty", ErrInvalidLUT)
	}
	if len(data) > MaxLUTBytes {
		return fmt.Errorf("%w: file exceeds %d bytes", ErrInvalidLUT, MaxLUTBytes)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return fmt.Errorf("%w: file must be UTF-8 text", ErrInvalidLUT)
	}

	var (
		hasSize   bool
		size      int
		rows      int
		domainMin = [3]float64{0, 0, 0}
		domainMax = [3]float64{1, 1, 1}
	)

	text := strings.TrimPrefix(string(data), "\uFEFF")
	for lineNo, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "TITLE":
			continue
		case "LUT_1D_SIZE":
			return fmt.Errorf("%w: 1D LUTs are not supported (expected LUT_3D_SIZE)", ErrInvalidLUT)
		case "LUT_3D_SIZE":
			if hasSize {
				return fmt.Errorf("%w: duplicate LUT_3D_SIZE on line %d", ErrInvalidLUT, lineNo+1)
			}
			if len(fields) != 2 {
				return fmt.Errorf("%w: invalid LUT_3D_SIZE on line %d", ErrInvalidLUT, lineNo+1)
			}
			n, err := strconv.Atoi(fields[1])
			if err != nil || n < MinLUT3DSize || n > MaxLUT3DSize {
				return fmt.Errorf("%w: LUT_3D_SIZE must be between %d and %d", ErrInvalidLUT, MinLUT3DSize, MaxLUT3DSize)
			}
			hasSize = true
			size = n
		case "DOMAIN_MIN":
			vals, err := parseTriple(fields[1:])
			if err != nil {
				return fmt.Errorf("%w: invalid DOMAIN_MIN on line %d", ErrInvalidLUT, lineNo+1)
			}
			domainMin = vals
		case "DOMAIN_MAX":
			vals, err := parseTriple(fields[1:])
			if err != nil {
				return fmt.Errorf("%w: invalid DOMAIN_MAX on line %d", ErrInvalidLUT, lineNo+1)
			}
			domainMax = vals
		case "LUT_3D_INPUT_RANGE":
			if len(fields) != 3 {
				return fmt.Errorf("%w: invalid LUT_3D_INPUT_RANGE on line %d", ErrInvalidLUT, lineNo+1)
			}
			minV, err1 := parseFiniteFloat(fields[1])
			maxV, err2 := parseFiniteFloat(fields[2])
			if err1 != nil || err2 != nil || !(minV < maxV) {
				return fmt.Errorf("%w: invalid LUT_3D_INPUT_RANGE on line %d", ErrInvalidLUT, lineNo+1)
			}
		default:
			if !hasSize {
				return fmt.Errorf("%w: unexpected entry %q before LUT_3D_SIZE on line %d", ErrInvalidLUT, fields[0], lineNo+1)
			}
			vals, err := parseTriple(fields)
			if err != nil {
				return fmt.Errorf("%w: invalid RGB row on line %d", ErrInvalidLUT, lineNo+1)
			}
			for i := range 3 {
				if !(domainMin[i] < domainMax[i]) {
					return fmt.Errorf("%w: DOMAIN_MIN must be less than DOMAIN_MAX", ErrInvalidLUT)
				}
				if vals[i] < domainMin[i] || vals[i] > domainMax[i] {
					return fmt.Errorf("%w: value %g out of range [%g, %g] on line %d", ErrInvalidLUT, vals[i], domainMin[i], domainMax[i], lineNo+1)
				}
			}
			rows++
		}
	}

	if !hasSize {
		return fmt.Errorf("%w: missing LUT_3D_SIZE", ErrInvalidLUT)
	}
	expected := size * size * size
	if rows != expected {
		return fmt.Errorf("%w: expected %d rows for LUT_3D_SIZE %d, got %d", ErrInvalidLUT, expected, size, rows)
	}
	return nil
}

func parseFiniteFloat(s string) (float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errors.New("invalid float")
	}
	return v, nil
}

func parseTriple(fields []string) ([3]float64, error) {
	var out [3]float64
	if len(fields) != 3 {
		return out, errors.New("expected 3 numbers")
	}
	for i := range 3 {
		v, err := parseFiniteFloat(fields[i])
		if err != nil {
			return out, err
		}
		out[i] = v
	}
	return out, nil
}

// normalizeCubeLUT strips any leading UTF-8 BOM, trims surrounding whitespace
// from directive keyword lines, and moves any LUT_3D_INPUT_RANGE directive
// that appears after LUT_3D_SIZE to immediately before LUT_3D_SIZE. FFmpeg's
// lut3d parser scans for keywords at the start of a line (so a BOM or leading
// whitespace breaks parsing) and only skips TITLE / DOMAIN_* after
// LUT_3D_SIZE (so a post-size LUT_3D_INPUT_RANGE, as written by DaVinci
// Resolve, is misparsed as an RGB row).
func normalizeCubeLUT(data []byte) []byte {
	stripped := bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	lines := strings.Split(string(stripped), "\n")
	sizeIdx := -1
	changed := false
	var postSizeRanges []int
	for i, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		fields := strings.Fields(trimmed)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		switch fields[0] {
		case "TITLE", "DOMAIN_MIN", "DOMAIN_MAX":
			if rawLine != trimmed {
				lines[i] = trimmed
				changed = true
			}
		case "LUT_3D_SIZE":
			if rawLine != trimmed {
				lines[i] = trimmed
				changed = true
			}
			if sizeIdx == -1 {
				sizeIdx = i
			}
		case "LUT_3D_INPUT_RANGE":
			if rawLine != trimmed {
				lines[i] = trimmed
				changed = true
			}
			if sizeIdx != -1 && i > sizeIdx {
				postSizeRanges = append(postSizeRanges, i)
			}
		}
	}
	if len(postSizeRanges) == 0 {
		if !changed {
			return stripped
		}
		return []byte(strings.Join(lines, "\n"))
	}
	skip := make(map[int]bool, len(postSizeRanges))
	for _, idx := range postSizeRanges {
		skip[idx] = true
	}
	out := make([]string, 0, len(lines))
	for i := 0; i < sizeIdx; i++ {
		out = append(out, lines[i])
	}
	for _, idx := range postSizeRanges {
		out = append(out, lines[idx])
	}
	for i := sizeIdx; i < len(lines); i++ {
		if skip[i] {
			continue
		}
		out = append(out, lines[i])
	}
	return []byte(strings.Join(out, "\n"))
}

// SetLUTDir sets the directory where uploaded display LUTs (<profile>.cube)
// are stored on the /data volume, and sweeps any stale temporary backup files
// left behind by an interrupted staged save or remove.
func (c *Cache) SetLUTDir(dir string) {
	c.lutDir = dir
	if dir == "" {
		return
	}
	for _, pattern := range []string{"*.bak", "*.tmp"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			continue
		}
		for _, m := range matches {
			if err := os.Remove(m); err != nil && !errors.Is(err, os.ErrNotExist) {
				slog.Warn("thumbs: remove stale LUT temp file", "path", m, "err", err)
			}
		}
	}
}

// LUTDir returns the configured LUT storage directory, or "" if unset.
func (c *Cache) LUTDir() string {
	return c.lutDir
}

func (c *Cache) lutPath(profile string) string {
	if c.lutDir == "" {
		return ""
	}
	if _, ok := SupportedLUTProfile(profile); !ok {
		return ""
	}
	p := filepath.Join(c.lutDir, profile+".cube")
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return p
}

// ListLUTs returns the status of every supported LUT profile.
func (c *Cache) ListLUTs() []LUTStatus {
	out := make([]LUTStatus, 0, len(lutProfiles))
	for _, p := range lutProfiles {
		st := LUTStatus{Profile: p.profile, Label: p.label}
		if c.lutDir != "" {
			fileName := p.profile + ".cube"
			if fi, err := os.Stat(filepath.Join(c.lutDir, fileName)); err == nil && fi.Mode().IsRegular() {
				st.Configured = true
				st.FileName = fileName
				st.SizeBytes = fi.Size()
				st.UpdatedAt = fi.ModTime().Unix()
			}
		}
		out = append(out, st)
	}
	return out
}

// StagedLUTChange represents an on-disk LUT change (save or remove) that can
// be finalized with Commit or reverted with Rollback if a subsequent database
// transaction fails.
type StagedLUTChange struct {
	Status     LUTStatus
	Replaced   bool
	dest       string
	backupPath string
	hasBackup  bool
	isRemove   bool
	done       bool
}

// Commit finalizes the staged LUT change by removing any temporary backup file.
func (s *StagedLUTChange) Commit() {
	if s == nil || s.done {
		return
	}
	s.done = true
	if s.backupPath != "" {
		if err := os.Remove(s.backupPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("thumbs: remove LUT backup on commit", "backup", s.backupPath, "err", err)
		}
	}
}

// Rollback reverts the staged LUT change, restoring the previous file (or
// removing a newly created one) so disk state matches a rolled-back DB tx.
func (s *StagedLUTChange) Rollback() {
	if s == nil || s.done {
		return
	}
	s.done = true
	if s.isRemove {
		if s.backupPath != "" {
			if err := os.Rename(s.backupPath, s.dest); err != nil {
				slog.Warn("thumbs: restore removed LUT backup on rollback", "backup", s.backupPath, "dest", s.dest, "err", err)
			}
		}
		return
	}
	if s.hasBackup {
		if err := os.Rename(s.backupPath, s.dest); err != nil {
			slog.Warn("thumbs: restore previous LUT backup on rollback", "backup", s.backupPath, "dest", s.dest, "err", err)
		}
		return
	}
	if err := os.Remove(s.dest); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("thumbs: remove staged LUT on rollback", "dest", s.dest, "err", err)
	}
}

// StageSaveLUT validates data and atomically moves it into place as
// <lutDir>/<profile>.cube while preserving any previous file so Rollback can
// restore it if a subsequent database transaction fails. Callers must invoke
// either Commit or Rollback on the returned handle.
func (c *Cache) StageSaveLUT(profile string, data []byte) (*StagedLUTChange, error) {
	label, ok := SupportedLUTProfile(profile)
	if !ok {
		return nil, fmt.Errorf("%w: unsupported profile %q", ErrInvalidLUT, profile)
	}
	if err := ValidateCubeLUT(data); err != nil {
		return nil, err
	}
	data = normalizeCubeLUT(data)
	if c.lutDir == "" {
		return nil, errors.New("thumbs: LUT directory is not configured")
	}
	if err := os.MkdirAll(c.lutDir, 0o755); err != nil {
		return nil, fmt.Errorf("thumbs: create LUT dir: %w", err)
	}
	fileName := profile + ".cube"
	dest := filepath.Join(c.lutDir, fileName)

	tmp, err := os.CreateTemp(c.lutDir, profile+".*.tmp")
	if err != nil {
		return nil, fmt.Errorf("thumbs: create temp LUT: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("thumbs: write temp LUT: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("thumbs: chmod temp LUT: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("thumbs: close temp LUT: %w", err)
	}

	var (
		backupPath string
		hasBackup  bool
		replaced   bool
	)
	if _, statErr := os.Stat(dest); statErr == nil {
		bak, bakErr := os.CreateTemp(c.lutDir, profile+".*.bak")
		if bakErr != nil {
			return nil, fmt.Errorf("thumbs: create backup LUT: %w", bakErr)
		}
		backupPath = bak.Name()
		_ = bak.Close()
		if err := os.Rename(dest, backupPath); err != nil {
			_ = os.Remove(backupPath)
			if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("thumbs: backup existing LUT: %w", err)
			}
			backupPath = ""
		} else {
			hasBackup = true
			replaced = true
		}
	}

	if err := os.Rename(tmpPath, dest); err != nil {
		if hasBackup {
			_ = os.Rename(backupPath, dest)
		}
		return nil, fmt.Errorf("thumbs: rename LUT into place: %w", err)
	}
	cleanupTmp = false

	fi, err := os.Stat(dest)
	if err != nil {
		if hasBackup {
			_ = os.Rename(backupPath, dest)
		} else {
			_ = os.Remove(dest)
		}
		return nil, fmt.Errorf("thumbs: stat saved LUT: %w", err)
	}
	return &StagedLUTChange{
		Status: LUTStatus{
			Profile:    profile,
			Label:      label,
			Configured: true,
			FileName:   fileName,
			SizeBytes:  fi.Size(),
			UpdatedAt:  fi.ModTime().Unix(),
		},
		Replaced:   replaced,
		dest:       dest,
		backupPath: backupPath,
		hasBackup:  hasBackup,
	}, nil
}

// SaveLUT validates and atomically stores data as <lutDir>/<profile>.cube.
// It returns the resulting LUTStatus and whether an existing LUT was replaced.
func (c *Cache) SaveLUT(profile string, data []byte) (LUTStatus, bool, error) {
	staged, err := c.StageSaveLUT(profile, data)
	if err != nil {
		return LUTStatus{}, false, err
	}
	staged.Commit()
	return staged.Status, staged.Replaced, nil
}

// StageRemoveLUT moves <lutDir>/<profile>.cube to a temporary backup so
// Rollback can restore it if a subsequent database transaction fails. Callers
// must invoke either Commit or Rollback when removed is true.
func (c *Cache) StageRemoveLUT(profile string) (*StagedLUTChange, bool, error) {
	if _, ok := SupportedLUTProfile(profile); !ok {
		return nil, false, fmt.Errorf("%w: unsupported profile %q", ErrInvalidLUT, profile)
	}
	if c.lutDir == "" {
		return nil, false, nil
	}
	dest := filepath.Join(c.lutDir, profile+".cube")
	if _, err := os.Stat(dest); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("thumbs: stat LUT: %w", err)
	}
	bak, err := os.CreateTemp(c.lutDir, profile+".*.bak")
	if err != nil {
		return nil, false, fmt.Errorf("thumbs: create backup LUT: %w", err)
	}
	backupPath := bak.Name()
	_ = bak.Close()
	if err := os.Rename(dest, backupPath); err != nil {
		_ = os.Remove(backupPath)
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("thumbs: remove LUT: %w", err)
	}
	return &StagedLUTChange{
		dest:       dest,
		backupPath: backupPath,
		hasBackup:  true,
		isRemove:   true,
	}, true, nil
}

// RemoveLUT deletes <lutDir>/<profile>.cube if present, returning whether a
// file was removed.
func (c *Cache) RemoveLUT(profile string) (bool, error) {
	staged, removed, err := c.StageRemoveLUT(profile)
	if err != nil || !removed {
		return removed, err
	}
	staged.Commit()
	return true, nil
}
