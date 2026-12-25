package settings

import (
	"fmt"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/immich"
)

var facesFields = []Field{
	{
		Key:      "faces.enabled",
		Type:     KindBool,
		Label:    "Enable Face Recognition",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Detect and recognise faces in original footage (not proxies or exports). Off by default: face fingerprints are biometric data. They stay on this server and never appear in an API response.",
	},
	{
		Key:      "faces.mlUrl",
		Type:     KindString,
		Label:    "Machine-Learning URL",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.MLURL },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.MLURL = v.(string); return nil },
		Validate: validateFacesMLURL,
		Editable: true,
		Doc:      "Immich ML URL, used by faces and smart search: the base URL of an immich-machine-learning service, e.g. http://immich-machine-learning:3003. It receives sampled frames without authentication: keep it on the internal network.",
	},
	{
		Key:      "faces.model",
		Type:     KindString,
		Label:    "Model",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.Model },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.Model = v.(string); return nil },
		Validate: validateFacesModel,
		Editable: true,
		Doc:      "Facial-recognition model name the service runs (Immich's default is buffalo_l). Fingerprints of two models are not comparable: to switch, delete all face data first, or scanning stops.",
	},
	{
		Key:      "faces.minScorePercent",
		Type:     KindInt,
		Label:    "Minimum Detection Score",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.MinScorePercent },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.MinScorePercent = v.(int); return nil },
		Validate: percentInt,
		Editable: true,
		Doc:      "Minimum face-detection confidence in percent (1-99).",
	},
	{
		Key:      "faces.autoAssignPercent",
		Type:     KindInt,
		Label:    "Auto-Assign Similarity",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.AutoAssignPercent },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.AutoAssignPercent = v.(int); return nil },
		Validate: percentInt,
		Editable: true,
		Doc:      "Similarity in percent (1-99) at or above which a face is tagged with a named person without review. Lower values tag more and make more mistakes.",
	},
	{
		Key:      "faces.frameIntervalSec",
		Type:     KindInt,
		Label:    "Video Frame Interval",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.FrameIntervalSec },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.FrameIntervalSec = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Seconds between sampled video frames. Changing it rescans existing videos in the background; their current faces stay until the rescan replaces them, and faces you assigned are kept while the rescan still finds them.",
	},
	{
		Key:      "faces.maxFramesPerClip",
		Type:     KindInt,
		Label:    "Max Frames per Clip",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.MaxFramesPerClip },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.MaxFramesPerClip = v.(int); return nil },
		Validate: framesPerClipInt,
		Editable: true,
		Doc:      "Upper bound (1-200) on frames sampled from one video; longer clips are sampled evenly. Changing it rescans existing videos in the background; their current faces stay until the rescan replaces them, and faces you assigned are kept while the rescan still finds them.",
	},
	{
		Key:      "faces.frameMaxPx",
		Type:     KindInt,
		Label:    "Frame Size",
		Group:    "Faces",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Faces.FrameMaxPx },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.FrameMaxPx = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Longest edge in pixels frames are scaled to before detection.",
	},
	{
		Key:      "faces.concurrency",
		Type:     KindInt,
		Label:    "Concurrency",
		Group:    "Faces",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Faces.Concurrency },
		Set:      func(cfg *config.Config, v any) error { cfg.Faces.Concurrency = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Assets sampled and detected at once.",
	},
}

