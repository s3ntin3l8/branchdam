package probe

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// TestWriteTagsLargeMP4 proves an allowlisted tag can be written to an MP4
// whose 64-bit mdat is over 4 GiB, which exiftool refuses without
// LargeFileSupport. Not parallel: the rewrite copies ~4 GiB of real disk.
func TestWriteTagsLargeMP4(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping large-file write test under -short")
	}
	exiftool := requireTool(t, "exiftool")
	requireTool(t, "ffmpeg")

	dir := t.TempDir()
	const (
		mdatPayload = int64(1<<32) + 4096
		needFree    = uint64(10) << 30
	)
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		t.Skipf("cannot stat temp dir free space: %v", err)
	}
	if free := st.Bavail * uint64(st.Bsize); free < needFree {
		t.Skipf("temp dir has %d GiB free, need at least 10 GiB for the rewrite copy", free>>30)
	}

	small := makeFixtureMP4(t, dir)
	data, err := os.ReadFile(small)
	if err != nil {
		t.Fatal(err)
	}
	var ftyp, moov []byte
	for off := 0; off+8 <= len(data); {
		size := int(binary.BigEndian.Uint32(data[off:]))
		if size < 8 || off+size > len(data) {
			t.Fatalf("invalid fixture atom size %d at %d", size, off)
		}
		switch string(data[off+4 : off+8]) {
		case "ftyp":
			ftyp = data[off : off+size]
		case "moov":
			moov = data[off : off+size]
		}
		off += size
	}
	if ftyp == nil || moov == nil {
		t.Fatal("fixture MP4 lacks ftyp or moov")
	}

	path := filepath.Join(dir, "large.mp4")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	var hdr [16]byte
	binary.BigEndian.PutUint32(hdr[:4], 1)
	copy(hdr[4:8], "mdat")
	binary.BigEndian.PutUint64(hdr[8:], uint64(16+mdatPayload))
	pos := int64(len(ftyp))
	if _, err := f.Write(ftyp); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(hdr[:], pos); err != nil {
		t.Fatal(err)
	}
	moovOff := pos + 16 + mdatPayload
	if err := f.Truncate(moovOff); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(moov, moovOff); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	prober := &Prober{exiftoolPath: exiftool}
	ctx, cancel := context.WithTimeout(context.Background(), testutil.Timeout(t, 5*time.Minute))
	defer cancel()
	start := time.Now()
	if err := prober.WriteTags(ctx, path, map[string]string{"XMP-dc:Identifier": "uuid-large"}); err != nil {
		t.Fatalf("WriteTags on >4 GiB MP4: %v", err)
	}
	t.Logf("WriteTags took %v", time.Since(start))

	res, err := prober.Exif(ctx, path)
	if err != nil {
		t.Fatalf("Exif: %v", err)
	}
	if got := res.Raw["XMP:Identifier"]; got != "uuid-large" {
		t.Errorf("XMP:Identifier = %q, want uuid-large", got)
	}
}
