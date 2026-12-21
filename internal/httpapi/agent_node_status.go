package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
)

// --- /api/v1/agent/node-status ---

// agentNodeStatusMaxUUIDs bounds one request's batch size -- large enough for
// an agent's prune pass to check a whole queue.db worth of candidates in a
// single call, small enough that a single request can't force unbounded database load.
const agentNodeStatusMaxUUIDs = 400

type AgentNodeStatusInput struct {
	Body struct {
		NodeUUIDs []string `json:"nodeUuids" required:"true"`
	}
}

type AgentNodeStatusEntry struct {
	NodeUUID string `json:"nodeUuid"`
	// Found is false when no media_nodes row has this node_uuid -- not an
	// error, just nothing to report (e.g. the node was never scanned/synced,
	// or the UUID is stale).
	Found bool `json:"found"`
	// CanonicalNodeUUID is set when NodeUUID itself has no media_nodes row
	// but was recorded as an alias of an existing node by the calling
	// device (its EVENT_NODE_CREATED was content-deduplicated). The other
	// fields then describe that canonical node.
	CanonicalNodeUUID string `json:"canonicalNodeUuid,omitempty"`
	// LifecycleState/Tier are only meaningful when Found is true.
	LifecycleState string `json:"lifecycleState,omitempty"`
	Tier           string `json:"tier,omitempty"`
	// Verified is true only when full_hash is non-NULL, 64 hex characters
	// (BLAKE3-256) and server-computed: the server hashed the bytes itself
	// (scan, upload) or re-read the file and matched an agent-asserted
	// value (internal/rehash). A hash a device only asserted reads false
	// until then (#505). The same predicate ListPrunableNodes uses to
	// decide a Tier-3 ancestor authorizes a purge. False whenever Found is
	// false.
	Verified bool `json:"verified"`
	// FullHash is the node's stored BLAKE3-256 full_hash, so a client about
	// to reclaim its local copy can compare it with the hash it computed
	// itself instead of trusting Verified alone. Omitted when the node is
	// not found or has no full hash.
	FullHash string `json:"fullHash,omitempty"`
	// IngestFullHash is the BLAKE3-256 of the bytes as the node was ingested,
	// kept once the server rewrote the file in place (which clears FullHash
	// and later replaces it with the hash of the rewritten bytes). A client
	// whose local copy was hashed at ingest compares against this when it is
	// present. It describes bytes no longer on disk: it never feeds Verified
	// and the server never authorises a prune with it. Omitted when the node
	// is not found or was never rewritten.
	IngestFullHash string `json:"ingestFullHash,omitempty"`
}

type AgentNodeStatusOutput struct {
	Body struct {
		Statuses []AgentNodeStatusEntry `json:"statuses"`
	}
}

