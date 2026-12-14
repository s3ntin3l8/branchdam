package probe

import "strings"

// hdrToneMapFilters is the zscale/tonemap chain that maps HLG and PQ HDR
// signals down to SDR BT.709 for thumbnails and preview clips.
var hdrToneMapFilters = []string{
	"zscale=t=linear:npl=100",
	"format=gbrpf32le",
	"zscale=p=bt709",
	"tonemap=hable:desat=0",
	"zscale=t=bt709:m=bt709:r=tv",
	"format=yuv420p",
}

// DisplayTransform returns the -vf filter prefix for rendering a video with
// the given camera color profile (internal:color_profile) and container HDR
// classification (ffprobe:hdr) as SDR. Returns nil when no color transform is
// needed (including D-Log M without a configured LUT).
func DisplayTransform(profile, hdr, lutPath string) []string {
	if profile == ColorProfileDLogM {
		if lutPath == "" {
			return nil
		}
		return []string{"lut3d=file=" + escapeFilterValue(lutPath)}
	}
	if profile == ColorProfileHLG || hdr == HDRHLG || hdr == HDRPQ {
		out := make([]string, len(hdrToneMapFilters))
		copy(out, hdrToneMapFilters)
		return out
	}
	return nil
}

// escapeFilterValue escapes a filter option value (such as a file path) for
// ffmpeg's two-level filtergraph parser: first av_set_options_string (\, :, ')
// and then avfilter_graph_parse2 (\, ', ,, [, ], ;).
func escapeFilterValue(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `:`, `\:`)
	s = strings.ReplaceAll(s, `'`, `\'`)

	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	s = strings.ReplaceAll(s, `,`, `\,`)
	s = strings.ReplaceAll(s, `[`, `\[`)
	s = strings.ReplaceAll(s, `]`, `\]`)
	s = strings.ReplaceAll(s, `;`, `\;`)
	return s
}
