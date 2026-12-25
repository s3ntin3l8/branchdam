package probe

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/metadata"
)

// sidecarExt is the fixed extension of a standalone XMP sidecar file (issue
// #227, gap 1). Editors that write non-destructive edits to a sidecar
// rather than embedding them in the RAW (Luminar among them) always use
// this extension.
const sidecarExt = ".xmp"

// Two naming forms are in use for a standalone XMP sidecar next to a media
// file, and both must be found (issue #733):
//
//   - "<stem>.xmp"        "IMG_1.xmp"     next to "IMG_1.CR2" (Lightroom,
//     Luminar): the sidecar carries the media file's stem, so it is shared
//     by every media file in the directory with that stem.
//   - "<name>.<ext>.xmp"  "IMG_1.CR2.xmp" next to "IMG_1.CR2" (darktable
//     and others): the sidecar carries the media file's FULL name, so it
//     can only ever describe that one file.
//
// The second form is PREFERRED when both exist: it names exactly one media
// file, while the stem form cannot say which of several same-stem files an
// edit belongs to. Picking the unambiguous name first keeps a merge from
// applying one file's sidecar to a different file that merely shares its
// stem.

// stemSidecarPath returns the "<stem>.xmp" sidecar path for the media file
// at path: same directory, same stem (everything before path's own last
// extension, case preserved), ".xmp" extension. Deliberately NOT built from
// internal/naming.Stem -- that normalizes case and strips duplicate/role
// suffixes for graph-identity comparisons, which would silently break this
// on-disk lookup on a case-sensitive filesystem (a RAW named "DSC01234.ARW"
// would look for "dsc01234.xmp" instead of the sidecar an editor actually
// wrote, "DSC01234.xmp"). The result is derived only from path itself --
// never operator-supplied or accepted from external input -- which is what
// keeps this consistent with exiftoolArgs' fixed-argv allowlist property:
// the sidecar path fed to exiftoolArgs can never be attacker-controlled
// independent of the RAW's own already-trusted path.
func stemSidecarPath(path string) string {
	return strings.TrimSuffix(path, filepath.Ext(path)) + sidecarExt
}

// nameSidecarPath returns the "<name>.<ext>.xmp" sidecar path for the media
// file at path: the media file's full name plus ".xmp" ("IMG_1.CR2.xmp" for
// "IMG_1.CR2"). Derived only from path itself, like stemSidecarPath.
func nameSidecarPath(path string) string {
	return path + sidecarExt
}

// sidecarCandidates returns the sidecar paths that may apply to the media
// file at path, most preferred first: the unambiguous "<name>.<ext>.xmp"
// form, then the ambiguous "<stem>.xmp" form. A media file without an
// extension yields the same path for both forms, so the duplicate is
// collapsed.
func sidecarCandidates(path string) []string {
	name := nameSidecarPath(path)
	stem := stemSidecarPath(path)
	if name == stem {
		return []string{name}
	}
	return []string{name, stem}
}

// SidecarPath returns the XMP sidecar that applies to the media file at
// path: the first of the two naming forms (see sidecarCandidates) that
// exists on disk as a regular file, or "" when the media file has no
// sidecar next to it.
//
// The unambiguous "<name>.<ext>.xmp" form wins over the ambiguous
// "<stem>.xmp" form (see sidecarCandidates).
//
// Exported for internal/pipeline, which resolves the same relationship in
// reverse -- which media file does a given sidecar belong to? -- to refresh
// that media file's metadata when only the sidecar changed.
func SidecarPath(path string) string {
	for _, candidate := range sidecarCandidates(path) {
		if candidate == path {
			continue // a file is never its own sidecar
		}
		// os.Lstat, deliberately not os.Stat -- a symlink is rejected
		// outright rather than followed, so a sidecar path that is really a
		// symlink escape can't get read. (storage.Guard.CheckWrite's own
		// canonicalize step is the opposite mechanism -- it uses
		// filepath.EvalSymlinks to resolve a symlink to its real target
		// before checking that target, not to reject the symlink itself;
		// not the right comparison here.) Mode().IsRegular() rather than a
		// bare !IsDir() additionally rejects a FIFO planted at the sidecar
		// path, which would otherwise block exiftool's read until
		// probeTimeout fires on every scan of the RAW next to it.
		info, err := os.Lstat(candidate)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		return candidate
	}
	return ""
}

