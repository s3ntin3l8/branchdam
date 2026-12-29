package faces

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// pair joins a RAW to a still by a CAMERA_PAIR edge (RAW -> still).
func (e *env) pair(raw, still int64, state string) int64 {
	e.t.Helper()
	var id int64
	e.tx(func(q *sqlcgen.Queries) error {
		ed, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: raw, TargetNodeID: still, RelationshipType: "CAMERA_PAIR",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: state,
		})
		id = ed.ID
		return err
	})
	return id
}

func (e *env) reject(edge int64) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.RejectMediaEdge(context.Background(), sqlcgen.RejectMediaEdgeParams{ID: edge})
		return err
	})
}

func (e *env) name(node int64, person string) {
	e.t.Helper()
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(context.Background(), q, e.clusterOf(node, 0), person)
		return err
	})
}

func (e *env) backlog() int64 {
	e.t.Helper()
	n, err := e.db.Reader.CountFaceScanBacklog(context.Background(), sqlcgen.CountFaceScanBacklogParams{
		Model: e.cfg.Model, Sampling: e.cfg.Sampling(),
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestCameraPairScannedOnce(t *testing.T) {
	e := newEnv(t)
	raw, _ := e.node(".dng", e.locID, []int{1})
	still, _ := e.node(".jpg", e.locID, []int{1})
	lone, _ := e.node(".arw", e.locID, []int{2})
	proxy, _ := e.node(".jpg", e.locID, []int{9})
	e.pair(raw, still, "AUTO_ACCEPTED")
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := q.CreateMediaEdge(context.Background(), sqlcgen.CreateMediaEdgeParams{
			SourceNodeID: raw, TargetNodeID: proxy, RelationshipType: "PROXY_OF",
			Confidence: 0.95, Tier: 2, Resolver: "filename_stem", EvidenceJson: "{}", ReviewState: "AUTO_ACCEPTED",
		})
		return err
	})
	if s := e.run(); s.Done != 2 {
		t.Fatalf("scanned %+v, want the still and the unpaired RAW", s)
	}
	if len(e.appearances(raw)) != 0 || len(e.appearances(lone)) != 1 {
		t.Fatalf("paired RAW scanned or lone RAW skipped")
	}
	if n := e.backlog(); n != 0 {
		t.Fatalf("backlog = %d", n)
	}
	e.name(still, "Anna")
	// The RAW and its proxy show the JPEG's person.
	for _, id := range []int64{raw, proxy} {
		if got := e.people(id); got["Anna"] != "faces_proxy" {
			t.Fatalf("node %d people = %v", id, got)
		}
	}
	if s := e.run(); s.Done != 0 {
		t.Fatalf("rescanned %+v", s)
	}
}

func TestCameraPairRawScannedAfterStillGoes(t *testing.T) {
	for _, how := range []string{"trashed", "missing", "rejected"} {
		t.Run(how, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			raw, _ := e.node(".dng", e.locID, []int{1})
			still, _ := e.node(".jpg", e.locID, []int{1})
			edge := e.pair(raw, still, "AUTO_ACCEPTED")
			e.run()
			e.name(still, "Anna")
			if how == "rejected" {
				e.reject(edge)
			} else {
				e.tx(func(q *sqlcgen.Queries) error {
					if how == "trashed" {
						return q.MarkNodeTrashed(ctx, still)
					}
					return q.MarkNodeMissing(ctx, still)
				})
			}
			if s := e.run(); s.Done != 1 {
				t.Fatalf("scanned %+v, want the RAW", s)
			}
			if got := e.people(raw); got["Anna"] != "faces" {
				t.Fatalf("RAW people = %v, want its own; %+v / still %+v", got, e.appearances(raw), e.appearances(still))
			}
		})
	}
}

// The RAW arrives first and is scanned; once its JPEG is scanned too, the
// RAW's automatic faces go and the person is counted once.
func TestCameraPairRawBeforeJPEG(t *testing.T) {
	e := newEnv(t)
	raw, _ := e.node(".dng", e.locID, []int{1})
	e.run()
	e.name(raw, "Anna")
	// A second automatic face of nobody in particular.
	stranger, _ := e.node(".dng", e.locID, []int{5})
	e.run()
	still, _ := e.node(".jpg", e.locID, []int{1})
	still2, _ := e.node(".jpg", e.locID, []int{5})
	e.pair(raw, still, "AUTO_ACCEPTED")
	e.pair(stranger, still2, "AUTO_ACCEPTED")
	// One RAW per writer transaction: every batch is complete by itself.
	if _, err := e.worker(WithBatchSize(1)).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.checkSums()
	// Naming made the RAW's face a person's own: it stays.
	if len(e.appearances(raw)) != 1 {
		t.Fatalf("decided face removed: %v", e.appearances(raw))
	}
	if len(e.appearances(stranger)) != 0 {
		t.Fatalf("automatic face kept: %v", e.appearances(stranger))
	}
	if got := e.people(raw); got["Anna"] == "" {
		t.Fatalf("RAW people = %v", got)
	}
	if _, err := e.db.Reader.GetFaceScanState(context.Background(), raw); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("RAW scan state kept: %v", err)
	}
}

