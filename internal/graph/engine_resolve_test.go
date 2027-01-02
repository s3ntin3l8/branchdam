package graph

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

func TestResolveDependentsPreservesHumanReviewedEdges(t *testing.T) {
	database := openTestDB(t)
	loc := seedLocation(t, database)
	ctx := context.Background()

	oldMaster := seedNode(t, database, loc, nodeFixture{
		Path: "/x/IMG_5000.CR2", FileName: "IMG_5000.CR2", FileExt: ".cr2",
	})
	rejectedChild := seedNode(t, database, loc, nodeFixture{
		Path: "/x/IMG_5000_edit.jpg", FileName: "IMG_5000_edit.jpg", FileExt: ".jpg",
	})
	confirmedChild := seedNode(t, database, loc, nodeFixture{
		Path: "/x/IMG_5000_v2.jpg", FileName: "IMG_5000_v2.jpg", FileExt: ".jpg",
	})

	// Seed human REJECTED edge (node remains UNLINKED) and human CONFIRMED edge (node is LINKED).
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		rej, err := q.UpsertMediaEdge(ctx, sqlcgen.UpsertMediaEdgeParams{
			SourceNodeID:     oldMaster.ID,
			TargetNodeID:     rejectedChild.ID,
			RelationshipType: "FINAL_EXPORT",
			Confidence:       0.60,
			Tier:             2,
			Resolver:         "filename_stem",
			EvidenceJson:     `{}`,
			ReviewState:      "NEEDS_REVIEW",
		})
		if err != nil {
			return err
		}
		if _, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{
			ID:         rej.ID,
			ReviewedBy: sql.NullString{String: "operator", Valid: true},
		}); err != nil {
			return err
		}
		conf, err := q.UpsertMediaEdge(ctx, sqlcgen.UpsertMediaEdgeParams{
			SourceNodeID:     oldMaster.ID,
			TargetNodeID:     confirmedChild.ID,
			RelationshipType: "FINAL_EXPORT",
			Confidence:       0.60,
			Tier:             2,
			Resolver:         "filename_stem",
			EvidenceJson:     `{}`,
			ReviewState:      "NEEDS_REVIEW",
		})
		if err != nil {
			return err
		}
		if _, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{
			ID:         conf.ID,
			ReviewedBy: sql.NullString{String: "operator", Valid: true},
		}); err != nil {
			return err
		}
		return q.UpdateMediaNodeGraphStatus(ctx, sqlcgen.UpdateMediaNodeGraphStatusParams{
			ID: confirmedChild.ID, GraphStatus: "LINKED",
		})
	}); err != nil {
		t.Fatalf("seed human edges: %v", err)
	}

	// Late-arriving master with same stem triggers ResolveDependents.
	newMaster := seedNode(t, database, loc, nodeFixture{
		Path: "/y/IMG_5000.DNG", FileName: "IMG_5000.DNG", FileExt: ".dng",
	})
	eng := NewEngine(database, nil, FilenameStemResolver{})
	if _, err := eng.ResolveDependents(ctx, asGraphNode(newMaster), nil); err != nil {
		t.Fatalf("ResolveDependents: %v", err)
	}

	// Both human-reviewed edges must remain untouched.
	rejEdge, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID: oldMaster.ID, TargetNodeID: rejectedChild.ID, RelationshipType: "FINAL_EXPORT",
	})
	if err != nil {
		t.Fatalf("get rejected edge: %v", err)
	}
	if rejEdge.ReviewState != "REJECTED" {
		t.Fatalf("rejected edge review_state = %q, want REJECTED", rejEdge.ReviewState)
	}

	confEdge, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID: oldMaster.ID, TargetNodeID: confirmedChild.ID, RelationshipType: "FINAL_EXPORT",
	})
	if err != nil {
		t.Fatalf("get confirmed edge: %v", err)
	}
	if confEdge.ReviewState != "CONFIRMED" {
		t.Fatalf("confirmed edge review_state = %q, want CONFIRMED", confEdge.ReviewState)
	}

	// And the UNLINKED child did get a new edge to the late-arriving master.
	newEdge, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID: newMaster.ID, TargetNodeID: rejectedChild.ID, RelationshipType: "FINAL_EXPORT",
	})
	if err != nil {
		t.Fatalf("expected new edge from late-arriving master to unlinked child: %v", err)
	}
	if newEdge.ReviewState != "NEEDS_REVIEW" {
		t.Fatalf("new edge review_state = %q, want NEEDS_REVIEW", newEdge.ReviewState)
	}
}

