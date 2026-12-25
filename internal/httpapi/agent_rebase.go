package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/graph"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// --- /api/v1/agent/rebase ---

type AgentRebaseInput struct {
	Body struct {
		NodeUUID   string  `json:"nodeUuid" required:"true"`
		TargetPath string  `json:"targetPath" required:"true"`
		MtimeUnix  int64   `json:"mtimeUnix,omitempty"`
		FileName   string  `json:"fileName,omitempty"`
		FileExt    string  `json:"fileExt,omitempty"`
		SizeBytes  int64   `json:"sizeBytes,omitempty"`
		FastHash   *string `json:"fastHash,omitempty"`
		// FullHash is only consumed on the unknown-NodeUUID (insert) branch below --
		// the known-node branch never overwrites content hashes on a path rebase (see
		// agent.RebaseNodeTx). It exists to close an ordering anomaly:
		// if this call ever arrives before its EVENT_NODE_CREATED was applied (the
		// normal dwell-gated flow never does this, but nothing enforces it server-side),
		// the freshly-inserted node would otherwise get a permanently NULL full_hash and
		// never become prune-eligible via POST /api/v1/agent/node-status.
		FullHash          *string `json:"fullHash,omitempty"`
		StorageLocationID int64   `json:"storageLocationId,omitempty"`
	}
}

type AgentRebaseOutput struct {
	Body struct {
		ID                int64  `json:"id"`
		NodeUUID          string `json:"nodeUuid"`
		StorageLocationID int64  `json:"storageLocationId"`
		FilePath          string `json:"filePath"`
		Status            string `json:"status"`
	}
}

// agentContentConflictError is the 409 POST /api/v1/agent/rebase returns
// when an unknown nodeUuid would be inserted with a fullHash a live node
// already holds (ux_media_nodes_live_full_hash). It is the agent API's
// apierr envelope (code HASH_CONFLICT) plus the existing node's UUID as an
// extension field, so the device can adopt it instead of retrying an insert
// that can never succeed.
type agentContentConflictError struct {
	apierr.Problem
	ExistingNodeUUID string `json:"existingNodeUuid"`
}

func newAgentContentConflict(existingUUID string) error {
	return &agentContentConflictError{
		Problem: *apierr.New(http.StatusConflict, apierr.CodeHashConflict,
			fmt.Sprintf("content already exists as node %s", existingUUID)),
		ExistingNodeUUID: existingUUID,
	}
}

// isLiveFullHashConflict reports whether err is a violation of
// ux_media_nodes_live_full_hash (SQLite names the indexed column).
func isLiveFullHashConflict(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: media_nodes.full_hash")
}

// isLivePathConflict is isLiveFullHashConflict for ux_media_nodes_live_path.
// A retry cannot succeed, so it must not surface as a retryable 500.
func isLivePathConflict(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: media_nodes.file_path")
}

// aliasedRebaseOutput is POST /agent/rebase's answer for a UUID this device
// had content-deduplicated onto an existing node (its EVENT_NODE_CREATED
// named bytes the server already held): that node is not the device's to
// re-point, so the rebase is acknowledged with the canonical node's
// identity and changes nothing.
func aliasedRebaseOutput(canonical sqlcgen.MediaNode) *AgentRebaseOutput {
	out := &AgentRebaseOutput{}
	out.Body.ID = canonical.ID
	out.Body.NodeUUID = canonical.NodeUuid
	out.Body.Status = "ALIASED"
	return out
}

