package thumbs

import (
	"bytes"
	"errors"
	"fmt"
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

	text := string(data)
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

func parseTriple(fields []string) ([3]float64, error) {
	var out [3]float64
	if len(fields) != 3 {
		return out, errors.New("expected 3 numbers")
	}
	for i := range 3 {
		v, err := strconv.ParseFloat(fields[i], 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return out, errors.New("invalid float")
		}
		out[i] = v
	}
	return out, nil
}

// SetLUTDir sets the directory where uploaded display LUTs (<profile>.cube)
// are stored on the /data volume.
func (c *Cache) SetLUTDir(dir string) {
	c.lutDir = dir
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

// SaveLUT validates and atomically stores data as <lutDir>/<profile>.cube.
// It returns the resulting LUTStatus and whether an existing LUT was replaced.
func (c *Cache) SaveLUT(profile string, data []byte) (LUTStatus, bool, error) {
	label, ok := SupportedLUTProfile(profile)
	if !ok {
		return LUTStatus{}, false, fmt.Errorf("%w: unsupported profile %q", ErrInvalidLUT, profile)
	}
	if err := ValidateCubeLUT(data); err != nil {
		return LUTStatus{}, false, err
	}
	if c.lutDir == "" {
		return LUTStatus{}, false, errors.New("thumbs: LUT directory is not configured")
	}
	if err := os.MkdirAll(c.lutDir, 0o755); err != nil {
		return LUTStatus{}, false, fmt.Errorf("thumbs: create LUT dir: %w", err)
	}
	fileName := profile + ".cube"
	dest := filepath.Join(c.lutDir, fileName)
	_, statErr := os.Stat(dest)
	replaced := statErr == nil

	tmp, err := os.CreateTemp(c.lutDir, profile+".*.tmp")
	if err != nil {
		return LUTStatus{}, false, fmt.Errorf("thumbs: create temp LUT: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return LUTStatus{}, false, fmt.Errorf("thumbs: write temp LUT: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return LUTStatus{}, false, fmt.Errorf("thumbs: chmod temp LUT: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return LUTStatus{}, false, fmt.Errorf("thumbs: close temp LUT: %w", err)
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return LUTStatus{}, false, fmt.Errorf("thumbs: rename LUT into place: %w", err)
	}
	fi, err := os.Stat(dest)
	if err != nil {
		return LUTStatus{}, false, fmt.Errorf("thumbs: stat saved LUT: %w", err)
	}
	return LUTStatus{
		Profile:    profile,
		Label:      label,
		Configured: true,
		FileName:   fileName,
		SizeBytes:  fi.Size(),
		UpdatedAt:  fi.ModTime().Unix(),
	}, replaced, nil
}

// RemoveLUT deletes <lutDir>/<profile>.cube if present, returning whether a
// file was removed.
func (c *Cache) RemoveLUT(profile string) (bool, error) {
	if _, ok := SupportedLUTProfile(profile); !ok {
		return false, fmt.Errorf("%w: unsupported profile %q", ErrInvalidLUT, profile)
	}
	if c.lutDir == "" {
		return false, nil
	}
	err := os.Remove(filepath.Join(c.lutDir, profile+".cube"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("thumbs: remove LUT: %w", err)
	}
	return true, nil
}