func TestResolveDependentsReferenceCap(t *testing.T) {
	database := openTestDB(t)
	loc := seedLocation(t, database)
	ctx := context.Background()

	const total = ReferenceCandidateCap + 25
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		for i := range total {
			p := fmt.Sprintf("/proj/p_%03d.dam.json", i)
			n, err := q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
				NodeUuid:          uuid.NewString(),
				StorageLocationID: loc,
				FilePath:          p,
				FileName:          filepath.Base(p),
				FileExt:           ".dam.json",
				IndexingStatus:    "INDEXED_SHALLOW",
				GraphStatus:       "UNLINKED",
				LifecycleState:    "ACTIVE",
			})
			if err != nil {
				return err
			}
			if err := q.InsertNodeReference(ctx, sqlcgen.InsertNodeReferenceParams{
				NodeID:       n.ID,
				RefBaseName:  "COMMON.MOV",
				RawReference: "/raw/COMMON.MOV",
				Role:         "media",
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed references: %v", err)
	}

	rows, err := database.Reader.ListUnlinkedNodesByReferenceBaseName(ctx, sqlcgen.ListUnlinkedNodesByReferenceBaseNameParams{
		RefBaseName: "COMMON.MOV",
		Limit:       ReferenceCandidateCap,
	})
	if err != nil {
		t.Fatalf("ListUnlinkedNodesByReferenceBaseName: %v", err)
	}
	if len(rows) != ReferenceCandidateCap {
		t.Fatalf("len(rows) = %d, want capped at %d", len(rows), ReferenceCandidateCap)
	}
}

func TestResolveDependentsEvidenceReferences(t *testing.T) {
	database := openTestDB(t)
	loc := seedLocation(t, database)
	ctx := context.Background()

	var dep sqlcgen.MediaNode
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		dep, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.NewString(),
			StorageLocationID: loc,
			FilePath:          "virtual://resolve/tl-1",
			FileName:          "Main Timeline",
			FileExt:           "",
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		if err != nil {
			return err
		}
		_, err = InsertEvidenceReferences(ctx, q, dep.ID, []byte(`{"mediaFilePaths":["/workstation/clips/A001_C001.mov"]}`))
		return err
	}); err != nil {
		t.Fatalf("seed virtual node + evidence refs: %v", err)
	}

	eng := NewEngine(database, nil,
		NewProjectSidecarResolver(nil, nil),
		XMPOriginalDocumentIDResolver{},
		FilenameStemResolver{},
		HeuristicSpatialTemporalResolver{},
	)

	// Before master arrives, virtual node stays UNLINKED.
	if _, created, err := eng.ResolveAndCommit(ctx, asGraphNode(dep)); err != nil {
		t.Fatalf("initial ResolveAndCommit: %v", err)
	} else if created != 0 {
		t.Fatalf("initial created = %d, want 0", created)
	}

	// Late-arriving master is inserted; ResolveDependents links the virtual node.
	master := seedNode(t, database, loc, nodeFixture{
		Path: "/archive/A001_C001.mov", FileName: "A001_C001.mov", FileExt: ".mov",
	})
	created, err := eng.ResolveDependents(ctx, asGraphNode(master), nil)
	if err != nil {
		t.Fatalf("ResolveDependents: %v", err)
	}
	if created != 1 {
		t.Fatalf("created = %d, want 1", created)
	}

	edges, err := database.Reader.ListEdgesByTarget(ctx, dep.ID)
	if err != nil {
		t.Fatalf("ListEdgesByTarget: %v", err)
	}
	if len(edges) != 1 {
		t.Fatalf("len(edges) = %d, want 1", len(edges))
	}
	if edges[0].SourceNodeID != master.ID || edges[0].RelationshipType != "PROJECT_SIDECAR" || edges[0].ReviewState != "AUTO_ACCEPTED" {
		t.Fatalf("unexpected edge: %+v", edges[0])
	}

	updated, err := database.Reader.GetMediaNodeByID(ctx, dep.ID)
	if err != nil {
		t.Fatalf("GetMediaNodeByID: %v", err)
	}
	if updated.GraphStatus != "LINKED" {
		t.Fatalf("graph_status = %q, want LINKED", updated.GraphStatus)
	}

	// Ambiguous basename (two masters with same FileName, neither matching RawReference path) is skipped.
	master2 := seedNode(t, database, loc, nodeFixture{
		Path: "/archive2/A001_C001.mov", FileName: "A001_C001.mov", FileExt: ".mov",
	})
	var ambigDep sqlcgen.MediaNode
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		ambigDep, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.NewString(),
			StorageLocationID: loc,
			FilePath:          "virtual://resolve/tl-2",
			FileName:          "Ambig Timeline",
			FileExt:           "",
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		if err != nil {
			return err
		}
		_, err = InsertEvidenceReferences(ctx, q, ambigDep.ID, []byte(`{"mediaFilePaths":["/other/A001_C001.mov"]}`))
		return err
	}); err != nil {
		t.Fatalf("seed ambiguous virtual node: %v", err)
	}
	if _, err := eng.ResolveDependents(ctx, asGraphNode(master2), nil); err != nil {
		t.Fatalf("ResolveDependents (ambiguous): %v", err)
	}
	ambigEdges, err := database.Reader.ListEdgesByTarget(ctx, ambigDep.ID)
	if err != nil {
		t.Fatalf("ListEdgesByTarget (ambiguous): %v", err)
	}
	if len(ambigEdges) != 0 {
		t.Fatalf("ambiguous virtual node got %d edges, want 0", len(ambigEdges))
	}
}

