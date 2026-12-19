package graph

import "testing"

// A Pixel RAW+JPEG pair is DERIVED_FROM for every Tier-2 resolver, not only
// the filename-stem one, so a pair never carries two edge types.
func TestInferNodeRelationshipPixelPair(t *testing.T) {
	jpg := Node{FileName: "PXL_20260824_170617340.RAW-01.COVER.jpg", FileExt: ".jpg"}
	dng := Node{FileName: "PXL_20260824_170617340.RAW-02.ORIGINAL.dng", FileExt: ".dng"}
	if rel, ok := inferNodeRelationship(jpg, dng); rel != "DERIVED_FROM" || !ok {
		t.Fatalf("pixel pair = %q, %v; want DERIVED_FROM, true", rel, ok)
	}
	other := Node{FileName: "IMG_0001.jpg", FileExt: ".jpg"}
	rawOther := Node{FileName: "IMG_0001.dng", FileExt: ".dng"}
	if rel, ok := inferNodeRelationship(other, rawOther); rel != "FINAL_EXPORT" || ok {
		t.Fatalf("non-pixel pair = %q, %v; want FINAL_EXPORT, false", rel, ok)
	}
}
