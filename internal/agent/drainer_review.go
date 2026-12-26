package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/publish/dirty"
	"github.com/s3ntin3l8/branchdam/internal/retire"
)

// "Hide and review" device deletes (docs/curation.md 6.3): an open
// DEVICE_DELETE candidate hides the file from Immich. No file is touched.

// currentVersion follows node to the version that replaced it, if any.
func currentVersion(ctx context.Context, q *sqlcgen.Queries, node sqlcgen.MediaNode) (sqlcgen.MediaNode, error) {
	seen := map[int64]bool{}
	for node.SupersededBy.Valid && !seen[node.ID] {
		seen[node.ID] = true
		next, err := q.GetMediaNodeByID(ctx, node.SupersededBy.Int64)
		if err != nil {
			return node, fmt.Errorf("load successor of node %d: %w", node.ID, err)
		}
		node = next
	}
	return node, nil
}

// openDeviceDelete lists node for review on behalf of agentID. A file that
// cannot be on the list (trashed, a companion, a published copy) is only
// audited as ignored.
func (d *Drainer) openDeviceDelete(ctx context.Context, q *sqlcgen.Queries, agentID string, node sqlcgen.MediaNode) error {
	node, err := currentVersion(ctx, q, node)
	if err != nil {
		return err
	}
	facts, err := retire.LoadFactsFor(ctx, q, []int64{node.ID})
	if err != nil {
		return err
	}
	if _, ok := facts.Reason(retire.TriggerDeviceDelete, node.ID, retire.Evidence{}); !ok {
		return d.auditDeviceDeletion(ctx, q, agentID, node.ID, audit.EventAgentDeleteIgnored)
	}

	c, err := q.GetOpenRetireCandidate(ctx, sqlcgen.GetOpenRetireCandidateParams{
		NodeID: node.ID, TriggerName: retire.TriggerDeviceDelete,
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if err := q.InsertRetireCandidate(ctx, sqlcgen.InsertRetireCandidateParams{
			NodeID: node.ID, TriggerName: retire.TriggerDeviceDelete,
			EvidenceJson: retire.Evidence{AgentIDs: []string{agentID}}.String(),
		}); err != nil {
			return fmt.Errorf("list deleted node %d: %w", node.ID, err)
		}
		if err := dirty.MarkTx(ctx, q, node.ID); err != nil {
			return err
		}
	case err != nil:
		return fmt.Errorf("read device delete of node %d: %w", node.ID, err)
	default:
		evidence := retire.ParseEvidence(c.EvidenceJson)
		if slices.Contains(evidence.AgentIDs, agentID) {
			return nil
		}
		evidence.AgentIDs = append(evidence.AgentIDs, agentID)
		if err := q.SetRetireEvidence(ctx, sqlcgen.SetRetireEvidenceParams{ID: c.ID, EvidenceJson: evidence.String()}); err != nil {
			return fmt.Errorf("add device to delete of node %d: %w", node.ID, err)
		}
	}
	return d.auditDeviceDeletion(ctx, q, agentID, node.ID, audit.EventAgentDeleteReview)
}

// restoreDeviceDelete takes agentID's delete off the node's open candidate
// and withdraws it once no device is left. done reports that the restore is
// fully handled and audited; it is false when this device has no open delete,
// or the file was also trashed and the trash restore still has to run.
func (d *Drainer) restoreDeviceDelete(ctx context.Context, q *sqlcgen.Queries, agentID string, node sqlcgen.MediaNode) (done bool, err error) {
	node, err = currentVersion(ctx, q, node)
	if err != nil {
		return false, err
	}
	c, err := q.GetOpenRetireCandidate(ctx, sqlcgen.GetOpenRetireCandidateParams{
		NodeID: node.ID, TriggerName: retire.TriggerDeviceDelete,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read device delete of node %d: %w", node.ID, err)
	}
	evidence := retire.ParseEvidence(c.EvidenceJson)
	i := slices.Index(evidence.AgentIDs, agentID)
	if i < 0 {
		return false, nil
	}
	evidence.AgentIDs = slices.Delete(evidence.AgentIDs, i, i+1)

	if len(evidence.AgentIDs) > 0 {
		if err := q.SetRetireEvidence(ctx, sqlcgen.SetRetireEvidenceParams{ID: c.ID, EvidenceJson: evidence.String()}); err != nil {
			return false, fmt.Errorf("remove device from delete of node %d: %w", node.ID, err)
		}
		if node.LifecycleState == "TRASHED" {
			return false, nil
		}
		return true, d.auditDeviceRestore(ctx, q, agentID, node.ID, audit.EventAgentRestoreIgnored, "deleted_by_other_device")
	}
	if _, err := q.ResolveRetireCandidate(ctx, sqlcgen.ResolveRetireCandidateParams{ID: c.ID, State: retire.StateWithdrawn}); err != nil {
		return false, fmt.Errorf("withdraw device delete of node %d: %w", node.ID, err)
	}
	if err := dirty.MarkTx(ctx, q, node.ID); err != nil {
		return false, err
	}
	if node.LifecycleState == "TRASHED" {
		return false, nil
	}
	return true, d.auditDeviceRestore(ctx, q, agentID, node.ID, audit.EventAgentRestoreApplied, "")
}