// Human decisions on a paired RAW's faces survive: rejected and assigned
// faces stay, and a named or hidden person is never left without a face.
func TestCameraPairKeepsDecisions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	rejected, _ := e.node(".dng", e.locID, []int{1})
	named, _ := e.node(".dng", e.locID, []int{2})
	hidden, _ := e.node(".dng", e.locID, []int{3})
	auto, _ := e.node(".dng", e.locID, []int{4})
	autoTwin, _ := e.node(".mov", e.locID, []int{4})
	// A second Ben elsewhere, so rejecting leaves the group (and the
	// rejection) in place.
	e.node(".mov", e.locID, []int{1})
	e.run()
	var rejCluster, namedCluster, hiddenCluster int64
	rejCluster = e.clusterOf(rejected, 0)
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := NameClusterTx(ctx, q, rejCluster, "Ben")
		return err
	})
	e.tx(func(q *sqlcgen.Queries) error {
		_, err := RejectTx(ctx, q, e.appearances(rejected)[0].ID)
		return err
	})
	// Named and hidden through the group only: the faces themselves stay
	// automatic.
	namedCluster = e.clusterOf(named, 0)
	hiddenCluster = e.clusterOf(hidden, 0)
	e.tx(func(q *sqlcgen.Queries) error {
		if err := q.SetFaceClusterName(ctx, sqlcgen.SetFaceClusterNameParams{ID: namedCluster, PersonName: sql.NullString{String: "Cara", Valid: true}}); err != nil {
			return err
		}
		_, err := SetHiddenTx(ctx, q, hiddenCluster, true)
		return err
	})
	for i, raw := range []int64{rejected, named, hidden, auto} {
		still, _ := e.node(".jpg", e.locID, []int{20 + i})
		e.pair(raw, still, "AUTO_ACCEPTED")
	}
	e.name(autoTwin, "Dan")
	e.run()
	for name, id := range map[string]int64{"rejected": rejected, "named": named, "hidden": hidden} {
		if len(e.appearances(id)) != 1 {
			t.Errorf("%s: face removed", name)
		}
	}
	// Dan was named through another asset, so the RAW's face was named with
	// the group and is Dan's by a person's decision: it stays too.
	if len(e.appearances(auto)) != 1 {
		t.Errorf("assigned face removed: %v", e.appearances(auto))
	}
	for _, c := range []int64{namedCluster, hiddenCluster} {
		if _, err := e.db.Reader.GetFaceCluster(ctx, c); err != nil {
			t.Errorf("cluster %d gone: %v", c, err)
		}
	}
	if s := e.run(); s.Done != 0 {
		t.Fatalf("rescanned %+v", s)
	}
}

// A RAW whose pair ends is rescanned without losing what a person decided.
func TestCameraPairRescanAfterRejectKeepsDecisions(t *testing.T) {
	e := newEnv(t)
	raw, _ := e.node(".dng", e.locID, []int{1})
	e.run()
	e.name(raw, "Anna")
	still, _ := e.node(".jpg", e.locID, []int{7})
	edge := e.pair(raw, still, "AUTO_ACCEPTED")
	e.run()
	e.reject(edge)
	e.run()
	a := e.appearances(raw)
	if len(a) != 1 || a[0].PersonName.String != "Anna" || a[0].AssignedBy.String != "user" {
		t.Fatalf("appearances = %+v", a)
	}
}

// Two stills: the lowest node id stands in; a still that is no candidate
// (on an exports tier) covers nothing.
func TestCameraPairStillChoice(t *testing.T) {
	e := newEnv(t)
	raw, _ := e.node(".dng", e.locID, []int{1})
	first, _ := e.node(".jpg", e.locID, []int{1})
	second, _ := e.node(".heic", e.locID, []int{2})
	exported, _ := e.node(".dng", e.locID, []int{3})
	export, _ := e.node(".jpg", e.expID, []int{3})
	e.pair(raw, second, "AUTO_ACCEPTED")
	e.pair(raw, first, "AUTO_ACCEPTED")
	e.pair(exported, export, "AUTO_ACCEPTED")
	e.run()
	e.name(first, "Anna")
	e.name(second, "Ben")
	if got := e.people(raw); len(got) != 1 || got["Anna"] == "" {
		t.Fatalf("RAW people = %v, want only the first still's", got)
	}
	if len(e.appearances(exported)) != 1 {
		t.Fatalf("RAW with an exports-tier JPEG was not scanned")
	}
}

// A face a person moved into an unnamed group has no assigned_by, and is
// still their decision.
func TestCameraPairKeepsFaceMovedToUnnamedGroup(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	raw, _ := e.node(".dng", e.locID, []int{1})
	other, _ := e.node(".mov", e.locID, []int{2})
	e.run()
	moved, target := e.appearances(raw)[0].ID, e.appearances(other)[0].ClusterID.Int64
	if err := e.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		_, err := MoveTx(ctx, q, moved, target)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	still, _ := e.node(".jpg", e.locID, []int{1})
	e.pair(raw, still, "AUTO_ACCEPTED")
	e.run()
	if got := e.appearances(raw); len(got) != 1 || got[0].ID != moved {
		t.Fatalf("moved face removed: %+v", got)
	}
}