// NameSidecarPath is the "<name>.<ext>.xmp" path the sidecar write-back
// creates next to the media file at path: the unambiguous form (see
// SidecarPath), never shared with a sibling that has the same stem.
func NameSidecarPath(path string) string { return nameSidecarPath(path) }

// maxOwnedSidecarBytes bounds how much of a sidecar is read to look for the
// branchDAM write marker. A larger file is not one branchDAM wrote.
const maxOwnedSidecarBytes = 4 << 20

func ownedSidecar(path string) (metadata.Ownership, bool) {
	// A deliberate os.Open, not storage.Guard.OpenRead: probe cannot import
	// storage (import cycle), and this is a bounded read-only look at a
	// sidecar, like the exiftool read of the same file.
	f, err := os.Open(path)
	if err != nil {
		return metadata.Ownership{}, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxOwnedSidecarBytes+1))
	if err != nil || len(data) > maxOwnedSidecarBytes {
		return metadata.Ownership{}, false
	}
	return metadata.ParseOwnership(data)
}

// ownedFieldKeys are the exiftool keys a sidecar's owned field is read back
// under (the same keys internal/fields projects its embedded rows from).
var ownedFieldKeys = map[string]string{
	"rating": "XMP:Rating", "label": "XMP:Label", "title": "XMP:Title",
	"caption": "XMP:Description", "creator": "XMP:Creator", "copyright": "XMP:Rights",
}

// ownedRowKey flags a sidecar row that went through dropOwnedValues. It never
// reaches a result: mergeSidecarRow consumes it.
const ownedRowKey = "\x00branchdam:owned"

// ownedKeywordKeys are the keyword lists dropOwnedValues filters.
var ownedKeywordKeys = []string{"XMP:Subject", "XMP:HierarchicalSubject"}

// branchdamSidecarKeys are the provenance attributes of branchDAM's own
// namespace, which exiftool reports under generic XMP names.
var branchdamSidecarKeys = []string{
	"XMP:NodeId", "XMP:NodeUuid", "XMP:Marker", "XMP:WrittenAt",
	"XMP:OwnedFields", "XMP:OwnedTags", "XMP:ContentHash",
}

// dropOwnedValues removes from a verified branchDAM sidecar's row the values
// branchDAM itself put there -- the fields and keywords it owns -- so reading
// its own write back does not project them as embedded metadata (the
// feedback loop of issue #745). Anything else the document carries, such as a
// keyword or rating another tool merged in, stays and is ingested as usual.
//
// The shortened keyword lists must not replace the media file's own lists when
// merged, so the row is flagged (ownedRowKey) and mergeSidecarRow unions the
// two instead of overwriting.
func dropOwnedValues(row map[string]any, own metadata.Ownership) {
	row[ownedRowKey] = true
	for _, field := range own.Fields {
		if key := ownedFieldKeys[field]; key != "" {
			delete(row, key)
		}
	}
	for _, key := range ownedKeywordKeys {
		value, ok := row[key]
		if !ok {
			continue
		}
		var kept []any
		for _, word := range ParseKeywords(keywordsJSON(value)) {
			if !slices.Contains(own.Tags, word) {
				kept = append(kept, word)
			}
		}
		if len(kept) == 0 {
			delete(row, key)
		} else {
			row[key] = kept
		}
	}
	for _, key := range branchdamSidecarKeys {
		delete(row, key)
	}
}

// IsSidecarPath reports whether path names a standalone XMP sidecar file --
// the kind whose tags are merged over a media file's own (see SidecarPath).
// It is deliberately narrower than mediatype.IsSidecar, which also covers
// ".srt": a SubRip subtitle is a sidecar of a video, but no tool merges its
// text over the video's metadata.
func IsSidecarPath(path string) bool {
	return strings.EqualFold(filepath.Ext(path), sidecarExt)
}

// sidecarBookkeepingPrefixes are exiftool's own per-file plumbing groups --
// file size/mtime/permissions and exiftool's own version banner -- which
// describe the sidecar file itself, never something a sidecar merge should
// overwrite on the RAW's own result row.
var sidecarBookkeepingPrefixes = []string{"File:", "ExifTool:"}

