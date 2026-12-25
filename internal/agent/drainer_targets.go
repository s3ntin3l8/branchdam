package agent

import (
	"encoding/json"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// eventTarget is what storage.Guard said about the path an event names.
type eventTarget struct {
	loc       storage.Location
	cleanPath string
	err       error
}

// resolveEventTarget runs the guard for ev's path, if it names one. It must
// be called before the event's writer transaction opens: the guard resolves
// symlinks and stats Tier-3 targets, which can block for minutes on a stale
// NFS or SMB mount, and the writer pool has a single connection.
//
// It reports nothing itself. A payload that does not decode, an empty path or
// a nil guard yields the zero value, and the apply function refuses each of
// those before it reads the target. A guard error is carried in the result so
// the apply function returns it at the point where it matters: an event that
// is acknowledged anyway (an aliased UUID, say) is not failed for its target.
func (d *Drainer) resolveEventTarget(ev sqlcgen.ListPendingAgentEventsRow) eventTarget {
	if d.guard == nil {
		return eventTarget{}
	}
	var path string
	resolve := d.guard.ResolveUntrusted
	switch ev.EventType {
	case EventNodeCreated:
		var p NodeCreatedPayload
		if json.Unmarshal([]byte(ev.PayloadJson), &p) != nil {
			return eventTarget{}
		}
		path = p.FilePath
	case EventVirtualNodeCreated:
		var p VirtualNodeCreated
		if json.Unmarshal([]byte(ev.PayloadJson), &p) != nil {
			return eventTarget{}
		}
		path = p.FilePath
	case EventNodeMoved:
		var p NodeMovedPayload
		if json.Unmarshal([]byte(ev.PayloadJson), &p) != nil {
			return eventTarget{}
		}
		path, resolve = p.NewFilePath, d.rebaseResolver()
	case EventPathRebased:
		var p PathRebasedPayload
		if json.Unmarshal([]byte(ev.PayloadJson), &p) != nil {
			return eventTarget{}
		}
		path, resolve = p.TargetFilePath, d.rebaseResolver()
	}
	if path == "" {
		return eventTarget{}
	}
	var t eventTarget
	t.loc, t.cleanPath, t.err = resolve(path)
	return t
}

// rebaseResolver returns resolveRebaseTarget bound to the drainer's guard, or
// the test override.
func (d *Drainer) rebaseResolver() func(string) (storage.Location, string, error) {
	if d.resolveRebase != nil {
		return d.resolveRebase
	}
	return func(path string) (storage.Location, string, error) {
		return resolveRebaseTarget(d.guard, path)
	}
}

// resolveRebaseTarget resolves path via guard and applies the Tier-3
// exemption decided in issue #167: a target resolving to a writable
// location is allowed unconditionally; a target resolving to a read-only
// tier is refused *unless* it is specifically TIER3_MASTER_ARCHIVE and the
// file already exists there (checked via guard.Exists, a pure stat -- see
// its doc comment for why this never performs a write against the
// archive). Tier 3 is writable by default; `readOnly: true` is opt-in for
// archive-only deployments. This is the spec §9-required
// "LOCAL_STAGING -> CENTRAL_TIER3" scenario: once the workstation agent has
// copied the bytes into the archive itself, the server may record that
// location, but branchDAM's own code still never writes, renames, or deletes
// a Tier-3 file when read-only. Any other read-only tier has no such exemption
// and stays hard-refused. The returned path is the canonical spelling of path
// (storage.Guard.ResolveUntrusted), the only one a caller may store.
func resolveRebaseTarget(guard *storage.Guard, path string) (storage.Location, string, error) {
	loc, cleanPath, err := guard.ResolveUntrusted(path)
	if err != nil {
		return storage.Location{}, "", fmt.Errorf("%w: rebase target %q is not usable: %v", ErrMalformedPayload, path, err)
	}
	if !loc.ReadOnly && loc.Tier != "TIER3_MASTER_ARCHIVE" {
		return loc, cleanPath, nil
	}
	if loc.Tier != "TIER3_MASTER_ARCHIVE" {
		return storage.Location{}, "", fmt.Errorf("%w: rebase target %q resolves to read-only tier %s", ErrReadOnlyRebase, path, loc.Tier)
	}
	exists, err := guard.Exists(cleanPath)
	if err != nil {
		return storage.Location{}, "", fmt.Errorf("%w: checking whether rebase target %q already exists: %v", ErrMalformedPayload, path, err)
	}
	if !exists {
		return storage.Location{}, "", fmt.Errorf("%w: rebase target %q resolves to read-only tier %s and no file exists there yet -- the bytes must already be copied into the archive before the server can rebase the record", ErrArchiveFileNotYetPresent, path, loc.Tier)
	}
	return loc, cleanPath, nil
}
