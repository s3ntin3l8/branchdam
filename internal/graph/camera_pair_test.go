package graph

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// stemEdgeType seeds a RAW and a JPEG sharing a stem and returns the type of
// the single filename_stem edge between them, resolving the JPEG as the child
// (rawFirst false) or the RAW (rawFirst true: the JPEG is the stored candidate).
func stemEdgeType(t *testing.T, raw, jpg nodeFixture, rawFirst bool) string {
	t.Helper()
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database)
	rawRow := seedNode(t, database, loc, raw)
	jpgRow := seedNode(t, database, loc, jpg)
	engine := NewEngine(database, nil, FilenameStemResolver{})
	first, second := jpgRow, rawRow
	if rawFirst {
		first, second = rawRow, jpgRow
	}
	var typ string
	for _, n := range []Node{ToNode(first), ToNode(second)} {
		edges, _, err := engine.ResolveAndCommit(ctx, n)
		if err != nil {
			t.Fatalf("resolve %s: %v", n.FileName, err)
		}
		for _, e := range edges {
			if e.SourceNodeID != rawRow.ID || e.TargetNodeID != jpgRow.ID {
				t.Errorf("edge %d->%d, want RAW %d -> JPEG %d", e.SourceNodeID, e.TargetNodeID, rawRow.ID, jpgRow.ID)
			}
			typ = e.RelationshipType
		}
	}
	return typ
}

func pairFixtures(dir string) (raw, jpg nodeFixture) {
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	raw = nodeFixture{Path: filepath.Join(dir, "A7R07316.ARW"), FileName: "A7R07316.ARW", FileExt: "arw", CameraModel: "ILCE-7RM5", CapturedAt: &at}
	jpg = nodeFixture{Path: filepath.Join(dir, "A7R07316.JPG"), FileName: "A7R07316.JPG", FileExt: "jpg", CameraModel: "ILCE-7RM5", CapturedAt: &at}
	return raw, jpg
}

func TestFilenameStemTypesInCameraPair(t *testing.T) {
	for _, rawFirst := range []bool{false, true} {
		raw, jpg := pairFixtures(t.TempDir())
		if got := stemEdgeType(t, raw, jpg, rawFirst); got != "CAMERA_PAIR" {
			t.Errorf("Sony ARW+JPG (rawFirst=%v) = %q, want CAMERA_PAIR", rawFirst, got)
		}
	}
}

func TestFilenameStemKeepsExportTypeWhenNotACameraPair(t *testing.T) {
	later := time.Date(2026, 5, 1, 12, 0, 2, 0, time.UTC)
	cases := map[string]func(raw, jpg *nodeFixture){
		"editor CreatorTool":   func(_, jpg *nodeFixture) { jpg.CreatorTool = "Adobe Lightroom 13.2" },
		"editor Software":      func(_, jpg *nodeFixture) { jpg.Software = "Adobe Photoshop 25" },
		"different model":      func(_, jpg *nodeFixture) { jpg.CameraModel = "ILCE-7M4" },
		"no model":             func(raw, jpg *nodeFixture) { raw.CameraModel, jpg.CameraModel = "", "" },
		"more than one second": func(_, jpg *nodeFixture) { jpg.CapturedAt = &later },
	}
	for name, mutate := range cases {
		for _, rawFirst := range []bool{false, true} {
			raw, jpg := pairFixtures(t.TempDir())
			mutate(&raw, &jpg)
			if got := stemEdgeType(t, raw, jpg, rawFirst); got != "FINAL_EXPORT" {
				t.Errorf("%s (rawFirst=%v) = %q, want FINAL_EXPORT", name, rawFirst, got)
			}
		}
	}
}

func TestCameraPairNeedsTheSameDirectory(t *testing.T) {
	raw, jpg := pairFixtures(t.TempDir())
	if rel, ok := inferNodeRelationship(ToNodeFixture(jpg), ToNodeFixture(raw)); rel != "CAMERA_PAIR" || !ok {
		t.Fatalf("same directory = %q, %v; want CAMERA_PAIR, true", rel, ok)
	}
	jpg.Path = filepath.Join(t.TempDir(), "A7R07316.JPG")
	if rel, ok := inferNodeRelationship(ToNodeFixture(jpg), ToNodeFixture(raw)); rel != "FINAL_EXPORT" || ok {
		t.Fatalf("other directory = %q, %v; want FINAL_EXPORT, false", rel, ok)
	}
}

// A Pixel's RAW+JPEG pair satisfies the general rule; no Pixel special case.
func TestInferNodeRelationshipPixelPair(t *testing.T) {
	at := time.Date(2026, 8, 24, 17, 6, 17, 0, time.UTC)
	jpg := Node{FileName: "PXL_20260824_170617340.RAW-01.MP.COVER.jpg", FileExt: ".jpg", FilePath: "/a/PXL_20260824_170617340.RAW-01.MP.COVER.jpg", CameraModel: "Pixel 9", CapturedAt: &at}
	dng := Node{FileName: "PXL_20260824_170617340.RAW-02.ORIGINAL.dng", FileExt: ".dng", FilePath: "/a/PXL_20260824_170617340.RAW-02.ORIGINAL.dng", CameraModel: "Pixel 9", CapturedAt: &at}
	if rel, ok := inferNodeRelationship(jpg, dng); rel != "CAMERA_PAIR" || !ok {
		t.Fatalf("pixel pair = %q, %v; want CAMERA_PAIR, true", rel, ok)
	}
}

// ToNodeFixture is the Node a fixture would resolve to, without a database.
func ToNodeFixture(f nodeFixture) Node {
	return Node{FilePath: f.Path, FileName: f.FileName, FileExt: "." + f.FileExt, CameraModel: f.CameraModel,
		CapturedAt: f.CapturedAt, Software: f.Software, CreatorTool: f.CreatorTool}
}

// A RAW+HEIC/HEIF pair is a camera pair too, oriented RAW -> still whichever
// file resolves first.
func TestFilenameStemTypesHeicPairInCameraPair(t *testing.T) {
	for _, rawExt := range []string{"arw", "dng"} {
		for _, stillExt := range []string{"heic", "heif"} {
			for _, rawFirst := range []bool{false, true} {
				raw, still := pairFixtures(t.TempDir())
				raw.FileName, raw.FileExt = "IMG_1234."+rawExt, rawExt
				raw.Path = filepath.Join(filepath.Dir(raw.Path), raw.FileName)
				still.FileName, still.FileExt = "IMG_1234."+stillExt, stillExt
				still.Path = filepath.Join(filepath.Dir(still.Path), still.FileName)
				if got := stemEdgeType(t, raw, still, rawFirst); got != "CAMERA_PAIR" {
					t.Errorf("%s+%s (rawFirst=%v) = %q, want CAMERA_PAIR", rawExt, stillExt, rawFirst, got)
				}
			}
		}
	}
}
