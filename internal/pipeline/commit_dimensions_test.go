package pipeline

import "testing"

// The asset list reads these keys by name (display_metadata).
func TestExifMetadataImageSize(t *testing.T) {
	kv := exifMetadata(Result{ImageWidth: 6000, ImageHeight: 4000})
	if kv["width"] != "6000" || kv["height"] != "4000" {
		t.Errorf("width/height rows = %q/%q, want 6000/4000", kv["width"], kv["height"])
	}
	kv = exifMetadata(Result{ImageWidth: 6000})
	if _, ok := kv["width"]; ok {
		t.Errorf("half a size was stored: %v", kv)
	}
}
