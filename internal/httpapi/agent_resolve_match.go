package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// Server-side matching of the Resolve clips a device could not identify, by
// fast hash and size. A fast hash is not proof of content, so the matched
// node is never named in a response: the device only gets counts.

const (
	resolveFastHashConfidence = 0.95
	resolveMatchedByFastHash  = "fast_hash"
)

// errResolveDryRun rolls a dry run's transaction back after all of its work.
var errResolveDryRun = errors.New("resolve snapshot dry run")

// resolveMember is one edge a timeline wants: a membership with its source,
// plus the other paths matched to that same source.
type resolveMember struct {
	ResolveSnapshotMembership
	byFastHash bool     // the source was matched by the server
	aliases    []string // further fast-hash-matched paths with this source
}

func (m resolveMember) paths() []string {
	return append([]string{m.MediaFilePath}, m.aliases...)
}

func (m resolveMember) matchedCount() int {
	if m.byFastHash {
		return 1 + len(m.aliases)
	}
	return len(m.aliases)
}

func validateResolveEvidence(m ResolveSnapshotMembership) error {
	var ev struct {
		MediaFilePath string `json:"mediaFilePath"`
		TimelineID    string `json:"timelineId"`
	}
	if err := json.Unmarshal(m.EvidenceJSON, &ev); err != nil || ev.MediaFilePath != m.MediaFilePath || ev.TimelineID != m.TimelineID {
		return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "Resolve evidence path/timeline does not match membership", err)
	}
	return nil
}

// validateResolveClipMatch checks the fast-hash fields of a membership without
// a sourceNodeUuid, normalizing the hash, and reports whether it has both.
func validateResolveClipMatch(m *ResolveSnapshotMembership) (bool, error) {
	m.FastHash = strings.ToLower(strings.TrimSpace(m.FastHash))
	if m.FastHash != "" && !isHexChars(m.FastHash, 16) {
		return false, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "fastHash must be 16 hexadecimal characters")
	}
	if m.SizeBytes < 0 {
		return false, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "sizeBytes must not be negative")
	}
	if m.FastHash == "" || m.SizeBytes == 0 {
		return false, nil
	}
	if len(m.EvidenceJSON) > 0 && string(m.EvidenceJSON) != "null" {
		if err := validateResolveEvidence(*m); err != nil {
			return false, err
		}
	}
	return true, nil
}

// matchResolveClips returns the members that match exactly one live node, with
// SourceNodeUUID set to it. Originals outrank published copies, which hold the
// same bytes (the rule of graph's reference candidates).
func (s *Server) matchResolveClips(ctx context.Context, members []ResolveSnapshotMembership) ([]ResolveSnapshotMembership, error) {
	if len(members) == 0 {
		return nil, nil
	}
	var matched []ResolveSnapshotMembership
	err := s.db.ReadTx(ctx, func(q *sqlcgen.Queries) error {
		for _, m := range members {
			rows, err := q.ListResolveClipCandidates(ctx, sqlcgen.ListResolveClipCandidatesParams{FastHash: m.FastHash, SizeBytes: m.SizeBytes})
			if err != nil {
				return fmt.Errorf("list clip candidates: %w", err)
			}
			var originals, copies []string
			for _, row := range rows {
				if row.IsCopy != 0 {
					copies = append(copies, row.NodeUuid)
				} else {
					originals = append(originals, row.NodeUuid)
				}
			}
			if len(originals) == 0 {
				originals = copies
			}
			if len(originals) != 1 {
				continue
			}
			m.SourceNodeUUID = originals[0]
			matched = append(matched, m)
		}
		return nil
	})
	return matched, err
}

// addResolveMatches folds the matched members into desired, one entry per
// source and timeline. An entry the device identified itself wins; among
// matches, the smallest path does, so the same input gives the same evidence.
func addResolveMatches(desired map[string]map[string]resolveMember, matched []ResolveSnapshotMembership) {
	slices.SortFunc(matched, func(a, b ResolveSnapshotMembership) int {
		return strings.Compare(a.MediaFilePath, b.MediaFilePath)
	})
	primary := make(map[string]string) // timeline + source -> desired path
	for tl, members := range desired {
		for path, m := range members {
			primary[tl+"\x00"+m.SourceNodeUUID] = path
		}
	}
	for _, m := range matched {
		key := m.TimelineID + "\x00" + m.SourceNodeUUID
		if path, ok := primary[key]; ok {
			entry := desired[m.TimelineID][path]
			entry.aliases = append(entry.aliases, m.MediaFilePath)
			desired[m.TimelineID][path] = entry
			continue
		}
		if desired[m.TimelineID] == nil {
			desired[m.TimelineID] = make(map[string]resolveMember)
		}
		desired[m.TimelineID][m.MediaFilePath] = resolveMember{ResolveSnapshotMembership: m, byFastHash: true}
		primary[key] = m.MediaFilePath
	}
}