// handleAgentNodeStatus answers "what does the server currently know about
// these NodeUUIDs" for a batch of nodes an agent already has locally --
// there was previously no agent-reachable read endpoint at all (every other
// /api/v1/agent/* route is POST-only, write-oriented). It exists to let the
// agent decide whether it's safe to delete its own local-edit mirror of a
// file it already durably archived: only once the server confirms the node
// is live (ACTIVE/HIDDEN, matching v_media_edges_resolved's own definition
// of "live") and hash-verified. This never resolves a filesystem path and
// never touches storage.Guard -- it's a pure media_nodes/storage_locations
// read, which is what makes it safe to expose to the agent chain in the
// first place.
func (s *Server) handleAgentNodeStatus(ctx context.Context, in *AgentNodeStatusInput) (*AgentNodeStatusOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	if len(in.Body.NodeUUIDs) == 0 {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "nodeUuids must not be empty")
	}
	if len(in.Body.NodeUUIDs) > agentNodeStatusMaxUUIDs {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, fmt.Sprintf("nodeUuids must not exceed %d per request", agentNodeStatusMaxUUIDs))
	}
	if s.db == nil || s.db.Reader == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}

	uuidsJSON, err := json.Marshal(in.Body.NodeUUIDs)
	if err != nil {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "invalid nodeUuids", err)
	}

	rows, err := s.db.Reader.ListMediaNodeStatusesByUUIDs(ctx, string(uuidsJSON))
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "node status query failed", err)
	}

	type nodeInfo struct {
		lifecycleState string
		tier           string
		verified       bool
		fullHash       string
		ingestFullHash string
	}
	byUUID := make(map[string]nodeInfo, len(rows))
	addRows := func(rows []sqlcgen.ListMediaNodeStatusesByUUIDsRow) {
		for _, row := range rows {
			var tier string
			if row.Tier.Valid {
				tier = row.Tier.String
			}
			var fullHash string
			if row.FullHash != nil {
				fullHash = *row.FullHash
			}
			var ingestFullHash string
			if row.IngestFullHash != nil {
				ingestFullHash = *row.IngestFullHash
			}
			byUUID[row.NodeUuid] = nodeInfo{
				lifecycleState: row.LifecycleState,
				tier:           tier,
				// Deliberately matching ListPrunableNodes' SQL predicate exactly: a
				// 64-character full_hash (length only, like the schema's own CHECK)
				// that full_hash_provenance vouches for as server-computed. This
				// endpoint's contract is to answer identically to that predicate, not
				// a stricter one, so a caller can't observe a divergence between the two.
				verified:       row.FullHash != nil && len(*row.FullHash) == 64 && row.HashServerVerified != 0,
				fullHash:       fullHash,
				ingestFullHash: ingestFullHash,
			}
		}
	}
	addRows(rows)

	// A UUID with no row of its own may be one of this device's aliases: its
	// EVENT_NODE_CREATED was content-deduplicated onto an existing node.
	// Report that node's status under the device's UUID (only the device's
	// own aliases are followed, the same rule as agent.LookupNodeByUUID).
	canonicalOf, err := s.agentNodeAliases(ctx, p.Name, in.Body.NodeUUIDs, func(uuid string) bool {
		_, ok := byUUID[uuid]
		return ok
	})
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "node status alias query failed", err)
	}
	if len(canonicalOf) > 0 {
		canonical := make([]string, 0, len(canonicalOf))
		for _, c := range canonicalOf {
			canonical = append(canonical, c)
		}
		canonicalJSON, err := json.Marshal(canonical)
		if err != nil {
			return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "node status alias query failed", err)
		}
		aliasRows, err := s.db.Reader.ListMediaNodeStatusesByUUIDs(ctx, string(canonicalJSON))
		if err != nil {
			return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "node status query failed", err)
		}
		addRows(aliasRows)
	}

	out := &AgentNodeStatusOutput{}
	out.Body.Statuses = make([]AgentNodeStatusEntry, 0, len(in.Body.NodeUUIDs))
	for _, uuid := range in.Body.NodeUUIDs {
		entry := AgentNodeStatusEntry{NodeUUID: uuid}
		lookup := uuid
		if c, ok := canonicalOf[uuid]; ok {
			lookup = c
			entry.CanonicalNodeUUID = c
		}
		if info, ok := byUUID[lookup]; ok {
			entry.Found = true
			entry.LifecycleState = info.lifecycleState
			entry.Tier = info.tier
			entry.Verified = info.verified
			entry.FullHash = info.fullHash
			entry.IngestFullHash = info.ingestFullHash
		}
		out.Body.Statuses = append(out.Body.Statuses, entry)
	}

	return out, nil
}