var smartSearchFields = []Field{
	{
		Key:      "smartSearch.enabled",
		Type:     KindBool,
		Label:    "Enable Smart Search",
		Group:    "Smart search",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Search footage by what it shows (\"red car on a bridge\"): sampled frames of masters and exports are embedded with a CLIP model by the Immich ML service at faces.mlUrl. Off by default; the vectors stay on this server.",
	},
	{
		Key:      "smartSearch.model",
		Type:     KindString,
		Label:    "CLIP Model",
		Group:    "Smart search",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.Model },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.Model = v.(string); return nil },
		Validate: validateFacesModel,
		Editable: true,
		Doc:      "CLIP model name the service runs. ViT-B-32__openai (default) understands English only; XLM-Roberta-Large-Vit-B-16Plus understands German, English and many more languages but needs about 2 GB of RAM in the service. Changing it drops the stored vectors from search and re-indexes everything.",
	},
	{
		Key:      "smartSearch.minScorePercent",
		Type:     KindInt,
		Label:    "Minimum Match Score",
		Group:    "Smart search",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.MinScorePercent },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.MinScorePercent = v.(int); return nil },
		Validate: percentInt,
		Editable: true,
		Doc:      "Minimum text-to-frame similarity in percent (1-99) for an asset to match. A good match scores about 20-35; lower values return more, weaker results.",
	},
	{
		Key:      "smartSearch.maxResults",
		Type:     KindInt,
		Label:    "Max Results",
		Group:    "Smart search",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.MaxResults },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.MaxResults = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Most assets one smart search returns (best first). Combined with other filters, only the filtered assets are ranked.",
	},
	{
		Key:      "smartSearch.frameIntervalSec",
		Type:     KindInt,
		Label:    "Video Frame Interval",
		Group:    "Smart search",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.FrameIntervalSec },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.FrameIntervalSec = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Seconds between sampled video frames. Changing it re-embeds existing videos in the background; their old vectors keep answering searches until then.",
	},
	{
		Key:      "smartSearch.maxFramesPerClip",
		Type:     KindInt,
		Label:    "Max Frames per Clip",
		Group:    "Smart search",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.MaxFramesPerClip },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.MaxFramesPerClip = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Upper bound on frames sampled from one video; longer clips are sampled evenly. Changing it re-embeds existing videos in the background; their old vectors keep answering searches until then.",
	},
	{
		Key:      "smartSearch.concurrency",
		Type:     KindInt,
		Label:    "Concurrency",
		Group:    "Smart search",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.SmartSearch.Concurrency },
		Set:      func(cfg *config.Config, v any) error { cfg.SmartSearch.Concurrency = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Assets sampled and encoded at once.",
	},
}

var graphFields = []Field{
	{
		Key:      "graph.clipLineage.enabled",
		Type:     KindBool,
		Label:    "Propose Lineage from Visual Similarity",
		Group:    "Metadata & lineage",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Graph.ClipLineage.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.Graph.ClipLineage.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "For an export no filename, XMP or camera-time rule could link, propose the visually most similar earlier masters by their smart-search CLIP vectors. Needs smart search on. Off by default; every proposal lands in the review queue and is never auto-accepted.",
	},
	{
		Key:      "graph.clipLineage.minScore",
		Type:     KindInt,
		Label:    "Minimum Visual Similarity",
		Group:    "Metadata & lineage",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Graph.ClipLineage.MinScore },
		Set:      func(cfg *config.Config, v any) error { cfg.Graph.ClipLineage.MinScore = v.(int); return nil },
		Validate: percentInt,
		Editable: true,
		Doc:      "Minimum best frame-to-frame similarity in percent (1-99, default 90) for a master to be proposed. Lower values propose more, weaker matches.",
	},
	{
		Key:      "graph.clipLineage.maxCandidates",
		Type:     KindInt,
		Label:    "Max Proposed Masters",
		Group:    "Metadata & lineage",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Graph.ClipLineage.MaxCandidates },
		Set:      func(cfg *config.Config, v any) error { cfg.Graph.ClipLineage.MaxCandidates = v.(int); return nil },
		Validate: clipCandidatesInt,
		Editable: true,
		Doc:      "Most masters proposed for one export (1-20, default 5), best match first.",
	},
}

func clipCandidatesInt(v any) error {
	n, ok := v.(int)
	if !ok || n < 1 || n > 20 {
		return fmt.Errorf("must be between 1 and 20")
	}
	return nil
}

