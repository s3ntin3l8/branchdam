package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// ContainerOrientationMetadataKey is the node_metadata key (source
// "internal") holding ExifResult.ContainerOrientation. The asset list's
// queries name it literally.
const ContainerOrientationMetadataKey = "internal:container_orientation"

// containerOrientation maps a HEIF container's irot and imir properties, as
// exiftool reports them, onto the equivalent EXIF orientation (1-8). It
// returns 0 when the container states neither.
//
// rotation is QuickTime:Rotation. ExifTool 12.86 and later name it ("Rotate
// 90 CW"); earlier releases print the raw irot angle in degrees, which HEIF
// counts anticlockwise. mirror is QuickTime:Mirroring ("Vertical" swaps top and
// bottom, "Horizontal" swaps left and right). HEIF (MIAF) applies the rotation
// first and the mirroring second.
func containerOrientation(rotation, mirror string) int {
	// turns is the number of clockwise quarter turns.
	turns, rotated := map[string]int{
		"Horizontal (normal)": 0, "0": 0,
		"Rotate 90 CW": 1, "270": 1,
		"Rotate 180": 2, "180": 2,
		"Rotate 270 CW": 3, "90": 3,
	}[rotation]
	switch mirror {
	case "Horizontal":
		return [4]int{2, 5, 4, 7}[turns]
	case "Vertical":
		return [4]int{4, 7, 2, 5}[turns]
	}
	if !rotated {
		return 0
	}
	return [4]int{1, 6, 3, 8}[turns]
}

// heifOrientation is ExifOrientation for a HEIC/HEIF file: the EXIF tag when
// the file has one, otherwise the container's rotation and mirroring. Only one
// of the two is ever returned, because a file carrying both (every iPhone
// photo) states the same turn twice.
func (p *Prober) heifOrientation(ctx context.Context, path string) (int, error) {
	// -j without -n keeps exiftool's names for the container tags; the "#"
	// suffix asks for the numeric EXIF value alone.
	response, err := p.readExiftool(ctx, []string{
		"-j", "-G", "-EXIF:Orientation#", "-QuickTime:Rotation", "-QuickTime:Mirroring", "--", path,
	})
	if err != nil {
		return 0, fmt.Errorf("probe: exiftool orientation %s: %w (stderr: %s)", path, err, response.stderr)
	}
	if response.status != 0 {
		return 0, fmt.Errorf("probe: exiftool orientation %s: exit status %d (stderr: %s)", path, response.status, response.stderr)
	}
	var rows []map[string]any
	if err := json.Unmarshal(response.stdout, &rows); err != nil || len(rows) == 0 {
		return 0, fmt.Errorf("probe: parse exiftool orientation output for %s", path)
	}
	if o := valOrientation(rows[0], "EXIF:Orientation"); o != 0 {
		return o, nil
	}
	return containerOrientation(
		strings.TrimSpace(valString(rows[0], "QuickTime:Rotation")),
		strings.TrimSpace(valString(rows[0], "QuickTime:Mirroring")),
	), nil
}