// resolveEvidence is the evidence_json to store for m. A member no fast-hash
// match touches keeps the device's bytes. Otherwise every matched path is
// recorded in mediaFilePaths, as are paths the stored edge already names that
// this snapshot lists without identifying them: those paths protect the edge,
// so a pass that matches fewer clips does not remove it later.
func resolveEvidence(m resolveMember, stored string, unidentified map[string]bool) (string, error) {
	var old struct {
		MatchedBy      string   `json:"matchedBy"`
		MediaFilePath  string   `json:"mediaFilePath"`
		MediaFilePaths []string `json:"mediaFilePaths"`
		FastHashPaths  []string `json:"fastHashPaths"`
	}
	if stored != "" && json.Unmarshal([]byte(stored), &old) != nil {
		old.MatchedBy, old.FastHashPaths = "", nil
	}
	touched := m.byFastHash || len(m.aliases) > 0
	if !touched && old.MatchedBy != resolveMatchedByFastHash && len(old.FastHashPaths) == 0 {
		return string(m.EvidenceJSON), nil
	}
	var carried []string
	for _, path := range append(old.MediaFilePaths, old.MediaFilePath) {
		if unidentified[path] {
			carried = append(carried, path)
		}
	}
	if !touched && len(carried) == 0 {
		return string(m.EvidenceJSON), nil
	}

	ev := map[string]any{}
	if len(m.EvidenceJSON) > 0 && string(m.EvidenceJSON) != "null" {
		var err error
		if ev, err = decodeResolveEvidence(m.EvidenceJSON); err != nil {
			return "", err
		}
	} else {
		ev["mediaFilePath"], ev["timelineId"] = m.MediaFilePath, m.TimelineID
	}
	if m.byFastHash {
		ev["matchedBy"] = resolveMatchedByFastHash
	} else {
		// Marks an edge the device identified that also covers matched paths.
		ev["fastHashPaths"] = sortedUnique(append(slices.Clone(m.aliases), carried...))
	}
	if extra := append(slices.Clone(m.aliases), carried...); len(extra) > 0 {
		paths := append(extra, m.MediaFilePath)
		ev["mediaFilePaths"] = sortedUnique(append(paths, stringValues(ev["mediaFilePaths"])...))
	}
	encoded, err := json.Marshal(ev)
	return string(encoded), err
}

// addResolvePaths records in stored evidence the paths it does not name yet,
// returning stored unchanged when it names them all.
func addResolvePaths(stored string, paths []string) (string, error) {
	ev, err := decodeResolveEvidence([]byte(stored))
	if err != nil {
		return "", err
	}
	known := stringValues(ev["mediaFilePaths"])
	if primary, ok := ev["mediaFilePath"].(string); ok {
		known = append(known, primary)
	}
	var added []string
	for _, path := range paths {
		if !slices.Contains(known, path) {
			added = append(added, path)
		}
	}
	if len(added) == 0 {
		return stored, nil
	}
	ev["mediaFilePaths"] = sortedUnique(append(known, added...))
	ev["fastHashPaths"] = sortedUnique(append(added, stringValues(ev["fastHashPaths"])...))
	encoded, err := json.Marshal(ev)
	return string(encoded), err
}

func decodeResolveEvidence(raw []byte) (map[string]any, error) {
	ev := map[string]any{}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&ev); err != nil {
		return nil, fmt.Errorf("decode Resolve evidence: %w", err)
	}
	return ev, nil
}

// stringValues is the strings of a decoded JSON array.
func stringValues(v any) []string {
	values, _ := v.([]any)
	var out []string
	for _, value := range values {
		if s, ok := value.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func sortedUnique(values []string) []string {
	slices.Sort(values)
	return slices.Compact(values)
}