// agentNodeAliases maps each of uuids that has no media_nodes row (known
// reports which do) to the canonical node_uuid that agentID's own alias
// points at. Aliases recorded by another device are ignored.
func (s *Server) agentNodeAliases(ctx context.Context, agentID string, uuids []string, known func(string) bool) (map[string]string, error) {
	var missing []string
	for _, u := range uuids {
		if !known(u) {
			missing = append(missing, u)
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	missingJSON, err := json.Marshal(missing)
	if err != nil {
		return nil, err
	}
	aliases, err := s.db.Reader.ListNodeUUIDAliases(ctx, string(missingJSON))
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(aliases))
	for _, a := range aliases {
		if a.AgentID == agentID {
			out[a.AliasUuid] = a.NodeUuid
		}
	}
	return out, nil
}

// --- /api/v1/agent/check-content ---

// AgentCheckContentInput is the check-content query. Two modes:
//
//   - fullHash given: the definitive lookup, unchanged from before -- a live
//     node with that BLAKE3-256 hash is reported with its identity. fastHash
//     and sizeBytes may accompany it and are format-checked but ignored.
//   - fastHash only (optionally with sizeBytes): a pre-screen for clients
//     that hash the card in a single pass and want to know, before copying,
//     whether a full-hash confirmation is worth it. Answers possibleMatch
//     only, never which node matched: a 64-bit fast hash is not proof of
//     content, so it must not disclose another node's path or UUID.
//
// Neither hash is a 400.
type AgentCheckContentInput struct {
	FastHash  string `query:"fastHash" doc:"xxHash64 hex (16 chars). Alone (no fullHash) it runs the fast pre-screen and the response carries only possibleMatch" pattern:"^[0-9a-fA-F]{16}$"`
	FullHash  string `query:"fullHash" doc:"BLAKE3-256 hex (64 chars) definitive content hash; takes precedence over fastHash" pattern:"^[0-9a-fA-F]{64}$"`
	SizeBytes int64  `query:"sizeBytes" doc:"Optional file size narrowing the fastHash pre-screen; 0 or absent means unknown" minimum:"0"`
}

type AgentCheckContentResult struct {
	// Found is true only for a definitive full-hash match; a fast-only
	// request always reports false here, and so does a match on a trashed node.
	Found bool `json:"found"`
	// PossibleMatch is true when a live (ACTIVE or HIDDEN) node may hold the
	// same content: a fast-hash (and, if supplied, size) hit for a fast-only
	// request (also counting trashed, unpurged nodes), or the same value as
	// Found for a full-hash request. A client
	// seeing possibleMatch without found must confirm with fullHash.
	PossibleMatch bool   `json:"possibleMatch"`
	NodeUUID      string `json:"nodeUuid,omitempty"`
	FilePath      string `json:"filePath,omitempty"`
	// RelativePath is FilePath relative to its storage location root,
	// slash-separated (the same value an upload reports as relativePath).
	// Set only when Found and the path lies inside the location root.
	RelativePath   string `json:"relativePath,omitempty"`
	LifecycleState string `json:"lifecycleState,omitempty"`
	IndexingStatus string `json:"indexingStatus,omitempty"`
	// Trashed is true when no live node holds the content but a trashed,
	// unpurged one does (full-hash request; NodeUUID names it). Found stays
	// false: Found means "a live node", and callers resolve edge ends with it.
	Trashed bool `json:"trashed,omitempty"`
}

type AgentCheckContentOutput struct {
	Body AgentCheckContentResult
}

func isHexChars(s string, length int) bool {
	return hashing.IsValidHex(s, length)
}

func (s *Server) handleAgentCheckContent(ctx context.Context, in *AgentCheckContentInput) (*AgentCheckContentOutput, error) {
	if p, ok := auth.From(ctx); !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}

	fullHash := strings.ToLower(strings.TrimSpace(in.FullHash))
	fastHash := strings.ToLower(strings.TrimSpace(in.FastHash))
	if fullHash == "" && fastHash == "" {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "fullHash or fastHash is required")
	}
	if fullHash != "" && !isHexChars(fullHash, 64) {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "fullHash must be 64 hexadecimal characters")
	}
	if fastHash != "" && !isHexChars(fastHash, 16) {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "fastHash must be 16 hexadecimal characters")
	}
	if in.SizeBytes < 0 {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "sizeBytes must not be negative")
	}

	if s.db == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "database not available")
	}

	if fullHash == "" {
		possible, err := s.db.Reader.HasLiveNodeByFastHash(ctx, sqlcgen.HasLiveNodeByFastHashParams{
			FastHash:  fastHash,
			SizeBytes: in.SizeBytes,
		})
		if err != nil {
			return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "fast hash query failed", err)
		}
		if !possible {
			// A trashed, unpurged node counts too: the client confirms with
			// the full hash before sending the bytes.
			possible, err = s.db.Reader.HasTrashedNodeByFastHash(ctx, sqlcgen.HasTrashedNodeByFastHashParams{
				FastHash:  fastHash,
				SizeBytes: in.SizeBytes,
			})
			if err != nil {
				return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "fast hash query failed", err)
			}
		}
		return &AgentCheckContentOutput{
			Body: AgentCheckContentResult{Found: false, PossibleMatch: possible},
		}, nil
	}

	// ByContentHash: an offer of bytes, so a rewritten node's ingest hash counts.
	node, err := s.db.Reader.GetMediaNodeByContentHash(ctx, &fullHash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			trashed, tErr := s.db.Reader.GetTrashedNodeByContentHash(ctx, &fullHash)
			if tErr == nil {
				return &AgentCheckContentOutput{
					Body: AgentCheckContentResult{Found: false, Trashed: true, NodeUUID: trashed.NodeUuid},
				}, nil
			}
			if !errors.Is(tErr, sql.ErrNoRows) {
				return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "full hash query failed", tErr)
			}
			return &AgentCheckContentOutput{
				Body: AgentCheckContentResult{Found: false},
			}, nil
		}
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "full hash query failed", err)
	}

	return &AgentCheckContentOutput{
		Body: AgentCheckContentResult{
			Found:          true,
			PossibleMatch:  true,
			NodeUUID:       node.NodeUuid,
			FilePath:       node.FilePath,
			RelativePath:   s.nodeRelativePath(node),
			LifecycleState: node.LifecycleState,
			IndexingStatus: node.IndexingStatus,
		},
	}, nil
}
