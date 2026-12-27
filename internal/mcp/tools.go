package mcp

import (
	"context"
	"fmt"
	"strings"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
)

// trashAssetIn is trash_asset's input. RemoveFromDevices omitted: the server's
// trash.removeFromDevicesDefault setting decides.
type trashAssetIn struct {
	ID                int64 `json:"id" jsonschema:"asset id"`
	RemoveFromDevices *bool `json:"removeFromDevices,omitempty" jsonschema:"also queue removal of the copy on each paired device that holds one; omit to use the server default"`
}

type idIn struct {
	ID int64 `json:"id" jsonschema:"asset id"`
}

// AssetParts are the names get_asset's include accepts: the result's
// top-level keys. locationSuggestion travels with location.
var AssetParts = []string{"asset", "metadata", "sync", "tags", "annotations", "location", "faces", "fields", "transcript"}

type getAssetIn struct {
	ID        int64    `json:"id" jsonschema:"asset id"`
	Include   []string `json:"include,omitempty" jsonschema:"parts to return besides asset: asset, metadata, sync, tags, annotations, location, faces, fields, transcript; omitted or empty means all"`
	FaceBoxes bool     `json:"faceBoxes,omitempty" jsonschema:"add seenBoxes to each entry of faces: where the face is in the frame at each seenMs time; no effect when include leaves faces out; default false"`
}

// GetTranscriptInput is get_transcript's input: the asset and an optional
// window and word detail.
type GetTranscriptInput struct {
	ID     int64  `json:"id" jsonschema:"asset id"`
	FromMs *int64 `json:"fromMs,omitempty" jsonschema:"only segments that end after this many milliseconds from the start; omitted means from the start"`
	ToMs   *int64 `json:"toMs,omitempty" jsonschema:"only segments that start before this many milliseconds from the start; omitted means to the end"`
	Words  bool   `json:"words,omitempty" jsonschema:"when true, each segment carries words: [{startMs, endMs, word}] when the transcript has word timestamps (transcribe.wordTimestamps)"`
}

type lineageIn struct {
	ID    int64 `json:"id" jsonschema:"asset id"`
	Depth int   `json:"depth,omitempty" jsonschema:"traversal depth from 1 to 5; omitted means 2"`
}

type reviewIn struct {
	Limit    int64 `json:"limit,omitempty" jsonschema:"page size from 1 to 500; omitted means 50"`
	BeforeID int64 `json:"beforeId,omitempty" jsonschema:"keyset cursor; omitted means the first page"`
}

type jobsIn struct {
	Kind  string `json:"kind,omitempty" jsonschema:"job kind filter; blank means every kind"`
	State string `json:"state,omitempty" jsonschema:"job state filter; blank means every state"`
}

type edgeIDIn struct {
	ID int64 `json:"id" jsonschema:"edge id"`
}

type createEdgeIn struct {
	SourceNodeID     int64  `json:"sourceNodeId" jsonschema:"parent asset id"`
	TargetNodeID     int64  `json:"targetNodeId" jsonschema:"child asset id"`
	RelationshipType string `json:"relationshipType" jsonschema:"DERIVED_FROM, FINAL_EXPORT, PROXY_OF, PROJECT_SIDECAR, DUPLICATE_OF, FRAME_OF, CAMERA_PAIR or USED_IN (clip to finished film)"`
}

type framesOut struct {
	MIMEType string      `json:"mimeType"`
	Frames   []FrameCell `json:"frames"`
}

