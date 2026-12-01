package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/indexer"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// sidecarOwnerFinder resolves an XMP sidecar to the media files whose
// probed metadata it feeds (issue #733): probe.Prober.Exif merges a sidecar
// over its media file's own tags, so when only the sidecar changes (a new
// rating or keywords written by Lightroom, Luminar or darktable) the media
// file must be re-probed even though its own bytes, size and mtime are
// unchanged.
//
// The "<stem>.xmp" form needs a directory listing, because the owner's
// extension (and its case: "IMG_1.CR2" vs "IMG_1.cr2") isn't known from the
// sidecar's name. Listings are cached per directory for the finder's
// lifetime, so a sweep that meets thousands of new sidecars in one
// directory (darktable's first import) lists it once, not once per
// sidecar. A finder is therefore scoped to one pass: the sweep's post-walk
// refresh, or one watch event.
type sidecarOwnerFinder struct {
	listings map[string][]os.DirEntry
}

func newSidecarOwnerFinder() *sidecarOwnerFinder {
	return &sidecarOwnerFinder{listings: make(map[string][]os.DirEntry)}
}

func (f *sidecarOwnerFinder) list(dir string) []os.DirEntry {
	if entries, ok := f.listings[dir]; ok {
		return entries
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		entries = nil // cached too: an unreadable directory stays unreadable for this pass
	}
	f.listings[dir] = entries
	return entries
}

// owners returns the media files the sidecar at sidecar applies to that
// are worth re-probing, as indexer.Records ready to be re-processed.
//
// It is the reverse of probe.SidecarPath, and deliberately defined by it: a
// candidate in the same directory -- "<name>.<ext>" for a "<name>.<ext>.xmp"
// sidecar, or any "<stem>.<ext>" for a "<stem>.xmp" one -- is an owner only
// when probe.SidecarPath(candidate) resolves back to this sidecar. So a
// "<stem>.xmp" edit does not re-probe a file that has its own, preferred
// "<name>.<ext>.xmp" next to it, which never reads the edited one anyway.
// The comparison ignores case: SidecarPath always builds a lowercase
// ".xmp", which a case-insensitive mount (SMB, macOS) resolves to an
// "IMG_1.XMP" on disk -- the name the event or walk then reports.
//
// Only recognized image (including camera RAW) and video files qualify,
// only regular files (os.Lstat, never os.Stat, so a symlink is skipped the
// same way indexer.Walk and the watcher skip one), and only files whose
// live ACTIVE node still matches their on-disk size and mtime
// (sweepUnchanged). That last filter is what keeps this refresh from
// hashing a media file that is new or still being copied in: such a file
// has no settled node yet, and its own watch event (after the watcher's
// settle check) or its own walk visit indexes it -- reading the sidecar as
// it does. A non-".xmp" path, an unreadable directory or no match yields
// nil; a missed refresh is healed by the next full scan, which re-probes
// every file.
func (f *sidecarOwnerFinder) owners(ctx context.Context, deps ScanDeps, sidecar string) []indexer.Record {
	if !probe.IsSidecarPath(sidecar) {
		return nil
	}
	sidecar = filepath.Clean(sidecar)
	dir := filepath.Dir(sidecar)
	stem := strings.TrimSuffix(filepath.Base(sidecar), filepath.Ext(sidecar))
	var owners []indexer.Record
	for _, entry := range f.list(dir) {
		name := entry.Name()
		ext := filepath.Ext(name)
		if !mediatype.IsImage(ext) && !mediatype.IsVideo(ext) {
			continue
		}
		// "<name>.<ext>" for "<name>.<ext>.xmp", or "<stem>.<ext>" for
		// "<stem>.xmp".
		if name != stem && strings.TrimSuffix(name, ext) != stem {
			continue
		}
		path := filepath.Join(dir, name)
		if !strings.EqualFold(probe.SidecarPath(path), sidecar) {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		rec := indexer.Record{Path: path, Size: info.Size(), ModTime: info.ModTime()}
		if _, unchanged := sweepUnchanged(ctx, deps, rec); !unchanged {
			continue
		}
		owners = append(owners, rec)
	}
	return owners
}