func TestResolveEvidenceReferences_AppliesPathRewrites(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	loc := seedLocation(t, database)

	// Two masters share the same filename so basename fallback is ambiguous;
	// only applying pathRewrites resolves the operator's path unambiguously.
	_ = seedNode(t, database, loc, nodeFixture{
		Path: "/archive/shoot1/clip.mov", FileName: "clip.mov", FileExt: ".mov",
	})
	target := seedNode(t, database, loc, nodeFixture{
		Path: "/archive/shoot2/clip.mov", FileName: "clip.mov", FileExt: ".mov",
	})

	var dep sqlcgen.MediaNode
	if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
		var err error
		dep, err = q.InsertMediaNode(ctx, sqlcgen.InsertMediaNodeParams{
			NodeUuid:          uuid.NewString(),
			StorageLocationID: loc,
			FilePath:          "virtual://resolve/tl-rewrite",
			FileName:          "Rewrite Timeline",
			FileExt:           "",
			IndexingStatus:    "INDEXED_SHALLOW",
			GraphStatus:       "UNLINKED",
			LifecycleState:    "ACTIVE",
		})
		if err != nil {
			return err
		}
		_, err = InsertEvidenceReferences(ctx, q, dep.ID, []byte(`{"mediaFilePaths":["D:\\Footage\\shoot2\\clip.mov"]}`))
		return err
	}); err != nil {
		t.Fatalf("seed virtual node: %v", err)
	}

	eng := NewEngine(database, nil,
		NewProjectSidecarResolver([]config.PathRewrite{{From: "D:/Footage", To: "/archive"}}, nil),
		XMPOriginalDocumentIDResolver{},
		FilenameStemResolver{},
		HeuristicSpatialTemporalResolver{},
	)

	_, created, err := eng.ResolveAndCommit(ctx, asGraphNode(dep))
	if err != nil {
		t.Fatalf("ResolveAndCommit: %v", err)
	}
	if created != 1 {
		t.Fatalf("created = %d, want 1", created)
	}

	edges, err := database.Reader.ListEdgesByTarget(ctx, dep.ID)
	if err != nil {
		t.Fatalf("ListEdgesByTarget: %v", err)
	}
	if len(edges) != 1 || edges[0].SourceNodeID != target.ID || edges[0].RelationshipType != "PROJECT_SIDECAR" {
		t.Fatalf("unexpected edges: %+v (want source %d)", edges, target.ID)
	}
}