func (s *Server) handleAgentRebase(ctx context.Context, in *AgentRebaseInput) (*AgentRebaseOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	if in.Body.NodeUUID == "" {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "nodeUuid is required")
	}
	if !agent.ValidNodeUUID(in.Body.NodeUUID) {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "nodeUuid must be a UUID")
	}
	if in.Body.FullHash != nil && *in.Body.FullHash != "" && !agent.ValidFullHash(*in.Body.FullHash) {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "fullHash must be 64 lowercase hex characters")
	}
	if in.Body.TargetPath == "" {
		return nil, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "targetPath is required")
	}

	// Resolve an alias before validating the target: an aliased UUID's
	// rebase changes nothing, so it is acknowledged (ALIASED) whatever the
	// target is, instead of being refused as READ_ONLY_TARGET or
	// ARCHIVE_FILE_NOT_PRESENT first. The drainer's EVENT_PATH_REBASED
	// handler orders it the same way. This read sits outside the
	// transaction below because the target checks (guard.Exists stats the
	// archive) should not hold the single writer connection; alias rows are
	// never deleted, so a UUID found aliased here is still aliased there,
	// and an alias recorded in between is caught by the same check inside
	// the transaction.
	if canonical, aliased, lookupErr := agent.LookupNodeByUUID(ctx, s.db.Reader, p.Name, in.Body.NodeUUID); lookupErr == nil && aliased {
		return aliasedRebaseOutput(canonical), nil
	} else if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "rebase node lookup failed", lookupErr)
	}

	if s.guard == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeStorageNotConfigured, "storage guard unconfigured")
	}

	loc, targetPath, err := s.guard.ResolveUntrusted(in.Body.TargetPath)
	if err != nil {
		var reserved *storage.ErrReservedPath
		if errors.As(err, &reserved) {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodePathReserved, fmt.Sprintf("target path %q is reserved for the server's own files", in.Body.TargetPath))
		}
		return nil, apierr.New(http.StatusBadRequest, apierr.CodePathOutsideStorage, fmt.Sprintf("invalid target path %q: %v", in.Body.TargetPath, err), err)
	}
	// Issue #167: a read-only target is refused unless it is specifically
	// TIER3_MASTER_ARCHIVE and the file already exists there (spec §9's
	// required LOCAL_STAGING -> CENTRAL_TIER3 scenario -- the workstation
	// agent has already copied the bytes into the archive itself; this call
	// only records that location in the database, never writes to the
	// archive). guard.Exists is a pure stat. See
	// internal/agent/drainer_targets.go's resolveRebaseTarget for the identical
	// policy on the event-driven rebase paths.
	if loc.ReadOnly || loc.Tier == "TIER3_MASTER_ARCHIVE" {
		if loc.Tier != "TIER3_MASTER_ARCHIVE" {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeReadOnlyTarget, fmt.Sprintf("rebase to read-only tier %s refused for path %q", loc.Tier, targetPath))
		}
		exists, err := s.guard.Exists(targetPath)
		if err != nil {
			// A failed stat is a server-side fault, not a bad path: code it
			// as retryable so the agent doesn't give up on the rebase.
			return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, fmt.Sprintf("checking whether rebase target %q already exists", targetPath), err)
		}
		if !exists {
			return nil, apierr.New(http.StatusBadRequest, apierr.CodeArchiveFileNotPresent, fmt.Sprintf("rebase to read-only tier %s refused for path %q: no file exists there yet", loc.Tier, targetPath))
		}
	}

	fileName := in.Body.FileName
	if fileName == "" {
		fileName = filepath.Base(targetPath)
	}
	fileExt := in.Body.FileExt
	if fileExt == "" {
		fileExt = filepath.Ext(targetPath)
	}
	mtime := in.Body.MtimeUnix
	if mtime == 0 {
		mtime = clock.Now().Unix()
	}

	var retiredNode, notOwner, hashConflict bool
	var contentConflictUUID string
	var createdNode sqlcgen.MediaNode
	out := &AgentRebaseOutput{}
	err = s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		existing, aliased, err := agent.LookupNodeByUUID(ctx, q, p.Name, in.Body.NodeUUID)
		if err == nil && aliased {
			// Aliased since the pre-check above (see aliasedRebaseOutput).
			out = aliasedRebaseOutput(existing)
			return nil
		}
		if err == nil {
			// An ARCHIVED node is a superseded version. RebaseNodePathByUUID
			// sets lifecycle_state='ACTIVE' unconditionally with no
			// lifecycle filter of its own -- rebasing here would resurrect
			// it. Refuse before that happens, same as internal/agent's
			// drainer for the two event-driven rebase paths.
			// TRASHED likewise: the rebase would flip a deleted node back to
			// ACTIVE. Restoring from trash is a human action in the web UI.
			if existing.LifecycleState == "ARCHIVED" || existing.LifecycleState == "TRASHED" {
				retiredNode = true
				return nil
			}
			// A device may only rebase nodes it created itself; without
			// this any paired device could re-point (or "verify") any
			// node whose UUID it knows.
			if ownErr := agent.RequireNodeOwner(ctx, q, p.Name, in.Body.NodeUUID); ownErr != nil {
				if errors.Is(ownErr, agent.ErrNotNodeOwner) {
					notOwner = true
					return nil
				}
				return ownErr
			}
			// Decide on the hash BEFORE touching the row so a refused
			// hash leaves the node exactly as it was. An existing
			// full_hash is never replaced by a different agent value.
			setHash := false
			if in.Body.FullHash != nil && *in.Body.FullHash != "" {
				var hashErr error
				setHash, hashErr = agent.FullHashUpdate(existing.FullHash, *in.Body.FullHash)
				if errors.Is(hashErr, agent.ErrHashConflict) {
					hashConflict = true
					return nil
				}
				if hashErr != nil {
					return hashErr
				}
			}
			// Known node: rebase path in place, preserving id, content hashes, and lineage edges.
			// Content hashes are not overwritten on path rebase; location, path, mtime and
			// a reported size are, and the stored full_hash is unverified again.
			if err := agent.RebaseNodeTx(ctx, q, existing, agent.NodeRebase{
				FilePath:          targetPath,
				FileName:          fileName,
				StorageLocationID: loc.ID,
				MtimeUnix:         in.Body.MtimeUnix,
				SizeBytes:         in.Body.SizeBytes,
			}); err != nil {
				return err
			}
			if setHash {
				if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{
					ID:       existing.ID,
					FullHash: in.Body.FullHash,
				}); err != nil {
					return err
				}
				// Asserted by the device: authorises nothing until
				// internal/rehash re-reads the file (#505).
				if err := db.RecordFullHashSource(ctx, q, existing.ID, in.Body.FullHash, db.HashSourceAgent); err != nil {
					return err
				}
			} else if existing.FullHash != nil && *existing.FullHash != "" && existing.IndexingStatus != "INDEXED_FULL" {
				if err := q.UpdateMediaNodeFullHash(ctx, sqlcgen.UpdateMediaNodeFullHashParams{
					ID:       existing.ID,
					FullHash: existing.FullHash,
				}); err != nil {
					return err
				}
			}
			out.Body.ID = existing.ID
			out.Body.NodeUUID = existing.NodeUuid
			out.Body.StorageLocationID = loc.ID
			out.Body.FilePath = targetPath
			out.Body.Status = "REBASED"
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		// Unknown node: agent is the source of truth for an offline staged file; create node!
		var nullFullHash *string
		if in.Body.FullHash != nil && *in.Body.FullHash != "" {
			// A live node already holding these bytes would make the
			// insert below fail on ux_media_nodes_live_full_hash -- that
			// used to surface as a 500 on every retry. Answer 409 with
			// the existing node's UUID instead.
			// ByFullHash: this check exists for the unique index, which only
			// the hash of the bytes now on disk can trip.
			if dup, dupErr := q.GetMediaNodeByFullHash(ctx, in.Body.FullHash); dupErr == nil {
				contentConflictUUID = dup.NodeUuid
				return nil
			} else if !errors.Is(dupErr, sql.ErrNoRows) {
				return dupErr
			}
			nullFullHash = in.Body.FullHash
		}
		var rebaseUserID int64
		if pairing, pairErr := q.GetDevicePairingByAgentID(ctx, p.Name); pairErr == nil && pairing.UserID.Valid {
			rebaseUserID = pairing.UserID.Int64
		}
		newNode, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:           in.Body.NodeUUID,
			StorageLocationID:  loc.ID,
			FilePath:           targetPath,
			FileName:           fileName,
			FileExt:            fileExt,
			SizeBytes:          in.Body.SizeBytes,
			MtimeUnix:          mtime,
			FastHash:           in.Body.FastHash,
			FullHash:           nullFullHash,
			Phash:              sql.NullInt64{},
			IndexingStatus:     pipeline.IndexingStatusFor(nullFullHash),
			GraphStatus:        "UNLINKED",
			LifecycleState:     "ACTIVE",
			OriginalDocumentID: sql.NullString{},
			DocumentID:         sql.NullString{},
			DerivedFromID:      sql.NullString{},
			CapturedAtUnix:     sql.NullInt64{},
			CameraModel:        sql.NullString{},
			FilenameStem:       sql.NullString{},
			CameraSerial:       sql.NullString{},
			LensModel:          sql.NullString{},
			UploadedByUserID:   sql.NullInt64{Int64: rebaseUserID, Valid: rebaseUserID != 0},
		})
		if err != nil {
			// Lost a race with a concurrent insert of the same content.
			if isLiveFullHashConflict(err) {
				// ByFullHash: names the row that tripped the unique index.
				if dup, dupErr := q.GetMediaNodeByFullHash(ctx, in.Body.FullHash); dupErr == nil {
					contentConflictUUID = dup.NodeUuid
					return nil
				}
			}
			return err
		}
		if err := q.SetNodeCreator(ctx, sqlcgen.SetNodeCreatorParams{NodeUuid: in.Body.NodeUUID, AgentID: p.Name}); err != nil {
			return err
		}
		if err := q.SetDeviceNodeOrigin(ctx, sqlcgen.SetDeviceNodeOriginParams{NodeID: newNode.ID, AgentID: p.Name}); err != nil {
			return err
		}
		if err := db.RecordFullHashSource(ctx, q, newNode.ID, nullFullHash, db.HashSourceAgent); err != nil {
			return err
		}
		if err := dirty.MarkTx(ctx, q, newNode.ID); err != nil {
			return err
		}

		createdNode = newNode
		out.Body.ID = newNode.ID
		out.Body.NodeUUID = newNode.NodeUuid
		out.Body.StorageLocationID = loc.ID
		out.Body.FilePath = targetPath
		out.Body.Status = "CREATED"
		return nil
	})
	if isLivePathConflict(err) {
		return nil, apierr.New(http.StatusConflict, apierr.CodePathConflict, "another node already holds the target path")
	}
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "rebase operation failed", err)
	}
	if retiredNode {
		// ARCHIVED or TRASHED: both read as "no live asset with this UUID".
		return nil, apierr.New(http.StatusNotFound, apierr.CodeNodeNotFound, "asset not found")
	}
	if notOwner {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeNotNodeOwner, "node was not created by this device")
	}
	if hashConflict {
		return nil, apierr.New(http.StatusConflict, apierr.CodeHashConflict, "node already has a different fullHash")
	}
	if contentConflictUUID != "" {
		return nil, newAgentContentConflict(contentConflictUUID)
	}
	if createdNode.ID != 0 && s.engine != nil {
		n := graph.ToNode(createdNode)
		_, _, _ = s.engine.ResolveAndCommit(ctx, n)
		_, _ = s.engine.ResolveDependents(ctx, n, nil)
	}

	return out, nil
}
