package graph

import (
	"context"
	"testing"
)

type copyLookup struct {
	Lookup
	exact  *Node
	moved  []Node
	named  []Node
	copies map[int64]bool
}

func (l copyLookup) ByPath(context.Context, string) (*Node, error)          { return l.exact, nil }
func (l copyLookup) ByPreviousPath(context.Context, string) ([]Node, error) { return l.moved, nil }
func (l copyLookup) ByFileName(context.Context, string) ([]Node, error)     { return l.named, nil }
func (l copyLookup) IsPublishedCopy(_ context.Context, id int64) (bool, error) {
	return l.copies[id], nil
}

func TestReferenceByNameAndPublishedCopies(t *testing.T) {
	// A full lookup result with one original: filtering leaves a single match
	// that the cap may have made look unique.
	capped := func(size int) ([]Node, map[int64]bool) {
		nodes, copies := []Node{{ID: 1}}, map[int64]bool{}
		for id := int64(2); len(nodes) < size; id++ {
			nodes, copies[id] = append(nodes, Node{ID: id}), true
		}
		return nodes, copies
	}
	cappedNames, nameCopies := capped(FileNameCandidateCap)
	cappedMoves, moveCopies := capped(previousPathCandidateCap)

	for _, tc := range []struct {
		name     string
		resolver string
		lookup   copyLookup
		want     int64
	}{
		{"manifest skips the copy", renderManifestResolver, copyLookup{named: []Node{{ID: 1}, {ID: 9}}}, 1},
		{"manifest never takes a copy", renderManifestResolver, copyLookup{named: []Node{{ID: 9}}}, 0},
		{"project skips the copy", "project_sidecar", copyLookup{named: []Node{{ID: 1}, {ID: 9}}}, 1},
		{"project takes a lone copy", "project_sidecar", copyLookup{named: []Node{{ID: 9}}}, 9},
		{"two originals stay ambiguous", "project_sidecar", copyLookup{named: []Node{{ID: 1}, {ID: 2}, {ID: 9}}}, 0},
		{"manifest skips an exact path to a copy", renderManifestResolver, copyLookup{exact: &Node{ID: 9}}, 0},
		{"project follows an exact path to a copy", "project_sidecar", copyLookup{exact: &Node{ID: 9}}, 9},
		{"evidence follows an exact path to a copy", "evidence_reference", copyLookup{exact: &Node{ID: 9}}, 9},
		{"capped names are not unique", renderManifestResolver, copyLookup{named: cappedNames, copies: nameCopies}, 0},
		{"capped previous paths are not unique", renderManifestResolver, copyLookup{moved: cappedMoves, copies: moveCopies}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := tc.lookup
			if lookup.copies == nil {
				lookup.copies = map[int64]bool{9: true}
			}
			var got int64
			if n := resolveReferenceTarget(context.Background(), `D:\x\a.jpg`, "/p", 0, nil, lookup, tc.resolver); n != nil {
				got = n.ID
			}
			if got != tc.want {
				t.Fatalf("target = %d, want %d", got, tc.want)
			}
		})
	}
}