func TestFinalExportSuppressesOtherPairCandidates(t *testing.T) {
	database := openTestDB(t)
	ctx := context.Background()
	locationID := seedLocation(t, database)

	master := seedNode(t, database, locationID, nodeFixture{Path: "/master.jpg", FileName: "master.jpg", FileExt: "jpg", FastHash: strings.Repeat("1", 16)})
	export := seedNode(t, database, locationID, nodeFixture{Path: "/export.jpg", FileName: "export.jpg", FileExt: "jpg", FastHash: strings.Repeat("2", 16)})
	other := seedNode(t, database, locationID, nodeFixture{Path: "/other.jpg", FileName: "other.jpg", FileExt: "jpg", FastHash: strings.Repeat("3", 16)})

	seedFinalExport := func(src, dst int64, state string) sqlcgen.MediaEdge {
		t.Helper()
		var edge sqlcgen.MediaEdge
		err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
			var err error
			createState := "AUTO_ACCEPTED"
			if state == "NEEDS_REVIEW" {
				createState = "NEEDS_REVIEW"
			}
			resolver := "immich_export"
			if state == "INACTIVE" {
				resolver = "resolve_project_db"
			}
			edge, err = q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
				SourceNodeID: src, TargetNodeID: dst, RelationshipType: "FINAL_EXPORT",
				Confidence: 0.90, Tier: 1, Resolver: resolver, EvidenceJson: "{}", ReviewState: createState,
			})
			if err != nil {
				return err
			}
			switch state {
			case "CONFIRMED":
				if _, err := q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: edge.ID}); err != nil {
					return err
				}
			case "REJECTED":
				if _, err := q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: edge.ID}); err != nil {
					return err
				}
			case "INACTIVE":
				if err := q.InactivateResolveEdge(ctx, edge.ID); err != nil {
					return err
				}
			}
			if state != "AUTO_ACCEPTED" && state != "NEEDS_REVIEW" {
				edge, err = q.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
					SourceNodeID: src, TargetNodeID: dst, RelationshipType: "FINAL_EXPORT",
				})
			}
			return err
		})
		if err != nil {
			t.Fatalf("seed FINAL_EXPORT (%s): %v", state, err)
		}
		return edge
	}

	// 1. AUTO_ACCEPTED FINAL_EXPORT (master -> export) suppresses DERIVED_FROM
	// in same direction, any candidate in reverse direction, and logs no warning,
	// while still allowing same-direction FINAL_EXPORT refresh and unrelated pairs.
	seedFinalExport(master.ID, export.ID, "AUTO_ACCEPTED")

	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, nil))
	eng := NewEngine(database, log, fixedCandidateResolver{Candidate{
		ParentID: master.ID, ChildID: export.ID, Rel: "DERIVED_FROM", Confidence: 0.85, Tier: 2,
		Resolver: "filename_stem", Evidence: map[string]any{},
	}})
	if edges, created, err := eng.ResolveAndCommit(ctx, asGraphNode(export)); err != nil {
		t.Fatalf("ResolveAndCommit same-dir DERIVED_FROM: %v", err)
	} else if len(edges) != 0 || created != 0 {
		t.Fatalf("expected same-dir DERIVED_FROM to be skipped, got edges=%+v created=%d", edges, created)
	}

	engRev := NewEngine(database, log, fixedCandidateResolver{Candidate{
		ParentID: export.ID, ChildID: master.ID, Rel: "DERIVED_FROM", Confidence: 0.85, Tier: 2,
		Resolver: "filename_stem", Evidence: map[string]any{},
	}})
	if edges, created, err := engRev.ResolveAndCommit(ctx, asGraphNode(master)); err != nil {
		t.Fatalf("ResolveAndCommit reverse DERIVED_FROM: %v", err)
	} else if len(edges) != 0 || created != 0 {
		t.Fatalf("expected reverse DERIVED_FROM to be skipped, got edges=%+v created=%d", edges, created)
	}

	engRevExport := NewEngine(database, log, fixedCandidateResolver{Candidate{
		ParentID: export.ID, ChildID: master.ID, Rel: "FINAL_EXPORT", Confidence: 0.95, Tier: 2,
		Resolver: "filename_stem", Evidence: map[string]any{},
	}})
	if edges, created, err := engRevExport.ResolveAndCommit(ctx, asGraphNode(master)); err != nil {
		t.Fatalf("ResolveAndCommit reverse FINAL_EXPORT: %v", err)
	} else if len(edges) != 0 || created != 0 {
		t.Fatalf("expected reverse FINAL_EXPORT to be skipped, got edges=%+v created=%d", edges, created)
	}

	if logBuf.Len() != 0 {
		t.Errorf("expected no log warnings for skipped candidates, got %q", logBuf.String())
	}

	// Same-direction FINAL_EXPORT may still refresh the existing AUTO_ACCEPTED edge.
	engRefresh := NewEngine(database, log, fixedCandidateResolver{Candidate{
		ParentID: master.ID, ChildID: export.ID, Rel: "FINAL_EXPORT", Confidence: 0.99, Tier: 1,
		Resolver: "immich_export", Evidence: map[string]any{"refreshed": true},
	}})
	if edges, created, err := engRefresh.ResolveAndCommit(ctx, asGraphNode(export)); err != nil {
		t.Fatalf("ResolveAndCommit same-dir FINAL_EXPORT refresh: %v", err)
	} else if len(edges) != 1 || created != 0 || edges[0].Confidence != 0.99 {
		t.Fatalf("expected refreshed FINAL_EXPORT edge, got edges=%+v created=%d", edges, created)
	}

	// Unrelated pair (master -> other) is not suppressed.
	engOther := NewEngine(database, log, fixedCandidateResolver{Candidate{
		ParentID: master.ID, ChildID: other.ID, Rel: "DERIVED_FROM", Confidence: 0.85, Tier: 2,
		Resolver: "filename_stem", Evidence: map[string]any{},
	}})
	if edges, created, err := engOther.ResolveAndCommit(ctx, asGraphNode(other)); err != nil {
		t.Fatalf("ResolveAndCommit unrelated pair: %v", err)
	} else if len(edges) != 1 || created != 1 {
		t.Fatalf("expected unrelated pair edge to commit, got edges=%+v created=%d", edges, created)
	}

	// 2. CONFIRMED FINAL_EXPORT (other -> export) suppresses other candidates,
	// and leaves the human CONFIRMED row unchanged.
	confirmedEdge := seedFinalExport(other.ID, export.ID, "CONFIRMED")
	engConfirmed := NewEngine(database, log, fixedCandidateResolver{Candidate{
		ParentID: other.ID, ChildID: export.ID, Rel: "DERIVED_FROM", Confidence: 0.85, Tier: 2,
		Resolver: "filename_stem", Evidence: map[string]any{},
	}})
	if edges, created, err := engConfirmed.ResolveAndCommit(ctx, asGraphNode(export)); err != nil {
		t.Fatalf("ResolveAndCommit under CONFIRMED FINAL_EXPORT: %v", err)
	} else if len(edges) != 0 || created != 0 {
		t.Fatalf("expected candidate under CONFIRMED FINAL_EXPORT to be skipped, got edges=%+v created=%d", edges, created)
	}
	engConfirmedRefresh := NewEngine(database, log, fixedCandidateResolver{Candidate{
		ParentID: other.ID, ChildID: export.ID, Rel: "FINAL_EXPORT", Confidence: 0.99, Tier: 1,
		Resolver: "other_resolver", Evidence: map[string]any{},
	}})
	if _, _, err := engConfirmedRefresh.ResolveAndCommit(ctx, asGraphNode(export)); err != nil {
		t.Fatalf("ResolveAndCommit same-dir FINAL_EXPORT on CONFIRMED: %v", err)
	}
	gotConfirmed, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID: other.ID, TargetNodeID: export.ID, RelationshipType: "FINAL_EXPORT",
	})
	if err != nil {
		t.Fatalf("GetMediaEdgeBySourceTargetRel CONFIRMED: %v", err)
	}
	if gotConfirmed.ReviewState != "CONFIRMED" || gotConfirmed.Confidence != confirmedEdge.Confidence || gotConfirmed.Resolver != confirmedEdge.Resolver {
		t.Errorf("CONFIRMED edge was mutated: got %+v, want %+v", gotConfirmed, confirmedEdge)
	}

	// 3. REJECTED FINAL_EXPORT (rejectedSrc -> rejectedDst) does NOT suppress other
	// candidates, and the human REJECTED row remains unchanged.
	rejectedSrc := seedNode(t, database, locationID, nodeFixture{Path: "/rej_src.jpg", FileName: "rej_src.jpg", FileExt: "jpg", FastHash: strings.Repeat("4", 16)})
	rejectedDst := seedNode(t, database, locationID, nodeFixture{Path: "/rej_dst.jpg", FileName: "rej_dst.jpg", FileExt: "jpg", FastHash: strings.Repeat("5", 16)})
	rejectedEdge := seedFinalExport(rejectedSrc.ID, rejectedDst.ID, "REJECTED")
	engUnderRejected := NewEngine(database, log, fixedCandidateResolver{Candidate{
		ParentID: rejectedSrc.ID, ChildID: rejectedDst.ID, Rel: "DERIVED_FROM", Confidence: 0.85, Tier: 2,
		Resolver: "filename_stem", Evidence: map[string]any{},
	}})
	if edges, created, err := engUnderRejected.ResolveAndCommit(ctx, asGraphNode(rejectedDst)); err != nil {
		t.Fatalf("ResolveAndCommit under REJECTED FINAL_EXPORT: %v", err)
	} else if len(edges) != 1 || created != 1 {
		t.Fatalf("expected candidate under REJECTED FINAL_EXPORT to commit, got edges=%+v created=%d", edges, created)
	}
	engRejectedRefresh := NewEngine(database, log, fixedCandidateResolver{Candidate{
		ParentID: rejectedSrc.ID, ChildID: rejectedDst.ID, Rel: "FINAL_EXPORT", Confidence: 0.99, Tier: 1,
		Resolver: "other_resolver", Evidence: map[string]any{},
	}})
	if _, _, err := engRejectedRefresh.ResolveAndCommit(ctx, asGraphNode(rejectedDst)); err != nil {
		t.Fatalf("ResolveAndCommit same-dir FINAL_EXPORT on REJECTED: %v", err)
	}
	gotRejected, err := database.Reader.GetMediaEdgeBySourceTargetRel(ctx, sqlcgen.GetMediaEdgeBySourceTargetRelParams{
		SourceNodeID: rejectedSrc.ID, TargetNodeID: rejectedDst.ID, RelationshipType: "FINAL_EXPORT",
	})
	if err != nil {
		t.Fatalf("GetMediaEdgeBySourceTargetRel REJECTED: %v", err)
	}
	if gotRejected.ReviewState != "REJECTED" || gotRejected.Confidence != rejectedEdge.Confidence || gotRejected.Resolver != rejectedEdge.Resolver {
		t.Errorf("REJECTED edge was mutated: got %+v, want %+v", gotRejected, rejectedEdge)
	}

	// 4. Active NEEDS_REVIEW FINAL_EXPORT does NOT suppress other candidates.
	nrSrc := seedNode(t, database, locationID, nodeFixture{Path: "/nr_src.jpg", FileName: "nr_src.jpg", FileExt: "jpg", FastHash: strings.Repeat("6", 16)})
	nrDst := seedNode(t, database, locationID, nodeFixture{Path: "/nr_dst.jpg", FileName: "nr_dst.jpg", FileExt: "jpg", FastHash: strings.Repeat("7", 16)})
	seedFinalExport(nrSrc.ID, nrDst.ID, "NEEDS_REVIEW")
	engUnderNR := NewEngine(database, log, fixedCandidateResolver{Candidate{
		ParentID: nrSrc.ID, ChildID: nrDst.ID, Rel: "DERIVED_FROM", Confidence: 0.85, Tier: 2,
		Resolver: "filename_stem", Evidence: map[string]any{},
	}})
	if edges, created, err := engUnderNR.ResolveAndCommit(ctx, asGraphNode(nrDst)); err != nil {
		t.Fatalf("ResolveAndCommit under NEEDS_REVIEW FINAL_EXPORT: %v", err)
	} else if len(edges) != 1 || created != 1 {
		t.Fatalf("expected candidate under NEEDS_REVIEW FINAL_EXPORT to commit, got edges=%+v created=%d", edges, created)
	}

	// 5. Deactivated (is_active = 0) AUTO_ACCEPTED FINAL_EXPORT does NOT suppress other candidates.
	inactSrc := seedNode(t, database, locationID, nodeFixture{Path: "/inact_src.jpg", FileName: "inact_src.jpg", FileExt: "jpg", FastHash: strings.Repeat("8", 16)})
	inactDst := seedNode(t, database, locationID, nodeFixture{Path: "/inact_dst.jpg", FileName: "inact_dst.jpg", FileExt: "jpg", FastHash: strings.Repeat("9", 16)})
	seedFinalExport(inactSrc.ID, inactDst.ID, "INACTIVE")
	engUnderInactive := NewEngine(database, log, fixedCandidateResolver{Candidate{
		ParentID: inactSrc.ID, ChildID: inactDst.ID, Rel: "DERIVED_FROM", Confidence: 0.85, Tier: 2,
		Resolver: "filename_stem", Evidence: map[string]any{},
	}})
	if edges, created, err := engUnderInactive.ResolveAndCommit(ctx, asGraphNode(inactDst)); err != nil {
		t.Fatalf("ResolveAndCommit under inactive FINAL_EXPORT: %v", err)
	} else if len(edges) != 1 || created != 1 {
		t.Fatalf("expected candidate under inactive FINAL_EXPORT to commit, got edges=%+v created=%d", edges, created)
	}
}
