package settings

import (
	"fmt"
	"path/filepath"
	"slices"
)

// oneOf rejects any string value not in allowed -- used for enum-shaped
// config fields (workers.fullHashPolicy, logLevel) that internal/config
// itself never validates (see internal/config's doc comment: config.Load
// performs no validation at all).
func oneOf(allowed ...string) func(any) error {
	return func(v any) error {
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("must be a string")
		}
		if !slices.Contains(allowed, s) {
			return fmt.Errorf("must be one of %v", allowed)
		}
		return nil
	}
}

func nonNegativeInt(v any) error {
	i, ok := v.(int)
	if !ok {
		return fmt.Errorf("must be an integer")
	}
	if i < 0 {
		return fmt.Errorf("must be >= 0")
	}
	return nil
}

func previewClipWorkers(v any) error {
	i, ok := v.(int)
	if !ok {
		return fmt.Errorf("must be an integer")
	}
	if i < 1 || i > 4 {
		return fmt.Errorf("must be between 1 and 4")
	}
	return nil
}

// summaryConcurrency accepts 1-8 transcripts summarised at once.
func summaryConcurrency(v any) error {
	i, ok := v.(int)
	if !ok {
		return fmt.Errorf("must be an integer")
	}
	if i < 1 || i > 8 {
		return fmt.Errorf("must be between 1 and 8")
	}
	return nil
}

func positiveInt(v any) error {
	i, ok := v.(int)
	if !ok {
		return fmt.Errorf("must be an integer")
	}
	if i <= 0 {
		return fmt.Errorf("must be > 0")
	}
	return nil
}

// absolutePath mirrors the constraint internal/config's doc comments state
// for database.path/thumbnails.cacheDir but config.Load never enforces.
func absolutePath(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if !filepath.IsAbs(s) {
		return fmt.Errorf("must be an absolute path")
	}
	return nil
}

// thumbnailMaxEdge accepts 0 (the default, thumbs.DefaultMaxEdgePx) or a
// longest edge between 256 and 2048 pixels.
func thumbnailMaxEdge(v any) error {
	n, ok := v.(int)
	if !ok {
		return fmt.Errorf("must be an integer")
	}
	if n != 0 && (n < 256 || n > 2048) {
		return fmt.Errorf("must be 0 (default) or between 256 and 2048")
	}
	return nil
}

// validateRowHeight accepts the asset grid's slider positions (web/src/lib/assetView.ts).
func validateRowHeight(v any) error {
	n, ok := v.(int)
	if !ok || n < 100 || n > 400 || n%20 != 0 {
		return fmt.Errorf("must be between 100 and 400 in steps of 20")
	}
	return nil
}
