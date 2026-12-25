package settings

import "github.com/s3ntin3l8/branchdam/internal/config"

// publishFields shows whether the publish reconciler runs. It is read-only:
// turning publishing on is a dry-run-guarded action of its own
// (docs/curation.md 9), not a settings write.
var publishFields = []Field{
	{
		Key:            "publish.enabled",
		Type:           KindBool,
		Label:          "Publishing",
		Group:          "Immich",
		Apply:          ApplyNever,
		Get:            func(cfg *config.Config) any { return cfg.Publish.Enabled },
		Set:            func(cfg *config.Config, v any) error { cfg.Publish.Enabled = v.(bool); return nil },
		Editable:       false,
		ReadOnlyReason: "turned on once by activating publishing, not by a settings write",
		Doc:            "Whether the publish reconciler keeps the exports folder in step with what is published.",
	},
}
