package probe

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MetadataConflict contains the values from the two sources before merging.
type MetadataConflict struct {
	Embedded string
	Sidecar  string
}

// ConflictMetadataPrefix marks the stored embedded value. The sidecar value
// has a companion row so callers can read source values even when the fields
// were reported under different ExifTool tag names.
const (
	ConflictMetadataPrefix = "internal:conflict:"
	ConflictSidecarPrefix  = "internal:conflict-sidecar:"
)

// recordSidecarConflicts also clears keyword tags the overlay replaces
// through an alias, keeping unrelated keyword lists in the result.
func recordSidecarConflicts(embedded, sidecar map[string]any) map[string]MetadataConflict {
	var conflicts map[string]MetadataConflict
	record := func(key, a, b string) {
		if a == "" || b == "" || a == b {
			return
		}
		if conflicts == nil {
			conflicts = make(map[string]MetadataConflict)
		}
		conflicts[key] = MetadataConflict{Embedded: a, Sidecar: b}
	}
	for key, tags := range map[string][]string{
		"rating":      {"XMP:Rating", "EXIF:Rating"},
		"label":       {"XMP:Label"},
		"title":       {"XMP:Title", "IPTC:ObjectName"},
		"description": {"XMP:Description", "IPTC:Caption-Abstract", "EXIF:ImageDescription"},
	} {
		record(key, firstMetadataValue(embedded, tags), firstMetadataValue(sidecar, tags))
	}
	fromFile, fromSidecar := mergeConflictingKeywords(embedded, sidecar)
	record("keywords", fromFile, fromSidecar)
	fromFile, fromSidecar = conflictCaptureTimes(embedded, sidecar)
	record("captureTime", fromFile, fromSidecar)
	record("gps", conflictGPSValue(embedded), conflictGPSValue(sidecar))
	return conflicts
}

func firstMetadataValue(row map[string]any, keys []string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(valString(row, key)); value != "" {
			return value
		}
	}
	return ""
}

// Flat keywords can be written under XMP or IPTC. A hierarchical
// keyword list is independent and can coexist with either one.
func mergeConflictingKeywords(embedded, sidecar map[string]any) (string, string) {
	var fromFile, fromSidecar []string
	for _, keys := range [][]string{{"XMP:Subject", "IPTC:Keywords"}, {"XMP:HierarchicalSubject"}} {
		fileWords := keywordSet(embedded, keys)
		sidecarWords := keywordSet(sidecar, keys)
		if len(fileWords) == 0 || len(sidecarWords) == 0 || slices.Equal(fileWords, sidecarWords) {
			continue
		}
		fromFile = append(fromFile, fileWords...)
		fromSidecar = append(fromSidecar, sidecarWords...)
		for _, key := range keys {
			delete(embedded, key)
		}
	}
	return conflictKeywordValue(fromFile), conflictKeywordValue(fromSidecar)
}

func keywordSet(row map[string]any, keys []string) []string {
	var words []string
	for _, key := range keys {
		if value, ok := row[key]; ok {
			words = append(words, ParseKeywords(keywordsJSON(value))...)
		}
	}
	slices.Sort(words)
	return slices.Compact(words)
}

func conflictKeywordValue(words []string) string {
	if len(words) == 0 {
		return ""
	}
	value, _ := json.Marshal(words)
	return string(value)
}

func conflictCaptureTimes(embedded, sidecar map[string]any) (string, string) {
	fileTime, fileSource := capturedAt(embedded)
	sidecarTime, sidecarSource := capturedAt(sidecar)
	if fileTime == nil || sidecarTime == nil {
		return "", ""
	}
	// A zone-less timestamp can only be compared by its recorded wall time.
	if fileSource == CaptureSourceExifLocal || sidecarSource == CaptureSourceExifLocal {
		const wallTimeLayout = "2006-01-02T15:04:05.999999999"
		return fileTime.Format(wallTimeLayout), sidecarTime.Format(wallTimeLayout)
	}
	return fileTime.UTC().Format(time.RFC3339Nano), sidecarTime.UTC().Format(time.RFC3339Nano)
}

// A standalone XMP with GPS usually reports coordinates in the XMP group.
// A media file typically supplies signed coordinates in the Composite group.
func conflictGPS(row map[string]any) (lat, lon *float64) {
	for _, group := range []string{"Composite:", "XMP:"} {
		lat, lon = valFloatPtr(row, group+"GPSLatitude"), valFloatPtr(row, group+"GPSLongitude")
		if lat != nil && lon != nil {
			return lat, lon
		}
	}
	return nil, nil
}

func conflictGPSValue(row map[string]any) string {
	lat, lon := conflictGPS(row)
	if lat == nil || lon == nil {
		return ""
	}
	return strconv.FormatFloat(*lat, 'f', -1, 64) + ", " + strconv.FormatFloat(*lon, 'f', -1, 64)
}
