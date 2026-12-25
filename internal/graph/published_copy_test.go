package graph

import (
	"context"
	"testing"
)

type copyLookup struct {
	Lookup
	named  []Node
	copies map[int64]bool
}

func (l copyLookup) ByPath(context.Context, string) (*Node, error)          { return nil, nil }
func (l copyLookup) ByPreviousPath(context.Context, string) ([]Node, error) { return nil, nil }
func (l copyLookup) ByFileName(context.Context, string) ([]Node, error)     { return l.named, nil }
func (l copyLookup) IsPublishedCopy(_ context.Context, id int64) (bool, error) {
	return l.copies[id], nil
}

func TestReferenceByNameAndPublishedCopies(t *testing.T) {
	for _, tc := range []struct {
		name     string
		resolver string
		nodes    []Node
		want     int64
	}{
		{"manifest skips the copy", renderManifestResolver, []Node{{ID: 1}, {ID: 9}}, 1},
		{"manifest never takes a copy", renderManifestResolver, []Node{{ID: 9}}, 0},
		{"project skips the copy", "project_sidecar", []Node{{ID: 1}, {ID: 9}}, 1},
		{"project takes a lone copy", "project_sidecar", []Node{{ID: 9}}, 9},
		{"two originals stay ambiguous", "project_sidecar", []Node{{ID: 1}, {ID: 2}, {ID: 9}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := copyLookup{named: tc.nodes, copies: map[int64]bool{9: true}}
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
