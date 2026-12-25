package pipeline

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/publish"
)

type groupFixture struct {
	t        *testing.T
	db       *db.DB
	location int64
}

// save commits name with fastHash and returns the node now at its path.
func (f groupFixture) save(name, fastHash string) sqlcgen.MediaNode {
	f.t.Helper()
	ctx := context.Background()
	path := "/lib/" + name
	if _, err := Commit(ctx, f.db, f.location, []Result{{
		Path: path, FileName: name, FileExt: name[strings.LastIndex(name, ".")+1:],
		Size: 100, ModTime: time.Now(), FastHash: fastHash,
	}}, 0); err != nil {
		f.t.Fatalf("Commit: %v", err)
	}
	node, err := f.db.Reader.GetLatestNodeByPath(ctx, path)
	if err != nil {
		f.t.Fatalf("GetLatestNodeByPath: %v", err)
	}
	return node
}

// link adds an edge as a resolver writes it.
func (f groupFixture) link(source, target int64, rel, state string) {
	f.t.Helper()
	if err := f.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: source, TargetNodeID: target, RelationshipType: rel,
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: state,
		})
		return err
	}); err != nil {
		f.t.Fatalf("CreateMediaEdge: %v", err)
	}
}

// edge adds an edge a person confirmed or rejected.
func (f groupFixture) edge(source, target int64, rel, state string) {
	f.t.Helper()
	ctx := context.Background()
	if err := f.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		edge, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: source, TargetNodeID: target, RelationshipType: rel,
			Confidence: 0.9, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "NEEDS_REVIEW",
		})
		if err != nil {
			return err
		}
		if state == "REJECTED" {
			_, err = q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: edge.ID})
		} else {
			_, err = q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: edge.ID})
		}
		return err
	}); err != nil {
		f.t.Fatalf("seed edge: %v", err)
	}
}

// group returns id's group root and member ids.
func (f groupFixture) group(id int64) (int64, []int64) {
	f.t.Helper()
	g, err := publish.LoadGroup(context.Background(), f.db.Reader, id, false)
	if err != nil {
		f.t.Fatalf("LoadGroup: %v", err)
	}
	ids := make([]int64, 0, len(g.Members))
	for _, m := range g.Members {
		ids = append(ids, m.ID)
	}
	return g.Root, ids
}

func (f groupFixture) wantGroup(id, root int64, members ...int64) {
	f.t.Helper()
	slices.Sort(members)
	gotRoot, got := f.group(id)
	if gotRoot != root || !slices.Equal(got, members) {
		f.t.Fatalf("group of %d = root %d members %v, want root %d members %v", id, gotRoot, got, root, members)
	}
}

func newGroupFixture(t *testing.T) groupFixture {
	t.Helper()
	database := openTestDB(t)
	return groupFixture{t: t, db: database, location: seedLocation(t, database, "TIER3_MASTER_ARCHIVE", false)}
}

func TestCommit_SupersedeKeepsPublishGroup(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{"DERIVED_FROM", "FINAL_EXPORT", "CAMERA_PAIR"} {
		t.Run(rel, func(t *testing.T) {
			t.Parallel()
			f := newGroupFixture(t)
			original := f.save("a.dng", "1111111111111111")
			edit := f.save("a_edit.jpg", "2222222222222222")
			f.edge(original.ID, edit.ID, rel, "CONFIRMED")

			original2 := f.save("a.dng", "3333333333333333")
			f.wantGroup(edit.ID, original2.ID, original2.ID, edit.ID)

			edit2 := f.save("a_edit.jpg", "4444444444444444")
			f.wantGroup(original2.ID, original2.ID, original2.ID, edit2.ID)
			if edit2.ID == edit.ID {
				t.Fatal("edit was not superseded")
			}

			// Both re-saved: the edge is on two superseded nodes.
			original3 := f.save("a.dng", "5555555555555555")
			f.wantGroup(edit2.ID, original3.ID, original3.ID, edit2.ID)
		})
	}
}

// The second supersede site: the predecessor was soft-deleted, so its
// successor is inserted archived. Restoring it must find it in the group.
func TestCommit_ArchivedSuccessorKeepsPublishGroup(t *testing.T) {
	t.Parallel()
	for name, resaveOriginal := range map[string]bool{"original": true, "edit": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newGroupFixture(t)
			original := f.save("a.dng", "1111111111111111")
			edit := f.save("a_edit.jpg", "2222222222222222")
			f.edge(original.ID, edit.ID, "DERIVED_FROM", "CONFIRMED")
			resaved := edit
			if resaveOriginal {
				resaved = original
			}
			if err := f.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.ArchiveMediaNode(ctx, resaved.ID) }); err != nil {
				t.Fatalf("ArchiveMediaNode: %v", err)
			}

			successor := f.save(resaved.FileName, "3333333333333333")
			if successor.ID == resaved.ID || successor.LifecycleState != "ARCHIVED" {
				t.Fatalf("successor = %+v, want a new archived node", successor)
			}
			if err := f.db.InTx(ctx, func(q *sqlcgen.Queries) error { return q.UntrashNode(ctx, successor.ID) }); err != nil {
				t.Fatalf("restore: %v", err)
			}
			if resaveOriginal {
				f.wantGroup(edit.ID, successor.ID, successor.ID, edit.ID)
			} else {
				f.wantGroup(original.ID, original.ID, original.ID, successor.ID)
			}
		})
	}
}

func TestCommit_SupersedeKeepsRejection(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	original := f.save("a.dng", "1111111111111111")
	other := f.save("b.jpg", "2222222222222222")
	f.edge(original.ID, other.ID, "DERIVED_FROM", "REJECTED")

	original2 := f.save("a.dng", "3333333333333333")
	f.wantGroup(other.ID, other.ID, other.ID)
	f.wantGroup(original2.ID, original2.ID, original2.ID)

	// A resolver does not know about the rejection and links the new version.
	f.link(original2.ID, other.ID, "DERIVED_FROM", "AUTO_ACCEPTED")
	f.wantGroup(other.ID, other.ID, other.ID)
	f.wantGroup(original2.ID, original2.ID, original2.ID)
}