var transcribeFields = []Field{
	{
		Key:      "transcribe.enabled",
		Type:     KindBool,
		Label:    "Enable Transcription",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Transcribe the spoken word in video and audio files, so q= finds what was said. Off by default; audio is sent only to the engine at transcribe.url.",
	},
	{
		Key:      "transcribe.url",
		Type:     KindString,
		Label:    "Transcription Engine URL",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.URL },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.URL = v.(string); return nil },
		Validate: validateTranscribeURL,
		Editable: true,
		Doc:      "Base URL of an OpenAI-compatible transcription service, e.g. http://branchdam-whisper:8000 (the compose `transcribe` profile). It has no authentication and receives audio of your footage: keep it on the internal network.",
	},
	{
		Key:      "transcribe.model",
		Type:     KindString,
		Label:    "Model",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.Model },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.Model = v.(string); return nil },
		Validate: validateTranscribeModel,
		Editable: true,
		Doc:      "Engine model name. Systran/faster-whisper-large-v3-turbo (default) is multilingual with automatic language detection; changing it re-transcribes every asset.",
	},
	{
		Key:      "transcribe.language",
		Type:     KindString,
		Label:    "Language Hint",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.Language },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.Language = v.(string); return nil },
		Validate: validateTranscribeLanguage,
		Editable: true,
		Doc:      "Optional language hint: an ISO 639-1 code such as de or en. auto (the default) lets the engine detect each clip's language.",
	},
	{
		Key:   "transcribe.languages",
		Type:  KindStringList,
		Label: "Allowed Languages",
		Group: "Transcription",
		Apply: ApplyLive,
		Get:   func(cfg *config.Config) any { return cfg.Transcribe.Languages },
		Set: func(cfg *config.Config, v any) error {
			list, ok := v.([]string)
			if !ok {
				return fmt.Errorf("must be a string list")
			}
			cfg.Transcribe.Languages = normalizeTranscribeLanguages(list)
			return nil
		},
		Validate: validateTranscribeLanguages,
		Editable: true,
		Doc:      "Allowed ISO 639-1 language codes (such as de, en). Empty allows any language. The first entry is the main language used to re-transcribe a clip whose detected language is outside the list. Has no effect when Language Hint is a fixed code instead of auto.",
	},
	{
		Key:      "transcribe.maxDurationMin",
		Type:     KindInt,
		Label:    "Maximum Clip Length (minutes)",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.MaxDurationMin },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.MaxDurationMin = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Clips longer than this are skipped rather than transcribed, so a long interview recording does not occupy the engine for hours. Raising it re-queues the clips that were skipped for length.",
	},
	{
		Key:      "transcribe.concurrency",
		Type:     KindInt,
		Label:    "Concurrency",
		Group:    "Transcription",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.Concurrency },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.Concurrency = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
		Doc:      "Assets decoded and transcribed at once. Applies on restart.",
	},
	{
		Key:      "transcribe.speechFilter",
		Type:     KindBool,
		Label:    "Skip Non-Speech",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.SpeechFilter },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.SpeechFilter = v.(bool); return nil },
		Editable: true,
		Doc:      "Ask compatible engines to skip audio without speech using voice activity detection. BranchDAM always filters the transcript returned by the engine.",
	},
	{
		Key:      "transcribe.wordTimestamps",
		Type:     KindBool,
		Label:    "Word Timestamps",
		Group:    "Transcription",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Transcribe.WordTimestamps },
		Set:      func(cfg *config.Config, v any) error { cfg.Transcribe.WordTimestamps = v.(bool); return nil },
		Editable: true,
		Doc:      "Ask the engine for the time of every spoken word, so an agent can cut on a sentence (get_transcript with words=true). The engine must support timestamp_granularities; one without it still works, just without words. Turning it on re-transcribes finished transcripts once; turning it off keeps the stored words. The same audio is sent as before.",
	},
}

