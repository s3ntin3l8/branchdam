package httpapi

import (
	"strings"
	"unicode/utf8"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

// agentAPIVersion is the handshake's apiVersion. Bump it on every change to
// the agent contract (/api/v1/agent: routes, DTOs, error codes, hashing).
const agentAPIVersion = 6

// The handshake's capabilities. Clients match on these names, so the list is
// append-only: never rename or reuse one. Each needs a row in
// TestAgentCapabilitiesMatchRoutes.
const (
	capUpload          = "upload"
	capTUSUpload       = "tusUpload"
	capRemovals        = "removals"
	capRebase          = "rebase"
	capNodeStatus      = "nodeStatus"
	capCatalogSnapshot = "catalogSnapshot"
	capResolveSnapshot = "resolveSnapshot"
	capCheckContent    = "checkContent"
	capTelemetry       = "telemetry"
	capImports         = "imports"
	// capResolveClipMatching: resolve-snapshot takes fastHash, sizeBytes and dryRun.
	capResolveClipMatching = "resolveClipMatching"
	// capResolveRenders: resolve-snapshot takes renders.
	capResolveRenders = "resolveRenders"
)

// agentCapabilities lists what this server supports. tusUpload is left out
// when resumable uploads are not configured: its routes then answer 503.
func (s *Server) agentCapabilities() []string {
	caps := []string{capUpload}
	if s.tus != nil {
		caps = append(caps, capTUSUpload)
	}
	return append(caps, capRemovals, capRebase, capNodeStatus, capCatalogSnapshot,
		capResolveSnapshot, capCheckContent, capTelemetry, capImports,
		capResolveClipMatching, capResolveRenders)
}

// maxClientVersionBytes bounds the device-supplied clientVersion kept and logged.
const maxClientVersionBytes = 64

// boundClientVersion trims a device-supplied version to a storable size.
func boundClientVersion(v string) string {
	v = strings.TrimSpace(v)
	if len(v) <= maxClientVersionBytes {
		return v
	}
	n := maxClientVersionBytes
	for n > 0 && !utf8.RuneStart(v[n]) {
		n--
	}
	return v[:n]
}

// minClientVersion is agent.minClientVersion, "" when there is none.
func (s *Server) minClientVersion() string {
	if cfg := s.cfg(); cfg != nil {
		return cfg.Agent.MinClientVersion
	}
	return ""
}

// warnOutdatedClient logs, once per agent per process, a handshake from a
// client older than agent.minClientVersion.
func (s *Server) warnOutdatedClient(agentID, clientVersion string) {
	minVersion := s.minClientVersion()
	if !config.ClientVersionBelow(clientVersion, minVersion) {
		return
	}
	if _, warned := s.outdatedClientWarned.LoadOrStore(agentID, struct{}{}); warned {
		return
	}
	s.log.Warn("agent client is older than agent.minClientVersion",
		"agentId", sanitizeForLog(agentID),
		"clientVersion", sanitizeForLog(clientVersion),
		"minClientVersion", minVersion)
}
