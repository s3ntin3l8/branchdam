package settings

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

var httpFields = []Field{
	{
		Key:      "http.readTimeoutSecs",
		Type:     KindInt,
		Label:    "HTTP Read Timeout (s)",
		Group:    "HTTP",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.HTTP.ReadTimeoutSecs },
		Set:      func(cfg *config.Config, v any) error { cfg.HTTP.ReadTimeoutSecs = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
	},
	{
		Key:      "http.writeTimeoutSecs",
		Type:     KindInt,
		Label:    "HTTP Write Timeout (s)",
		Group:    "HTTP",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.HTTP.WriteTimeoutSecs },
		Set:      func(cfg *config.Config, v any) error { cfg.HTTP.WriteTimeoutSecs = v.(int); return nil },
		Validate: positiveInt,
		Editable: true,
	},
	{
		Key:      "http.exposeOpenAPI",
		Type:     KindBool,
		Label:    "Expose OpenAPI",
		Group:    "HTTP",
		Apply:    ApplyRestart,
		Get:      func(cfg *config.Config) any { return cfg.HTTP.ExposeOpenAPI },
		Set:      func(cfg *config.Config, v any) error { cfg.HTTP.ExposeOpenAPI = v.(bool); return nil },
		Editable: true,
		Doc:      "Serves /openapi.json, /openapi.yaml, and /docs.",
	},
	{
		Key:   "http.trustedProxies",
		Type:  KindStringList,
		Label: "Trusted Proxies",
		Group: "HTTP",
		Apply: ApplyRestart,
		Get:   func(cfg *config.Config) any { return cfg.HTTP.TrustedProxies },
		Set: func(cfg *config.Config, v any) error {
			list, ok := v.([]string)
			if !ok {
				return fmt.Errorf("must be a string list")
			}
			cfg.HTTP.TrustedProxies = list
			return nil
		},
		Validate: func(v any) error {
			list, ok := v.([]string)
			if !ok {
				return fmt.Errorf("must be a string list")
			}
			for _, entry := range list {
				entry = strings.TrimSpace(entry)
				if entry == "" {
					return fmt.Errorf("proxy entry cannot be empty")
				}
				if entry == "*" {
					continue
				}
				if strings.Contains(entry, "/") {
					if _, err := netip.ParsePrefix(entry); err != nil {
						return fmt.Errorf("invalid CIDR %q: %v", entry, err)
					}
				} else {
					if _, err := netip.ParseAddr(entry); err != nil {
						return fmt.Errorf("invalid IP address %q: %v", entry, err)
					}
				}
			}
			return nil
		},
		Editable: true,
		Doc:      "IP addresses or CIDR ranges of trusted reverse proxies. X-Forwarded-* headers are only honored from these sources. Use '*' to trust all.",
	},
}

var agentFields = []Field{
	{
		Key:   "agent.signedRequests",
		Type:  KindBool,
		Label: "Signed Requests",
		Group: "Agent",
		Apply: ApplyRestart,
		Get:   func(cfg *config.Config) any { return cfg.Agent.SignedRequests },
		Set: func(cfg *config.Config, v any) error {
			cfg.Agent.SignedRequests = v.(bool)
			return nil
		},
		Editable: true,
		Doc:      "When enabled, agent routes require HMAC signature verification. Disable only for debugging.",
	},
	{
		Key:   "agent.replayWindowSecs",
		Type:  KindInt,
		Label: "Replay Window (s)",
		Group: "Agent",
		Apply: ApplyRestart,
		Get:   func(cfg *config.Config) any { return cfg.Agent.ReplayWindowSecs },
		Set: func(cfg *config.Config, v any) error {
			cfg.Agent.ReplayWindowSecs = v.(int)
			return nil
		},
		Validate: positiveInt,
		Editable: true,
		Doc:      "Duration in seconds for which a signed request remains valid. 0 defaults to 300s (5 minutes).",
	},
	{
		Key:   "agent.signedMaxBodyBytes",
		Type:  KindInt,
		Label: "Signed Max Body (bytes)",
		Group: "Agent",
		Apply: ApplyRestart,
		Get:   func(cfg *config.Config) any { return int(cfg.Agent.SignedMaxBodyBytes) },
		Set: func(cfg *config.Config, v any) error {
			cfg.Agent.SignedMaxBodyBytes = int64(v.(int))
			return nil
		},
		Editable: true,
		Doc:      "Maximum request body size in bytes for HMAC-signed agent uploads. 0 means unlimited.",
	},
	{
		Key:   "agent.skipSignaturePaths",
		Type:  KindStringList,
		Label: "Skip Signature Paths",
		Group: "Agent",
		Apply: ApplyRestart,
		Get:   func(cfg *config.Config) any { return cfg.Agent.SkipSignaturePaths },
		Set: func(cfg *config.Config, v any) error {
			list, ok := v.([]string)
			if !ok {
				return fmt.Errorf("must be a string list")
			}
			cfg.Agent.SkipSignaturePaths = list
			return nil
		},
		Editable: true,
		Doc:      "Agent route paths that bypass HMAC signature verification (e.g. /api/v1/agent/hello).",
	},
}

// authzFields is display-only, by decision: authz.groups gates the very
// settings routes that would edit it, and an operator locking themselves
// out of every admin group has no recovery path short of an on-disk config
// edit. See docs/configuration.md's precedence section.
var authzFields = []Field{
	{
		Key:   "authz.groups",
		Type:  KindStringList,
		Label: "Admin Groups",
		Group: "Authorization",
		Apply: ApplyNever,
		Get:   func(cfg *config.Config) any { return cfg.Authz.Groups },
		Set: func(cfg *config.Config, v any) error {
			groups, ok := v.([]string)
			if !ok {
				return fmt.Errorf("must be a string list")
			}
			cfg.Authz.Groups = groups
			return nil
		},
		Editable:       false,
		ReadOnlyReason: "editable only via config.yaml/.env -- a UI edit that locks the operator out of every admin group would have no recovery path",
		Doc:            "Groups permitted admin (write) access. Empty means every authenticated user is admin.",
	},
}

var pathRewriteFields = []Field{
	{
		Key:   "pathRewrites",
		Type:  KindPathRewriteList,
		Label: "Operator Path Rewrites",
		Group: "Path Resolution",
		Apply: ApplyLive,
		Get: func(cfg *config.Config) any {
			if cfg.PathRewrites == nil {
				return []config.PathRewrite{}
			}
			return cfg.PathRewrites
		},
		Set: func(cfg *config.Config, v any) error {
			list, ok := v.([]config.PathRewrite)
			if !ok {
				return fmt.Errorf("must be a list of path rewrites")
			}
			cfg.PathRewrites = list
			return nil
		},
		Validate: func(v any) error {
			list, ok := v.([]config.PathRewrite)
			if !ok {
				return fmt.Errorf("must be a list of path rewrites")
			}
			for i, rw := range list {
				if strings.TrimSpace(rw.From) == "" {
					return fmt.Errorf("item %d: 'from' prefix cannot be empty", i)
				}
				if strings.TrimSpace(rw.To) == "" {
					return fmt.Errorf("item %d: 'to' prefix cannot be empty", i)
				}
			}
			return nil
		},
		Editable: true,
		Doc:      "Host-to-container path transformation rules used when resolving project-file references (Tier-1).",
	},
}