// llmFields is the opt-in server-side LLM (docs/llm.md). Every field is
// live: the summary worker and the status/test routes read the effective
// config on each pass and call.
var llmFields = []Field{
	{
		Key:      "llm.enabled",
		Type:     KindBool,
		Label:    "Enable LLM",
		Group:    "LLM",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.LLM.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.LLM.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Allow the server to call the language model at llm.baseUrl. Off by default; each use (such as transcript summaries) has its own switch as well. Sent: transcript text with segment times and the file name. Never sent: paths, face or CLIP vectors, file bytes, credentials or accounts (docs/llm.md).",
	},
	{
		Key:             "llm.baseUrl",
		Type:            KindString,
		Label:           "LLM Endpoint URL",
		Group:           "LLM",
		Apply:           ApplyLive,
		Get:             func(cfg *config.Config) any { return cfg.LLM.BaseURL },
		Set:             func(cfg *config.Config, v any) error { cfg.LLM.BaseURL = v.(string); return nil },
		Validate:        validateTranscribeURL,
		Editable:        true,
		EmptyMeansUnset: true,
		Doc:             "Base URL of an OpenAI-compatible chat-completions server, e.g. http://ollama:11434 (a trailing /v1 is fine). Prefer a server on your own network; a public host receives your transcripts. While an API key is stored, revert the key before changing this URL, then enter it again.",
	},
	{
		Key:      "llm.model",
		Type:     KindString,
		Label:    "LLM Model",
		Group:    "LLM",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.LLM.Model },
		Set:      func(cfg *config.Config, v any) error { cfg.LLM.Model = v.(string); return nil },
		Validate: validateLLMModel,
		Editable: true,
		Doc:      "Chat model name as the server knows it, e.g. qwen2.5:7b on Ollama. Changing it regenerates summaries.",
	},
	{
		Key:      "llm.apiKey",
		Type:     KindString,
		Label:    "LLM API Key",
		Group:    "LLM",
		Secret:   true,
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.LLM.APIKey },
		Set:      func(cfg *config.Config, v any) error { cfg.LLM.APIKey = v.(string); return nil },
		Editable: true,
		Doc:      "Optional bearer token for the endpoint; local servers need none. Stored encrypted and never shown again.",
	},
	{
		Key:      "llm.summaries.enabled",
		Type:     KindBool,
		Label:    "Transcript Summaries",
		Group:    "LLM",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.LLM.Summaries.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.LLM.Summaries.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Write a generated summary and chapters for each transcript (needs Enable LLM). Off by default.",
	},
	{
		Key:   "llm.summaries.concurrency",
		Type:  KindInt,
		Label: "Summary concurrency",
		Group: "LLM",
		Apply: ApplyLive,
		Get: func(cfg *config.Config) any {
			if cfg.LLM.Summaries.Concurrency < 1 {
				return 1
			}
			return cfg.LLM.Summaries.Concurrency
		},
		Set:      func(cfg *config.Config, v any) error { cfg.LLM.Summaries.Concurrency = v.(int); return nil },
		Validate: summaryConcurrency,
		Editable: true,
		Doc:      "Summary requests sent to the LLM endpoint at once. Raise it only if the server runs several requests in parallel (for example LM Studio's parallel slots or a queueing proxy); 1 sends one at a time.",
	},
}

// validateLLMModel accepts an empty model (unset) or a model name without
// whitespace, such as qwen2.5:7b or meta-llama/Llama-3.1-8B-Instruct.
func validateLLMModel(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if s == "" {
		return nil
	}
	if len(s) > 200 || strings.ContainsAny(s, "\\ \t\r\n") {
		return fmt.Errorf("must be a model name without spaces or backslashes, e.g. qwen2.5:7b")
	}
	return nil
}

