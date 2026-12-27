package httpapi

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
)

// ResolveSnapshot is a complete, successful database read. A missing member
// is authoritative only when this request commits; transport/query failures
// never deactivate server edges.
type ResolveSnapshotTimeline struct {
	TimelineID   string          `json:"timelineId"`
	NodeUUID     string          `json:"nodeUuid"`
	FilePath     string          `json:"filePath"`
	DisplayName  string          `json:"displayName"`
	EvidenceJSON json.RawMessage `json:"evidenceJson"`
}

type ResolveSnapshotMembership struct {
	TimelineID     string          `json:"timelineId"`
	MediaFilePath  string          `json:"mediaFilePath"`
	SourceNodeUUID string          `json:"sourceNodeUuid,omitempty"`
	EvidenceJSON   json.RawMessage `json:"evidenceJson,omitempty"`
	// FastHash and SizeBytes identify a member the device could not: the
	// server matches them itself, else by MediaFilePath. Ignored when
	// SourceNodeUUID is set.
	FastHash  string `json:"fastHash,omitempty"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
}

type ResolveSnapshotInput struct {
	Body struct {
		AgentID                 string                      `json:"agentId" required:"true"`
		ScopeID                 string                      `json:"scopeId" required:"true"`
		Timelines               []ResolveSnapshotTimeline   `json:"timelines" required:"true"`
		Memberships             []ResolveSnapshotMembership `json:"memberships" required:"true"`
		LegacyTimelineNodeUUIDs []string                    `json:"legacyTimelineNodeUuids,omitempty"`
		RetireScopeID           string                      `json:"retireScopeId,omitempty"`
		DryRun                  bool                        `json:"dryRun,omitempty"`
		Renders                 []ResolveSnapshotRender     `json:"renders,omitempty"`
	}
}

type ResolveSnapshotOutput struct {
	Body ResolveSnapshotResult
}

type ResolveSnapshotResult struct {
	Created           int `json:"created"`
	Refreshed         int `json:"refreshed"`
	Removed           int `json:"removed"`
	Unchanged         int `json:"unchanged"`
	Unresolved        int `json:"unresolved"`
	ReviewedConflicts int `json:"reviewedConflicts"`
	MatchedByFastHash int `json:"matchedByFastHash"`
	MatchedByPath     int `json:"matchedByPath"`
	MatchedByName     int `json:"matchedByName"`
	// FilmsLinked counts the stored render jobs whose film was found.
	FilmsLinked   int `json:"filmsLinked"`
	UsedInCreated int `json:"usedInCreated"`
	// FilmsSuggested counts the films proposed by a timeline's name.
	FilmsSuggested int `json:"filmsSuggested"`
}

const maxResolveSnapshotMemberships = 10_000

// MaxResolveSnapshotBodyBytes overrides huma's default 1 MiB per-operation
// body cap (huma.Operation.ensureMaxBodyBytes), which a legitimate snapshot
// at the documented maxResolveSnapshotMemberships cap already exceeds -- the
// 1k/10k benchmarks this limit was raised for (issue #448) hit a 413 before
// this endpoint's own validation ever ran. Sized for 10,000 timelines plus
// 10,000 memberships with several KB of client evidence JSON each, well
// under the request still being rejected outright by something unbounded.
const MaxResolveSnapshotBodyBytes = 64 * 1024 * 1024

type resolveSnapshotConflict struct{ message string }

func (e resolveSnapshotConflict) Error() string { return e.message }

func validResolveScopeID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 32 && strings.ToLower(id) == id
}

func (s *Server) handleResolveSnapshot(ctx context.Context, in *ResolveSnapshotInput) (*ResolveSnapshotOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	b := in.Body
	// Cross-check body.agentId against the Principal -- paired devices
	// cannot submit a Resolve snapshot attributed to another device.
	if b.AgentID != p.Name {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAgentIDMismatch, "agent id mismatch")
	}
	if !validResolveScopeID(b.ScopeID) || (b.RetireScopeID != "" && !validResolveScopeID(b.RetireScopeID)) {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "scopeId must be a lowercase SHA-256 hex digest")
	}
	if len(b.Memberships) > maxResolveSnapshotMemberships || len(b.Timelines) > maxResolveSnapshotMemberships || len(b.LegacyTimelineNodeUUIDs) > maxResolveSnapshotMemberships {
		return nil, apierr.New(http.StatusRequestEntityTooLarge, apierr.CodePayloadTooLarge, "Resolve snapshot exceeds 10000 entries; no edges changed")
	}
	if s.guard == nil {
		return nil, apierr.New(http.StatusConflict, apierr.CodeStorageNotConfigured, "virtual storage guard is not configured")
	}

	timelines := make(map[string]ResolveSnapshotTimeline, len(b.Timelines))
	timelineNodes := make(map[string]bool, len(b.Timelines))
	for i, tl := range b.Timelines {
		if tl.TimelineID == "" || tl.DisplayName == "" || tl.FilePath == "" || !json.Valid(tl.EvidenceJSON) {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "invalid Resolve timeline")
		}
		timelineUUID, err := uuid.Parse(tl.NodeUUID)
		if err != nil {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "invalid Resolve timeline nodeUuid", err)
		}
		tl.NodeUUID = timelineUUID.String()
		if _, exists := timelines[tl.TimelineID]; exists {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "duplicate Resolve timelineId")
		}
		if timelineNodes[tl.NodeUUID] {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "duplicate Resolve timeline nodeUuid")
		}
		timelineNodes[tl.NodeUUID] = true
		loc, cleanPath, err := s.guard.ResolveUntrusted(tl.FilePath)
		if err != nil || !loc.IsVirtual {
			return nil, apierr.New(http.StatusConflict, apierr.CodePathOutsideStorage, "Resolve timeline path must resolve to virtual storage", err)
		}
		tl.FilePath = cleanPath
		b.Timelines[i] = tl
		timelines[tl.TimelineID] = tl
	}
	if err := validateResolveRenders(b.Renders, timelines); err != nil {
		return nil, err
	}
	protected := make(map[string]map[string]bool, len(timelines))
	desired := make(map[string]map[string]resolveMember, len(timelines))
	var unidentified []ResolveSnapshotMembership // no sourceNodeUuid
	resolvedSources := make(map[string]map[string]bool, len(timelines))
	seen := make(map[string]bool, len(b.Memberships))
	for _, m := range b.Memberships {
		if _, exists := timelines[m.TimelineID]; !exists || m.MediaFilePath == "" {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "membership references an unknown timeline or empty path")
		}
		key := m.TimelineID + "\x00" + m.MediaFilePath
		if seen[key] {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "duplicate Resolve membership")
		}
		seen[key] = true
		if m.SourceNodeUUID == "" {
			if err := validateResolveClipMatch(&m); err != nil {
				return nil, err
			}
			unidentified = append(unidentified, m)
			if protected[m.TimelineID] == nil {
				protected[m.TimelineID] = make(map[string]bool)
			}
			protected[m.TimelineID][m.MediaFilePath] = true
			continue
		}
		sourceUUID, err := uuid.Parse(m.SourceNodeUUID)
		if err != nil || !json.Valid(m.EvidenceJSON) {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "resolved membership needs UUID and JSON evidence", err)
		}
		m.SourceNodeUUID = sourceUUID.String()
		if resolvedSources[m.TimelineID] == nil {
			resolvedSources[m.TimelineID] = make(map[string]bool)
		}
		if resolvedSources[m.TimelineID][m.SourceNodeUUID] {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "duplicate Resolve source membership for timeline")
		}
		resolvedSources[m.TimelineID][m.SourceNodeUUID] = true
		if err := validateResolveEvidence(m); err != nil {
			return nil, err
		}
		if desired[m.TimelineID] == nil {
			desired[m.TimelineID] = make(map[string]resolveMember)
		}
		desired[m.TimelineID][m.MediaFilePath] = resolveMember{ResolveSnapshotMembership: m}
	}

	matched, err := s.matchResolveClips(ctx, unidentified)
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "Resolve clip matching failed", err)
	}

	out := &ResolveSnapshotOutput{}
	out.Body.Unresolved = len(b.Memberships) - len(seenResolved(desired)) - len(matched)
	// A matched path no longer protects every edge by path, only one that is
	// stronger than the match (see reconcileResolveTimeline).
	matchedPaths := make(map[string]map[string]float64)
	for _, m := range matched {
		delete(protected[m.TimelineID], m.MediaFilePath)
		if matchedPaths[m.TimelineID] == nil {
			matchedPaths[m.TimelineID] = make(map[string]float64)
		}
		matchedPaths[m.TimelineID][m.MediaFilePath], _ = resolveMatchStrength(m.match)
	}
	addResolveMatches(desired, matched)
	var indexedTimelines []sqlcgen.MediaNode
	var rendersChanged bool
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		sourcesByUUID, err := batchResolveSourceNodes(ctx, q, desired)
		if err != nil {
			return err
		}
		targets := make(map[int64]string, len(timelines))
		for _, tl := range b.Timelines {
			node, err := q.GetMediaNodeByUUID(ctx, tl.NodeUUID)
			inserted := false
			if errors.Is(err, sql.ErrNoRows) {
				loc, resolveErr := s.guard.Resolve(tl.FilePath)
				if resolveErr != nil || !loc.IsVirtual {
					return resolveSnapshotConflict{message: "Resolve virtual storage location unavailable"}
				}
				// A Resolve timeline is a virtual node: there are no bytes to
				// hash, so it deliberately stores no full_hash and is always
				// INDEXED_SHALLOW (as applyVirtualNodeCreated's virtual nodes
				// are), not pipeline.IndexingStatusFor's has-a-hash rule.
				node, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
					NodeUuid: tl.NodeUUID, StorageLocationID: loc.ID,
					FilePath: tl.FilePath, FileName: tl.DisplayName, FileExt: "",
					IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "UNLINKED", LifecycleState: "ACTIVE",
				})
				inserted = err == nil
				if inserted {
					// p.Name, the authenticated device (b.AgentID was
					// checked equal to it above).
					if err := q.SetDeviceNodeOrigin(ctx, sqlcgen.SetDeviceNodeOriginParams{NodeID: node.ID, AgentID: p.Name}); err != nil {
						return fmt.Errorf("record node origin: %w", err)
					}
					if err := dirty.MarkTx(ctx, q, node.ID); err != nil {
						return err
					}
				}
			}
			if isLivePathConflict(err) {
				return resolveSnapshotConflict{message: "another node already holds the Resolve timeline path"}
			}
			if err != nil {
				return fmt.Errorf("resolve timeline %s: %w", tl.NodeUUID, err)
			}
			// Clean the stored side too: rows written before paths were
			// canonicalised may hold another spelling.
			if filepath.Clean(node.FilePath) != tl.FilePath {
				return resolveSnapshotConflict{message: "Resolve node UUID belongs to a different virtual path"}
			}
			owned, err := q.ResolveTimelineScopeOwner(ctx, sqlcgen.ResolveTimelineScopeOwnerParams{TimelineNodeID: node.ID, AgentID: b.AgentID, ScopeID: b.ScopeID})
			if err != nil {
				return err
			}
			if !owned && !inserted {
				// A pre-snapshot virtual node must have been created by this
				// agent's processed virtual-node event before it can be claimed.
				created, checkErr := q.AgentCreatedVirtualNode(ctx, sqlcgen.AgentCreatedVirtualNodeParams{AgentID: b.AgentID, NodeUuid: tl.NodeUUID})
				if checkErr != nil {
					return checkErr
				}
				if !created {
					return resolveSnapshotConflict{message: "Resolve virtual node is not owned by this agent"}
				}
			}
			if err := q.RegisterResolveTimelineScope(ctx, sqlcgen.RegisterResolveTimelineScopeParams{AgentID: b.AgentID, ScopeID: b.ScopeID, TimelineNodeID: node.ID}); err != nil {
				return err
			}
			if err := q.UpdateResolveTimelineDisplayName(ctx, sqlcgen.UpdateResolveTimelineDisplayNameParams{ID: node.ID, FileName: tl.DisplayName}); err != nil {
				return err
			}
			node.FileName = tl.DisplayName
			// Keep synchronous snapshot evidence in a distinct slot from the
			// legacy async drainer so an already-queued virtual-node event cannot
			// race and overwrite the authoritative snapshot metadata.
			if err := q.InsertNodeMetadata(ctx, sqlcgen.InsertNodeMetadataParams{NodeID: node.ID, Source: "resolve_snapshot_evidence", Key: "evidence_json", Value: string(tl.EvidenceJSON)}); err != nil {
				return err
			}
			refsChanged, err := graph.InsertEvidenceReferences(ctx, q, node.ID, tl.EvidenceJSON)
			if err != nil {
				return err
			}
			if inserted || refsChanged {
				indexedTimelines = append(indexedTimelines, node)
			}
			targets[node.ID] = tl.TimelineID
		}
		for _, nodeUUID := range b.LegacyTimelineNodeUUIDs {
			if _, err := uuid.Parse(nodeUUID); err != nil {
				return resolveSnapshotConflict{message: "invalid legacy timeline UUID"}
			}
			node, err := q.GetMediaNodeByUUID(ctx, nodeUUID)
			if err != nil {
				return err
			}
			if _, current := targets[node.ID]; current {
				continue
			}
			created, err := q.AgentCreatedVirtualNode(ctx, sqlcgen.AgentCreatedVirtualNodeParams{AgentID: b.AgentID, NodeUuid: nodeUUID})
			if err != nil {
				return err
			}
			if !created {
				return resolveSnapshotConflict{message: "legacy timeline node is not owned by this agent"}
			}
			if err := q.RegisterResolveTimelineScope(ctx, sqlcgen.RegisterResolveTimelineScopeParams{AgentID: b.AgentID, ScopeID: b.ScopeID, TimelineNodeID: node.ID}); err != nil {
				return err
			}
		}
		ids, err := q.ListResolveTimelineScopes(ctx, sqlcgen.ListResolveTimelineScopesParams{AgentID: b.AgentID, ScopeID: b.ScopeID})
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := reconcileResolveTimeline(ctx, q, id, targets[id], desired[targets[id]], protected[targets[id]], matchedPaths[targets[id]], sourcesByUUID, &out.Body); err != nil {
				return err
			}
		}
		if b.RetireScopeID != "" && b.RetireScopeID != b.ScopeID {
			oldIDs, listErr := q.ListResolveTimelineScopes(ctx, sqlcgen.ListResolveTimelineScopesParams{AgentID: b.AgentID, ScopeID: b.RetireScopeID})
			if listErr != nil {
				return listErr
			}
			for _, id := range oldIDs {
				if _, current := targets[id]; current {
					continue
				}
				if err := reconcileResolveTimeline(ctx, q, id, "", nil, nil, nil, sourcesByUUID, &out.Body); err != nil {
					return err
				}
			}
		}
		if err := storeResolveRenders(ctx, q, b.AgentID, b.ScopeID, b.Renders, targets); err != nil {
			return err
		}
		rendersChanged, err = linkResolveRenders(ctx, q, b.AgentID, b.ScopeID, &out.Body)
		if err != nil {
			return err
		}
		namesChanged, err := applyResolveNames(ctx, q, targets, &out.Body)
		if err != nil {
			return err
		}
		rendersChanged = rendersChanged || namesChanged
		if b.DryRun {
			return errResolveDryRun
		}
		return nil
	})
	if errors.Is(err, errResolveDryRun) {
		return out, nil
	}
	if err != nil {
		var conflict resolveSnapshotConflict
		if errors.As(err, &conflict) {
			return nil, apierr.New(http.StatusConflict, apierr.CodeSnapshotConflict, conflict.message)
		}
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "Resolve snapshot rolled back", err)
	}
	if rendersChanged && s.hub != nil {
		s.hub.Broadcast()
	}
	if s.engine != nil && len(indexedTimelines) > 0 {
		revisited := make(map[int64]struct{})
		for _, tlNode := range indexedTimelines {
			if _, _, err := s.engine.ResolveAndCommit(ctx, graph.ToNode(tlNode)); err != nil && s.log != nil {
				s.log.Warn("resolve snapshot: forward resolve failed", "nodeID", tlNode.ID, "err", err)
			}
		}
		for _, tlNode := range indexedTimelines {
			if _, err := s.engine.ResolveDependents(ctx, graph.ToNode(tlNode), revisited); err != nil && s.log != nil {
				s.log.Warn("resolve snapshot: resolve dependents failed", "nodeID", tlNode.ID, "err", err)
			}
		}
	}
	return out, nil
}

func seenResolved(desired map[string]map[string]resolveMember) map[string]bool {
	out := make(map[string]bool)
	for tl, members := range desired {
		for path := range members {
			out[tl+"\x00"+path] = true
		}
	}
	return out
}

// batchResolveSourceNodes resolves every distinct SourceNodeUUID referenced
// anywhere in desired in a single query, instead of the one-row-per-membership
// round trip reconcileResolveTimeline used before (issue #448). Resolution is
// still exclusively by node_uuid: a membership's SourceNodeUUID is client
// input, so it is only ever used as an IN-list lookup key here, never as (or
// to derive) a trusted internal media_nodes.id.
func batchResolveSourceNodes(ctx context.Context, q *sqlcgen.Queries, desired map[string]map[string]resolveMember) (map[string]sqlcgen.GetMediaNodesByUUIDsRow, error) {
	uuidSet := make(map[string]bool)
	for _, members := range desired {
		for _, m := range members {
			uuidSet[m.SourceNodeUUID] = true
		}
	}
	if len(uuidSet) == 0 {
		return nil, nil
	}
	uuids := make([]string, 0, len(uuidSet))
	for id := range uuidSet {
		uuids = append(uuids, id)
	}
	encoded, err := json.Marshal(uuids)
	if err != nil {
		return nil, err
	}
	rows, err := q.GetMediaNodesByUUIDs(ctx, string(encoded))
	if err != nil {
		return nil, err
	}
	byUUID := make(map[string]sqlcgen.GetMediaNodesByUUIDsRow, len(rows))
	for _, row := range rows {
		byUUID[row.NodeUuid] = row
	}
	return byUUID, nil
}

func reconcileResolveTimeline(ctx context.Context, q *sqlcgen.Queries, targetID int64, timelineID string, desired map[string]resolveMember, protected map[string]bool, matched map[string]float64, sources map[string]sqlcgen.GetMediaNodesByUUIDsRow, stats *ResolveSnapshotResult) error {
	existing, err := q.ListResolveEdgesForTimeline(ctx, targetID)
	if err != nil {
		return err
	}
	bySource := make(map[int64]sqlcgen.ListResolveEdgesForTimelineRow, len(existing))
	for _, edge := range existing {
		bySource[edge.SourceNodeID] = edge
	}
	keep := make(map[int64]bool, len(desired))
	// Lazily populated on the first new edge this timeline needs: the target
	// is fixed for this whole call, and a new edge only adds an INCOMING edge
	// to it, which cannot change what is reachable FORWARD from it -- so one
	// descendant walk covers every candidate parent checked below instead of
	// re-running the cycle CTE per candidate.
	var descendantsOfTarget map[int64]bool
	// Paths of members whose source node is gone or not live. They count as
	// unresolved, and protect an existing edge the way a member sent without
	// sourceNodeUuid does.
	skipped := make(map[string]bool)
	for _, m := range desired {
		// The agent resolves from its local queue, which does not learn that
		// a node was trashed or lost later. Rejecting the snapshot for that
		// would block lineage updates for every other clip.
		src, ok := sources[m.SourceNodeUUID]
		if !ok || (src.LifecycleState != "ACTIVE" && src.LifecycleState != "HIDDEN") {
			if ok {
				// The edge's recorded paths may not include this member's.
				keep[src.ID] = true
			}
			for _, path := range m.paths() {
				skipped[path] = true
				stats.Unresolved++
			}
			continue
		}
		keep[src.ID] = true
		confidence, reviewState := resolveMatchStrength(m.match)
		byServer := m.match != ""
		edge, found := bySource[src.ID]
		ownable := edge.Resolver == "resolve_project_db" || edge.Resolver == "evidence_reference"
		// The device never learns which member matched, so a match must not
		// fail the snapshot: it leaves another resolver's edge as it is.
		if found && !ownable && byServer {
			m.countMatches(stats)
			if edge.ReviewState == "REJECTED" {
				stats.ReviewedConflicts++
			} else {
				stats.Unchanged++
			}
			continue
		}
		if !found {
			if descendantsOfTarget == nil {
				descendantIDs, cycleErr := q.DescendantNodeIDs(ctx, targetID)
				if cycleErr != nil {
					return cycleErr
				}
				descendantsOfTarget = make(map[int64]bool, len(descendantIDs))
				for _, id := range descendantIDs {
					descendantsOfTarget[id] = true
				}
			}
			if descendantsOfTarget[src.ID] {
				if !byServer {
					// A film is linked from its own timeline, so a timeline
					// that now holds it must not fail the whole snapshot.
					throughFilm, err := reachedThroughTimelineFilm(ctx, q, targetID, src.ID)
					if err != nil {
						return err
					}
					if !throughFilm {
						return resolveSnapshotConflict{message: "Resolve edge would create a lineage cycle"}
					}
				}
				for _, path := range m.paths() {
					skipped[path] = true
					stats.Unresolved++
				}
				continue
			}
		}
		m.countMatches(stats)
		var evidenceJSON string
		if found && byServer && edge.Confidence > confidence {
			// A weaker match only adds paths the stronger edge does not name.
			evidenceJSON, err = addResolvePaths(edge.EvidenceJson, m.paths())
		} else {
			// A path matched more weakly than this edge does not identify it.
			unidentified := maps.Clone(protected)
			for path, strength := range matched {
				if edge.Confidence > strength {
					if unidentified == nil {
						unidentified = make(map[string]bool)
					}
					unidentified[path] = true
				}
			}
			evidenceJSON, err = resolveEvidence(m, edge.EvidenceJson, unidentified)
		}
		if err != nil {
			return err
		}
		if found {
			if !ownable {
				return resolveSnapshotConflict{message: "matching edge is owned by another resolver"}
			}
			if edge.ReviewState == "CONFIRMED" || edge.ReviewState == "REJECTED" {
				if edge.EvidenceJson != evidenceJSON || edge.IsActive == 0 {
					stats.ReviewedConflicts++
				}
				continue
			}
			accepts := reviewState == "AUTO_ACCEPTED" && edge.ReviewState != "AUTO_ACCEPTED" && confidence > edge.Confidence
			if edge.IsActive == 0 && m.match == resolveMatchedByName {
				// The removed edge's evidence and acceptance do not carry over.
				evidenceJSON, err = resolveEvidence(m, "", nil)
				if err != nil {
					return err
				}
				if err := q.ReproposeResolveEdge(ctx, sqlcgen.ReproposeResolveEdgeParams{ID: edge.ID, EvidenceJson: evidenceJSON, Confidence: confidence}); err != nil {
					return err
				}
				if err := dirty.MarkTx(ctx, q, src.ID, targetID); err != nil {
					return err
				}
				stats.Refreshed++
				continue
			}
			if edge.Resolver == "evidence_reference" {
				if err := q.AdoptResolveEdge(ctx, sqlcgen.AdoptResolveEdgeParams{ID: edge.ID, EvidenceJson: evidenceJSON, Confidence: confidence, ReviewState: reviewState}); err != nil {
					return err
				}
				if edge.IsActive == 0 || accepts {
					if err := dirty.MarkTx(ctx, q, src.ID, targetID); err != nil {
						return err
					}
				}
				stats.Refreshed++
				continue
			}
			if edge.EvidenceJson == evidenceJSON && edge.IsActive == 1 && edge.Confidence >= confidence && !accepts {
				stats.Unchanged++
				continue
			}
			if err := q.RefreshResolveEdge(ctx, sqlcgen.RefreshResolveEdgeParams{ID: edge.ID, EvidenceJson: evidenceJSON, Confidence: confidence, ReviewState: reviewState}); err != nil {
				return err
			}
			if edge.IsActive == 0 || accepts {
				if err := dirty.MarkTx(ctx, q, src.ID, targetID); err != nil {
					return err
				}
			}
			stats.Refreshed++
			continue
		}
		if _, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: src.ID, TargetNodeID: targetID, RelationshipType: "PROJECT_SIDECAR",
			Confidence: confidence, Tier: 1, Resolver: "resolve_project_db", EvidenceJson: evidenceJSON,
			ReviewState: reviewState,
		}); err != nil {
			return err
		}
		if err := dirty.MarkTx(ctx, q, src.ID, targetID); err != nil {
			return err
		}
		stats.Created++
	}
	for _, edge := range existing {
		if edge.IsActive == 0 || edge.Resolver != "resolve_project_db" || keep[edge.SourceNodeID] {
			continue
		}
		var ev struct {
			MediaFilePath  string   `json:"mediaFilePath"`
			MediaFilePaths []string `json:"mediaFilePaths"`
		}
		if json.Unmarshal([]byte(edge.EvidenceJson), &ev) != nil {
			return resolveSnapshotConflict{message: "existing Resolve edge has malformed evidence; refusing to remove it"}
		}
		// A server match of a recorded path does not replace a stronger edge:
		// the path still protects it.
		protectedByAlias := slices.ContainsFunc(append(ev.MediaFilePaths, ev.MediaFilePath), func(path string) bool {
			confidence, ok := matched[path]
			return protected[path] || skipped[path] || (ok && edge.Confidence > confidence)
		})
		if timelineID != "" && protectedByAlias {
			continue
		}
		if edge.ReviewState == "CONFIRMED" || edge.ReviewState == "REJECTED" {
			stats.ReviewedConflicts++
			continue
		}
		if err := q.InactivateResolveEdge(ctx, edge.ID); err != nil {
			return err
		}
		if edge.IsActive != 0 {
			if err := dirty.MarkTx(ctx, q, edge.SourceNodeID, targetID); err != nil {
				return err
			}
		}
		stats.Removed++
	}
	return graph.RecomputeStatusFromPersistedEdges(ctx, q, targetID)
}