type frameOut struct {
	MIMEType string `json:"mimeType"`
	Ms       int64  `json:"ms"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

type viewOut struct {
	Ready    bool   `json:"ready"`
	MIMEType string `json:"mimeType,omitempty"`
}

func tool(name, description string) *sdkmcp.Tool {
	return &sdkmcp.Tool{
		Name:        name,
		Description: description + untrustedNote,
		Annotations: &sdkmcp.ToolAnnotations{
			ReadOnlyHint: true,
			Title:        name,
		},
	}
}

func writeTool(name, description string) *sdkmcp.Tool {
	return &sdkmcp.Tool{
		Name:        name,
		Description: description + " Acts only on the explicit id arguments." + untrustedNote,
		Annotations: &sdkmcp.ToolAnnotations{
			ReadOnlyHint: false,
			Title:        name,
		},
	}
}

// smartLanguages describes what a smart query may be written in under the
// active smart search model, for the search_assets description.
func smartLanguages(model string) string {
	switch langs := smartsearch.Languages(model); {
	case model == "":
		return "in a language the configured model supports"
	case langs != "":
		return "active model " + model + ": " + langs
	default:
		return "active model " + model + ", a custom one: write in a language it supports"
	}
}

// registerTools adds every tool. model is the active smart search model,
// named in search_assets' description with its languages.
func registerTools(s *sdkmcp.Server, b Backend, model string) {
	sdkmcp.AddTool(s, tool("search_assets", "Search assets. Inputs match the asset list: q, smart, cameraMake, cameraModel, graphStatus, lifecycleState, storageLocationId, unlinkedOnly, includeCompanions, uploadedByUserId, sort, tag, location, person, capturedFrom, capturedTo, addedFrom, addedTo, minRating, label, undescribed, hasMetadataConflicts, editedNotExported, editOutdated, pick, origin, device, published, minQuality, minAltitude, maxAltitude, hdr, colorProfile, orientation, fps, mediaType, minDuration, maxDuration, limit, offset, compact. compact=true keeps the same envelope (assets, total) but returns much smaller rows holding only id, fileName, mediaType (photo, video, audio or other), cameraModel, capturedAtUnix, captureUtcOffsetMin, durationSeconds, width, height, fps, place, suggestedPlace, tags, qualityScore, colorProfile, previewNodeId, companionCount and any match object (smartMatch, personMatch, transcriptMatch, ocrMatch), omitting empty fields; recommended when browsing many results. includeCompanions=true includes companion files (.srt, .lrf, .xmp, .aac, additional frame-set stills, and camera RAW+JPEG pairs) folded under a live parent. undescribed keeps assets with no description from any source. hasMetadataConflicts keeps assets with conflicts between embedded and sidecar metadata. Archived and trashed assets are listed only when lifecycleState names ARCHIVED or TRASHED. q also matches keywords embedded in the files, spoken words once transcription has run, and on-screen text once OCR has run (results carry transcriptMatch {startMs, text} or ocrMatch {frameMs, text}; get_transcript has the whole transcript). q also matches folder names in the file's path, so a common word such as \"video\" can match every file under a video/ folder. person results carry personMatch {firstMs, lastMs, bestFrameMs, frames, seenMs, sampleStepMs}, when that person appears in the clip. seenMs lists every sampled time in milliseconds, ascending, at which the person was found; sampleStepMs is the spacing between sampled frames (omitted for a single sample or a still). They are samples: a gap between two times is unseen, not absent. smart is a semantic search by what the footage shows ("+smartLanguages(model)+", e.g. \"sunset at the beach\"); its results carry smartMatch {score, frameMs} and sort by relevance. sort=quality orders by quality score (0-100 from sharpness, exposure and faces; best first, unscored last) for culling a shoot; minQuality keeps assets scoring at least that. minAltitude and maxAltitude filter by DJI flight track max altitude in meters. hdr (pq, hlg or none), colorProfile (log, hlg or normal; log = any log profile needing a LUT) and fps (e.g. 29.97, matched at 2 decimals) filter videos by dynamic range, camera colour profile and frame rate. orientation (landscape, portrait or square) filters by displayed size after video rotation and EXIF orientation; assets with unknown size match none. mediaType accepts photo, video, audio, timelapse or panorama. minDuration and maxDuration are inclusive bounds in whole seconds and exclude assets without a duration. Each result carries capturedAtUnix (the instant) and, when known, captureUtcOffsetMin: the UTC offset in minutes of the local time at the place of the shot (add it to the instant to read the local wall clock). The location filter matches confirmed places only. place is the confirmed place; suggestedPlace (\"city, country\") appears on an asset with no location that has a pending suggestion: an unconfirmed inference from files shot nearby in time. Offset pagination, no cursor."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in SearchAssetsInput) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.SearchAssets(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			return textResult(countSummary(body, "assets", "asset", "assets", "search_assets")), body, nil
		})

	sdkmcp.AddTool(s, tool("group_assets", "Group the assets matching the search_assets filters (every filter except limit, offset and sort, including orientation: landscape, portrait or square, plus origin and device) and count each group; the cheap way to see when, where, with which cameras and with whom a period was shot before searching. groupBy is required: day (one group per calendar day, newest first, with place = the day's most common \"city, country\"), month or year (same buckets, coarser), place (one group per geocoded city), camera (one group per camera model) or person (one group per recognised person, key = person id; an asset showing several people counts in each, so counts add up to more than total; cannot be combined with smart). An asset with a recorded local capture offset (captureUtcOffsetMin) is bucketed by it, so a day, month or year key is that asset's local calendar date; tzOffsetMin (-840 to 840, omitted means 0 = UTC) applies only to assets without one. Each group is {key, label, count, place}; the group none holds assets with no value (no capture time, location, camera or named person) and comes last. At most 5000 groups; beyond that truncated is set and total is omitted (it is the sum of the returned groups only when complete). A group's key is not always a search_assets filter value: a camera key is a cameraModel; a person group's label is a person name (the key is the person id); a day group's place is \"city, country\", so pass only the city before the comma as location; a place key is countryCode/city (a repeated spelling of the same city gets a ~N suffix, e.g. TR/Izmir~2: strip it), so pass the city after the slash as location; a day, month or year key is a local calendar prefix (e.g. 2025-06-01) to extend to a full RFC 3339 instant (e.g. 2025-06-01T00:00:00Z) for capturedFrom/capturedTo, which are UTC instants, so widen the range by the zone's offset."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in GroupAssetsInput) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.GroupAssets(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			return textResult(groupSummary(body)), body, nil
		})

	sdkmcp.AddTool(s, tool("list_facets", "List asset filter values, including camera makes and models."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.ListFacets(ctx)
			if err != nil {
				return nil, nil, err
			}
			return textResult(countSummary(body, "cameraModels", "camera model", "camera models", "list_facets")), body, nil
		})

	sdkmcp.AddTool(s, tool("get_asset", "Fetch one asset: detail (capturedAtUnix is the instant; captureUtcOffsetMin, when present, is the UTC offset in minutes of the local time where it was shot), extracted metadata, sync status, tags, annotations and location. Tags and annotations include source (user, assistant, catalog, embedded, auto or lineage). location is null when unknown; its source is exif, dji_srt, lineage or user, and estimated is true when the point was inferred from the clips in estimatedFromNodeIds and confirmed, not measured or placed by hand. When location is null and a suggestion is pending, locationSuggestion {id, lat, lon, place} gives an unconfirmed inference from files shot nearby in time; it is not a confirmed place, and the location filter of search_assets does not match it. faces lists recognised people with the time range they appear in (milliseconds), when face recognition is on, and seenMs (every sampled time the face was found, ascending) and sampleStepMs (the spacing between sampled frames, omitted for a single sample or a still): samples, so a gap between two times is unseen, not absent. faceBoxes=true adds seenBoxes to each face that has seenMs: one [x1, y1, x2, y2] per seenMs time, in the same order, as fractions (0..1) of the picture as displayed (after rotation), e.g. to keep a person inside a vertical crop; positions between two samples are not interpolated. fields lists rating, pick, label, title, caption, creator and copyright: the effective value (user over catalog over assistant over the file's embedded value) and each source's value. transcript is an excerpt of the spoken words with its language and segment count (get_transcript has the whole transcript), or null when the asset has none. include limits the result to asset (always returned) plus the named parts: "+strings.Join(AssetParts, ", ")+" (locationSuggestion comes with location); a part not asked for is absent, not empty. Ask only for the parts you need to keep the result small."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in getAssetIn) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.GetAsset(ctx, in.ID, in.Include, in.FaceBoxes)
			if err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("asset %d", in.ID)), body, nil
		})

	sdkmcp.AddTool(s, tool("get_transcript", "Fetch one asset's spoken-word transcript: language, model, state (DONE, FAILED or SKIPPED) and time-coded segments (startMs, endMs, text). fromMs and toMs limit the segments returned to those overlapping that window (milliseconds from the start). words=true adds words: [{startMs, endMs, word}] to each segment, so a cut can start and end on a spoken word; the field is omitted when the transcript was made without word timestamps. A proxy can return its master's transcript, and a silent video can return its audio companion's transcript. sourceNodeId identifies the asset supplying the transcript. The tool returns an error when the transcript is unavailable. See search_assets' q, which also matches spoken words, and the transcriptMatch on its results."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in GetTranscriptInput) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.GetTranscript(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			n, _ := sliceLen(body, "segments")
			return textResult(counted(n, "segment", "segments")), body, nil
		})

	sdkmcp.AddTool(s, tool("find_similar", "Find live non-companion assets that look like this one (skips companions in companion_nodes and, for a set frame, its own set's first frame). mode perceptual (the default) ranks by perceptual-hash Hamming distance, nearest first; maxDistance is 0 to 64 (omitted means 12) and a source with no hash returns an empty list and reason no_perceptual_hash. mode semantic ranks by smart-search (CLIP) frame vectors, best frame-to-frame cosine first, with smartMatch {score, frameMs} on each asset; it also skips the source's proxies and masters, fails while smart search is off, and a source with no vectors returns an empty list and reason no_smart_vectors. limit is 1 to 100 (omitted means 20). mediaType (photo or video), capturedFrom, capturedTo and location narrow the candidates before ranking and limit, as in search_assets; a candidate with no capture time matches no capture range. Each asset also carries mediaType, capturedAtUnix, captureUtcOffsetMin, durationSeconds, width, height and location (lat, lon, source, countryCode, country, admin1, city, estimated, places), omitted when unknown."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in FindSimilarInput) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.FindSimilar(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			return textResult(countSummary(body, "assets", "asset", "assets", "find_similar")), body, nil
		})

	sdkmcp.AddTool(s, tool("find_moments", "Score every sampled frame of one clip against a smart query (what the footage shows, "+smartLanguages(model)+"), in time order: frames [{ms, score}], sampledFrames and durationSeconds. Frames are samples: the server embeds one frame per interval (smartSearch.frameIntervalSec, default 5 s) up to a per-clip cap (smartSearch.maxFramesPerClip, default 360), so a gap between two frames is unseen, not empty. Scores are cosine similarities and are not filtered by the search minimum score; read them relative to each other within the clip (the highest frames are the best matches, absolute values are not comparable across queries or models). A proxy scores as its master. An asset with no vectors yet returns an empty list and says it is not embedded yet. Fails while smart search is off or the ML service is unreachable."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in FindMomentsInput) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.FindMoments(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			return textResult(momentsSummary(body)), body, nil
		})

	sdkmcp.AddTool(s, tool("get_lineage", "Bounded lineage around one asset. depth is 1 to 5. The body is rootId, nodes and edges."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in lineageIn) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.GetLineage(ctx, in.ID, in.Depth)
			if err != nil {
				return nil, nil, err
			}
			nodes, _ := sliceLen(body, "nodes")
			edges, _ := sliceLen(body, "edges")
			return textResult(counted(nodes, "node", "nodes") + ", " + counted(edges, "edge", "edges")), body, nil
		})

	sdkmcp.AddTool(s, tool("view_asset", "Return the cached JPEG thumbnail for one asset. When the thumbnail has not been generated yet, the result is the text \"thumbnail not ready yet\" and is not an error."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in idIn) (*sdkmcp.CallToolResult, viewOut, error) {
			if err := requireRead(ctx); err != nil {
				return nil, viewOut{}, err
			}
			jpeg, ready, err := b.ViewAsset(ctx, in.ID)
			if err != nil {
				return nil, viewOut{}, err
			}
			if !ready {
				return textResult("thumbnail not ready yet"), viewOut{Ready: false}, nil
			}
			return &sdkmcp.CallToolResult{
				Content: []sdkmcp.Content{
					&sdkmcp.TextContent{Text: "jpeg thumbnail"},
					&sdkmcp.ImageContent{MIMEType: "image/jpeg", Data: jpeg},
				},
			}, viewOut{Ready: true, MIMEType: "image/jpeg"}, nil
		})

	sdkmcp.AddTool(s, tool("view_frames", "Return one JPEG contact sheet of video frames at chosen times, so you can pick in and out points by looking. Video assets only. Give timesMs (millisecond offsets), or fromMs, toMs and count for an evenly spread range with both ends included; with only id, 9 frames are spread over the clip. At most 12 frames per call; times are clamped to the clip, sorted and de-duplicated. The sheet is a grid of up to 4 columns, each cell at most 384 px on its long edge, with the frame's time (m:ss.s) drawn on a strip in the cell; the structured frames list gives each cell's index (row by row from the top left) and time in milliseconds. Log and HDR footage is shown with the same display transform as its thumbnail. The call can take several seconds, and fails when ffmpeg is unavailable."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in ViewFramesInput) (*sdkmcp.CallToolResult, framesOut, error) {
			if err := requireRead(ctx); err != nil {
				return nil, framesOut{}, err
			}
			res, err := b.ViewFrames(ctx, in)
			if err != nil {
				return nil, framesOut{}, err
			}
			return &sdkmcp.CallToolResult{
				Content: []sdkmcp.Content{
					&sdkmcp.TextContent{Text: framesSummary(res)},
					&sdkmcp.ImageContent{MIMEType: "image/jpeg", Data: res.JPEG},
				},
			}, framesOut{MIMEType: "image/jpeg", Frames: res.Frames}, nil
		})

	sdkmcp.AddTool(s, tool("get_frame", "Return one clean JPEG video frame at a chosen time, with nothing drawn on it, e.g. for a storyboard. Video assets only. ms is the millisecond offset, clamped to the clip. The picture's long edge is at most maxEdge (384, 640 or 1280; omitted means 640) and is never upscaled. The structured result gives mimeType, ms (the time the frame was read at; at the very end of a clip this is the last frame, slightly before the duration), width and height. Log and HDR footage is shown with the same display transform as its thumbnail. Use view_frames to compare several moments. The call can take several seconds, and fails when ffmpeg is unavailable."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in GetFrameInput) (*sdkmcp.CallToolResult, frameOut, error) {
			if err := requireRead(ctx); err != nil {
				return nil, frameOut{}, err
			}
			res, err := b.GetFrame(ctx, in)
			if err != nil {
				return nil, frameOut{}, err
			}
			return &sdkmcp.CallToolResult{
				Content: []sdkmcp.Content{
					&sdkmcp.TextContent{Text: fmt.Sprintf("frame at %d ms, %dx%d", res.Ms, res.Width, res.Height)},
					&sdkmcp.ImageContent{MIMEType: "image/jpeg", Data: res.JPEG},
				},
			}, frameOut{MIMEType: "image/jpeg", Ms: res.Ms, Width: res.Width, Height: res.Height}, nil
		})

	sdkmcp.AddTool(s, tool("list_review_queue", "List edges waiting for review, including confidence, tier, resolver, evidence and both endpoints' file names. beforeId is a keyset cursor."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in reviewIn) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.ListReviewQueue(ctx, in.Limit, in.BeforeID)
			if err != nil {
				return nil, nil, err
			}
			return textResult(countSummary(body, "entries", "review edge", "review edges", "list_review_queue")), body, nil
		})

	sdkmcp.AddTool(s, tool("list_jobs", "List scan jobs, optionally filtered by kind and state."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in jobsIn) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.ListJobs(ctx, in.Kind, in.State)
			if err != nil {
				return nil, nil, err
			}
			return textResult(countSummary(body, "jobs", "job", "jobs", "list_jobs")), body, nil
		})

	sdkmcp.AddTool(s, tool("get_scan_progress", "Recent scan jobs and their progress counters."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.GetScanProgress(ctx)
			if err != nil {
				return nil, nil, err
			}
			return textResult(countSummary(body, "jobs", "job", "jobs", "get_scan_progress")), body, nil
		})

	sdkmcp.AddTool(s, tool("storage_health", "Storage location health and agent scratch telemetry."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.StorageHealth(ctx)
			if err != nil {
				return nil, nil, err
			}
			return textResult("storage health"), body, nil
		})

	sdkmcp.AddTool(s, writeTool("confirm_edge", "Confirm one edge. The edge becomes CONFIRMED with review_source assistant, which is a weaker signal than a human confirm."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in edgeIDIn) (*sdkmcp.CallToolResult, any, error) {
			if err := requireReview(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.ConfirmEdge(ctx, in.ID)
			if err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("confirmed edge %d", in.ID)), body, nil
		})

	sdkmcp.AddTool(s, writeTool("reject_edge", "Reject one edge. The edge becomes REJECTED with review_source assistant."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in edgeIDIn) (*sdkmcp.CallToolResult, any, error) {
			if err := requireReview(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.RejectEdge(ctx, in.ID)
			if err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("rejected edge %d", in.ID)), body, nil
		})

	sdkmcp.AddTool(s, writeTool("reset_edge_review", "Return one CONFIRMED or REJECTED edge to NEEDS_REVIEW and clear its review source."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in edgeIDIn) (*sdkmcp.CallToolResult, any, error) {
			if err := requireReview(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.ResetEdgeReview(ctx, in.ID)
			if err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("reset edge %d", in.ID)), body, nil
		})

	sdkmcp.AddTool(s, writeTool("create_edge", "Create a manual edge between two assets. Uses the same validation as creating an edge in the web UI, and stamps review_source assistant."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in createEdgeIn) (*sdkmcp.CallToolResult, any, error) {
			if err := requireReview(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.CreateEdge(ctx, in.SourceNodeID, in.TargetNodeID, in.RelationshipType)
			if err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("created edge %d to %d", in.SourceNodeID, in.TargetNodeID)), body, nil
		})

	sdkmcp.AddTool(s, writeTool("trash_asset", "Move one asset to the trash. Linked exports are trashed with it. removeFromDevices also queues removal of the copy on each paired device."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in trashAssetIn) (*sdkmcp.CallToolResult, any, error) {
			if err := requireReview(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.TrashAsset(ctx, in.ID, in.RemoveFromDevices)
			if err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("trashed asset %d", in.ID)), body, nil
		})

	sdkmcp.AddTool(s, writeTool("restore_asset", "Restore one trashed or archived asset."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in idIn) (*sdkmcp.CallToolResult, any, error) {
			if err := requireReview(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.RestoreAsset(ctx, in.ID)
			if err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("restored asset %d", in.ID)), body, nil
		})

	sdkmcp.AddTool(s, writeTool("retry_sync", "Requeue failed remote sync rows for one asset."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in idIn) (*sdkmcp.CallToolResult, any, error) {
			if err := requireReview(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.RetrySync(ctx, in.ID)
			if err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("retried sync for asset %d", in.ID)), body, nil
		})

	sdkmcp.AddTool(s, tool("list_tags", "List tags with counts. Counts cover live assets only (not archived, trashed or superseded)."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.ListTags(ctx)
			if err != nil {
				return nil, nil, err
			}
			return textResult(countSummary(body, "tags", "tag", "tags", "list_tags")), body, nil
		})

	sdkmcp.AddTool(s, tool("list_people", "List recognised people and live asset counts. Pass a name to search_assets as person."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.ListPeople(ctx)
			if err != nil {
				return nil, nil, err
			}
			return textResult(countSummary(body, "people", "person", "people", "list_people")), body, nil
		})
	sdkmcp.AddTool(s, tool("list_collections", "List smart collections: saved asset searches the token owner made, plus every shared one. Each has id, name, the stored filter query (search_assets inputs), shared, ownerUserId and ownerName. No counts; get_collection_assets returns a total."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.ListCollections(ctx)
			if err != nil {
				return nil, nil, err
			}
			return textResult(countSummary(body, "collections", "collection", "collections", "list_collections")), body, nil
		})
	sdkmcp.AddTool(s, tool("get_collection_assets", "Run a smart collection's saved search now and return its assets and total, like search_assets. Inputs: id (see list_collections), sort, limit, offset. A saved smart prompt defaults to relevance order and requires smart search to be available. Offset pagination, no cursor."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in CollectionAssetsInput) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.GetCollectionAssets(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			return textResult(countSummary(body, "assets", "asset", "assets", "get_collection_assets")), body, nil
		})
	sdkmcp.AddTool(s, tool("list_locations", "List where assets were shot: countries, the most common cities and named places, each with a count of live assets. Pass a name or country code to search_assets as location."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ struct{}) (*sdkmcp.CallToolResult, any, error) {
			if err := requireRead(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.ListLocations(ctx)
			if err != nil {
				return nil, nil, err
			}
			return textResult(countSummary(body, "countries", "country", "countries", "list_locations") + ", " +
				countSummary(body, "cities", "city", "cities", "") + ", " +
				countSummary(body, "places", "place", "places", "")), body, nil
		})

	sdkmcp.AddTool(s, writeTool("tag_assets", "Add tags to assets. At most 100 ids, 100 tags and 1000 id-tag pairs. source is assistant. A tag a person already owns is left unchanged; a tag a person removed from an asset is not re-added and is reported as skipped."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in TagAssetsInput) (*sdkmcp.CallToolResult, any, error) {
			if err := requireEnrich(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.TagAssets(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			summary := countSummary(body, "tags", "tag", "tags", "tag_assets")
			if skipped, ok := sliceLen(body, "skipped"); ok && skipped > 0 {
				summary += ", " + counted(skipped, "tag", "tags") + " skipped"
			}
			return textResult(summary), body, nil
		})

	sdkmcp.AddTool(s, writeTool("untag_assets", "Remove assistant tags from assets. At most 100 ids, 100 tags and 1000 id-tag pairs. A user tag is not removed."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in TagAssetsInput) (*sdkmcp.CallToolResult, any, error) {
			if err := requireEnrich(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.UntagAssets(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			removed, _ := sliceLen(body, "removed")
			skipped, _ := sliceLen(body, "skipped")
			return textResult(counted(removed, "tag", "tags") + " removed, " + counted(skipped, "tag", "tags") + " skipped"), body, nil
		})

	sdkmcp.AddTool(s, writeTool("set_description", "Set the assistant description on one asset. Replaces the previous assistant description. A user description is left unchanged."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in SetDescriptionInput) (*sdkmcp.CallToolResult, any, error) {
			if err := requireEnrich(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.SetDescription(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			return textResult("description set"), body, nil
		})

	sdkmcp.AddTool(s, writeTool("suggest_face_name", "Suggest a name for an unnamed face group for human review. Use appearanceId or faceIndex for assets with multiple faces. If both are omitted, the asset must have exactly one face."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in SuggestFaceNameInput) (*sdkmcp.CallToolResult, any, error) {
			if err := requireReview(ctx); err != nil {
				return nil, nil, err
			}
			if err := b.SuggestFaceName(ctx, in); err != nil {
				return nil, nil, err
			}
			return textResult("suggestion recorded"), nil, nil
		})

	sdkmcp.AddTool(s, writeTool("set_note", "Set the assistant note on one asset, e.g. a remark on quality or content that is not a description. Replaces the previous assistant note. A user note is left unchanged."),
		func(ctx context.Context, _ *sdkmcp.CallToolRequest, in SetNoteInput) (*sdkmcp.CallToolResult, any, error) {
			if err := requireEnrich(ctx); err != nil {
				return nil, nil, err
			}
			body, err := b.SetNote(ctx, in)
			if err != nil {
				return nil, nil, err
			}
			return textResult("note set"), body, nil
		})
}

// momentsSummary is find_moments' text: the best frame, or that the asset
// is not embedded yet.
func momentsSummary(m Moments) string {
	if len(m.Frames) == 0 {
		return "not embedded yet: no frame vectors for this asset"
	}
	best := m.Frames[0]
	for _, f := range m.Frames[1:] {
		if f.Score > best.Score {
			best = f
		}
	}
	return fmt.Sprintf("%s; best frame at %d ms (score %.3f)", counted(len(m.Frames), "frame", "frames"), best.Ms, best.Score)
}

// framesSummary lists every cell's position (row and column, one-based) and
// time in milliseconds, so a reader of the text alone can map cells to times.
func framesSummary(res FramesResult) string {
	cols := max(res.Columns, 1)
	var sb strings.Builder
	fmt.Fprintf(&sb, "contact sheet of %s, %d columns; cells read left to right, top to bottom:", counted(len(res.Frames), "frame", "frames"), cols)
	for _, f := range res.Frames {
		fmt.Fprintf(&sb, "\n%d: row %d, column %d, %d ms", f.Index, f.Index/cols+1, f.Index%cols+1, f.Ms)
	}
	return sb.String()
}