var ocrFields = []Field{
	{
		Key:      "ocr.enabled",
		Type:     KindBool,
		Label:    "Enable OCR",
		Group:    "OCR",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.OCR.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.OCR.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Recognise slates, signs and on-screen text so q= finds it. Off by default; sampled frames are sent only to the engine at ocr.url.",
	},
	{
		Key:      "ocr.url",
		Type:     KindString,
		Label:    "OCR Engine URL",
		Group:    "OCR",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.OCR.URL },
		Set:      func(cfg *config.Config, v any) error { cfg.OCR.URL = v.(string); return nil },
		Validate: validateOcrURL,
		Editable: true,
		Doc:      "Base URL of a PaddleOCR serving endpoint, e.g. http://branchdam-ocr:8080 (the compose `ocr` profile). It has no authentication and receives frames of your footage: keep it on the internal network.",
	},
	{
		Key:      "ocr.minConfidence",
		Type:     KindInt,
		Label:    "Minimum Confidence (%)",
		Group:    "OCR",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.OCR.MinConfidencePercent },
		Set:      func(cfg *config.Config, v any) error { cfg.OCR.MinConfidencePercent = v.(int); return nil },
		Validate: percentInt,
		Editable: true,
		Doc:      "Recognised lines below this confidence (1-99, default 60) are dropped. Lowering it re-scans assets that found no text above the previous threshold.",
	},
	{
		Key:      "ocr.maxFramesPerClip",
		Type:     KindInt,
		Label:    "Maximum Frames per Clip",
		Group:    "OCR",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.OCR.MaxFramesPerClip },
		Set:      func(cfg *config.Config, v any) error { cfg.OCR.MaxFramesPerClip = v.(int); return nil },
		Validate: framesPerClipInt,
		Editable: true,
		Doc:      "Frames sampled from one video (1-200, default 20): the first five seconds densely for slates, then every thirty seconds. Raising it re-scans skipped clips.",
	},
}

func validateOcrURL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return immich.ValidateAPIURL(s)
}

// framesPerClipInt bounds a per-clip frame cap.
func framesPerClipInt(v any) error {
	n, ok := v.(int)
	if !ok || n < 1 || n > 200 {
		return fmt.Errorf("must be between 1 and 200")
	}
	return nil
}

// validateTranscribeModel accepts a Hugging Face-style engine model id such
// as Systran/faster-whisper-large-v3-turbo. Unlike the CLIP model name in
// validateFacesModel, a slash is required in practice, so it is allowed;
// whitespace and backslashes are not.
func validateTranscribeModel(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if s == "" || len(s) > 200 || s != strings.TrimSpace(s) || strings.ContainsAny(s, "\\ \t\r\n") {
		return fmt.Errorf("must be a model name without spaces or backslashes, e.g. Systran/faster-whisper-large-v3-turbo")
	}
	return nil
}

func validateTranscribeURL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return immich.ValidateAPIURL(s)
}

func validateTranscribeLanguage(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "auto") {
		return nil
	}
	if len(s) > 16 {
		return fmt.Errorf("must be a language code or auto")
	}
	for _, r := range s {
		if r != '-' && (r < 'a' || r > 'z') {
			return fmt.Errorf("must be a lowercase language code such as de or en, or auto")
		}
	}
	return nil
}

func normalizeTranscribeLanguages(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		code := strings.ToLower(strings.TrimSpace(raw))
		if code == "" {
			continue
		}
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func validateTranscribeLanguages(v any) error {
	list, ok := v.([]string)
	if !ok {
		return fmt.Errorf("must be a string list")
	}
	for _, raw := range list {
		code := strings.ToLower(strings.TrimSpace(raw))
		if code == "" {
			return fmt.Errorf("language entry cannot be empty")
		}
		if code == "auto" {
			return fmt.Errorf("auto is not allowed; leave the list empty to allow any language")
		}
		if len(code) != 2 || code[0] < 'a' || code[0] > 'z' || code[1] < 'a' || code[1] > 'z' {
			return fmt.Errorf("language %q must be a two-letter ISO 639-1 code such as de or en", raw)
		}
	}
	return nil
}

func validateFacesMLURL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return immich.ValidateAPIURL(s)
}

func validateFacesModel(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if s == "" || len(s) > 64 || strings.ContainsAny(s, "/\\ \t\n") {
		return fmt.Errorf("must be a model name without separators or spaces")
	}
	return nil
}

func percentInt(v any) error {
	n, ok := v.(int)
	if !ok || n < 1 || n > 99 {
		return fmt.Errorf("must be between 1 and 99")
	}
	return nil
}
