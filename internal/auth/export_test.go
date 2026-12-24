package auth

import (
	"log/slog"
	"net/http"
)

// RouteWithConfig is RouteWithConfigAndJIT without JIT provisioning.
func RouteWithConfig(cfg AgentConfig, mode AuthMode, localBuilder ChainBuilder, log *slog.Logger, next http.Handler) http.Handler {
	return RouteWithConfigAndJIT(cfg, mode, localBuilder, nil, nil, false, log, next)
}