// mergeSidecarRow overlays sidecar's tags onto row, mutating row in place.
// This mirrors exiftool's own -tagsFromFile precedence when no explicit tag
// list is given: "the same as specifying -all" -- every tag from the
// source (here, the sidecar) is copied into the destination's same-named
// tag, overwriting whatever was already there. row plays the role of the
// -tagsFromFile destination (the RAW's own read), sidecar plays the role of
// the source; sidecar values win for every tag present in both, and
// RAW-only tags (e.g. camera-embedded EXIF the sidecar never touches) are
// left untouched. Conflicts are recorded before the overlay. Flat keyword
// aliases in the embedded file are cleared when the sidecar replaces that
// list. Per-file bookkeeping groups (File:*, ExifTool:*) and the
// "SourceFile" key are never merged -- those describe the sidecar file
// itself, not metadata about the asset.
func mergeSidecarRow(row, sidecar map[string]any) map[string]MetadataConflict {
	if len(sidecar) == 0 {
		return nil
	}
	if _, owned := sidecar[ownedRowKey]; owned {
		// The sidecar's keyword lists lost the words branchDAM owns, so they
		// are partial: add them to the file's own keywords instead of letting
		// them replace (or conflict with) the list.
		for _, key := range ownedKeywordKeys {
			if _, ok := row[key]; ok {
				if _, ok := sidecar[key]; ok {
					sidecar[key] = unionKeywords(row[key], sidecar[key])
				}
			}
		}
	}
	conflicts := recordSidecarConflicts(row, sidecar)

	for k, v := range sidecar {
		if k == "SourceFile" || k == ownedRowKey {
			continue
		}
		bookkeeping := false
		for _, prefix := range sidecarBookkeepingPrefixes {
			if strings.HasPrefix(k, prefix) {
				bookkeeping = true
				break
			}
		}
		if bookkeeping {
			continue
		}
		row[k] = v
	}
	return conflicts
}

// unionKeywords returns the words of base followed by those of extra not
// already present, as an exiftool-style list.
func unionKeywords(base, extra any) any {
	var out []any
	seen := map[string]bool{}
	for _, v := range []any{base, extra} {
		if v == nil {
			continue
		}
		for _, word := range ParseKeywords(keywordsJSON(v)) {
			if !seen[word] {
				seen[word] = true
				out = append(out, word)
			}
		}
	}
	return out
}

// exiftoolWriteAllowlist is the closed set of tags the write path may emit.
// It bounds what exiftool can do when invoked for metadata inheritance --
// see TestExiftoolWriteArgsAllowlist. It is deliberately separate from the
// read path's persistence allowlist (exifRawAllowlist in internal/pipeline).

// WriteTags writes tags into the file at path in place, via exiftool. The
// caller is responsible for storage.Guard.CheckWrite BEFORE calling this --
// this method only shells out and never resolves storage tiers. Returns
// ErrToolUnavailable when exiftool is absent.
func (p *Prober) WriteTags(ctx context.Context, path string, tags map[string]string) error {
	if !p.HasExiftool() {
		return fmt.Errorf("%w: exiftool", ErrToolUnavailable)
	}
	args, err := exiftoolWriteArgs(tags, path)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, p.exiftoolPath, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("probe: exiftool write %s: %w (stderr: %s)", path, err, stderr.String())
	}
	return nil
}

// editSettingsKey is how exiftool reports LightCraft's lc:settings.
const editSettingsKey = "XMP:Settings"

// takeEditSettings removes the develop settings from a sidecar's row, so they
// are neither stored nor recorded as a metadata conflict, and returns the
// sidecar's mtime when they are not empty.
func takeEditSettings(row map[string]any, sidecar string) *int64 {
	value, ok := row[editSettingsKey]
	delete(row, editSettingsKey)
	if !ok || value == nil || strings.TrimSpace(fmt.Sprint(value)) == "" {
		return nil
	}
	info, err := os.Lstat(sidecar)
	if err != nil {
		return nil
	}
	at := info.ModTime().Unix()
	return &at
}
