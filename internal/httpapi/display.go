package httpapi

import (
	"encoding/json"
	"math"
	"strconv"

	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/probe"
)

// setDisplayMetadata fills dto's displayWidth, displayHeight and durationSec
// from the list queries' display_metadata column, a JSON object keyed
// "source/key" of node_metadata values. A video reads ffprobe's size and
// rotation, a still reads exiftool's size and orientation -- never a mix, as
// exiftool also stores a video's unrotated size. Anything unknown stays zero,
// which the DTO omits.
func setDisplayMetadata(dto *assetDTO, raw string) {
	var values map[string]string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return
	}
	// A missing or unparsable value reads as 0.
	num := func(source, key string) int {
		n, _ := strconv.Atoi(values[source+"/"+key])
		return n
	}

	isVideo := mediatype.IsVideo(dto.FileExt)
	var width, height, orientation, rotation int
	switch {
	case isVideo:
		width, height = num("ffprobe", "width"), num("ffprobe", "height")
		rotation = num("ffprobe", probe.FFProbeKeyRotation)
	case mediatype.IsImage(dto.FileExt):
		width, height = num("exiftool", "width"), num("exiftool", "height")
		orientation = num("exiftool", "EXIF:Orientation")
		if orientation == 0 {
			orientation = num("internal", probe.ContainerOrientationMetadataKey)
		}
	}
	if w, h, ok := probe.DisplaySize(width, height, orientation, rotation); ok {
		dto.DisplayWidth, dto.DisplayHeight = w, h
	}

	if isVideo || mediatype.IsAudio(dto.FileExt) {
		d, err := strconv.ParseFloat(values["ffprobe/duration_seconds"], 64)
		if err == nil && d > 0 && !math.IsInf(d, 0) {
			dto.DurationSec = d
		}
	}
}
