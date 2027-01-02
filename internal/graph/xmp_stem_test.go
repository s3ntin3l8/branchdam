package graph

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func TestFilenameStemKeepsXMPSidecarOutOfLineage(t *testing.T) {
	// A rebased node can retain its previous file_ext.
	for _, ext := range []string{"xmp", "jpg"} {
		t.Run(ext, func(t *testing.T) {
			ctx := context.Background()
			database := openTestDB(t)
			loc := seedLocation(t, database)
			dir := t.TempDir()
			raw := seedNode(t, database, loc, nodeFixture{Path: filepath.Join(dir, "A7R07316.ARW"), FileName: "A7R07316.ARW", FileExt: "arw"})
			jpg := seedNode(t, database, loc, nodeFixture{Path: filepath.Join(dir, "A7R07316.JPG"), FileName: "A7R07316.JPG", FileExt: "jpg"})
			xmp := seedNode(t, database, loc, nodeFixture{Path: filepath.Join(dir, "A7R07316.xmp"), FileName: "A7R07316.xmp", FileExt: ext})
			if err := os.WriteFile(xmp.FilePath, []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"/>`), 0o600); err != nil {
				t.Fatal(err)
			}

			lookup := NewLookup(database.Reader)
			guard := storage.NewGuard([]storage.Location{{ID: loc, Name: "test", RootPath: dir, Tier: "TIER2_EXPORTS"}})
			engine := NewEngine(database, nil, NewProjectSidecarResolver(nil, guard), FilenameStemResolver{Guard: guard})
			var foundSidecar, foundExport bool
			for _, row := range []sqlcgen.MediaNode{raw, jpg, xmp} {
				node := ToNode(row)
				candidates, err := (FilenameStemResolver{}).Resolve(ctx, node, lookup)
				if err != nil {
					t.Fatalf("stem candidates for %s: %v", row.FileName, err)
				}
				for _, c := range candidates {
					if c.ParentID == xmp.ID || c.ChildID == xmp.ID {
						t.Errorf("filename_stem proposed an XMP edge for %s: %+v", row.FileName, c)
					}
				}
				edges, _, err := engine.ResolveAndCommit(ctx, node)
				if err != nil {
					t.Fatalf("resolve %s: %v", row.FileName, err)
				}
				for _, e := range edges {
					foundSidecar = foundSidecar || (e.SourceNodeID == raw.ID && e.TargetNodeID == xmp.ID &&
						e.RelationshipType == "PROJECT_SIDECAR" && e.Resolver == "project_sidecar" && e.Confidence == 1)
					foundExport = foundExport || (e.SourceNodeID == raw.ID && e.TargetNodeID == jpg.ID &&
						e.RelationshipType == "FINAL_EXPORT" && e.Resolver == "filename_stem")
				}
			}
			if !foundSidecar || !foundExport {
				t.Fatalf("RAW to XMP sidecar edge found = %t, RAW to JPEG edge found = %t, want both", foundSidecar, foundExport)
			}
		})
	}
}

func TestRetireXMPStemEdges(t *testing.T) {
	for _, xmpIsSource := range []bool{false, true} {
		name := "xmp target"
		if xmpIsSource {
			name = "xmp source"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			database := openTestDB(t)
			loc := seedLocation(t, database)
			seed := func(name, ext string) int64 {
				t.Helper()
				return seedNode(t, database, loc, nodeFixture{
					Path: filepath.Join("/photos", name), FileName: name, FileExt: ext,
				}).ID
			}

			xmpExt := ".XMP"
			if xmpIsSource {
				xmpExt = "arw"
			}
			raw, xmp := seed("A.ARW", "arw"), seed("A.XMP", xmpExt)
			otherRaw, otherXMP, jpg := seed("B.ARW", "arw"), seed("B.xmp", "xmp"), seed("B.JPG", "jpg")
			source, target := raw, xmp
			state := "NEEDS_REVIEW"
			if xmpIsSource {
				source, target = xmp, raw
				state = "AUTO_ACCEPTED"
			}
			edges := []struct {
				id, source, target, active int64
				resolver, state, evidence  string
			}{
				{source: source, target: target, resolver: "filename_stem", state: state, active: 0},
				{source: otherRaw, target: otherXMP, resolver: "filename_stem", state: "CONFIRMED", active: 1},
				{source: otherRaw, target: jpg, resolver: "filename_stem", state: "NEEDS_REVIEW", active: 1},
				{source: jpg, target: otherXMP, resolver: "filename_stem", state: "REJECTED", active: 1},
				{source: otherXMP, target: jpg, resolver: "xmp_original_document_id", state: "AUTO_ACCEPTED", active: 1},
				{source: seed("C.ARW", "arw"), target: seed("C.xmp", "xmp"), resolver: "filename_stem",
					state: "NEEDS_REVIEW", active: 1, evidence: `{"filename_stem":"c"}`},
			}
			if err := database.InTx(ctx, func(q *sqlcgen.Queries) error {
				for i := range edges {
					f := &edges[i]
					initialState := f.state
					if initialState == "CONFIRMED" || initialState == "REJECTED" {
						initialState = "NEEDS_REVIEW"
					}
					evidence := f.evidence
					if evidence == "" {
						evidence = `{"filename_stem":{"filename_stem":"a","same_directory":true}}`
					}
					e, err := q.CreateMediaEdge(ctx, sqlcgen.CreateMediaEdgeParams{
						SourceNodeID: f.source, TargetNodeID: f.target, RelationshipType: "DERIVED_FROM",
						Confidence: 0.90, Tier: 2, Resolver: f.resolver, EvidenceJson: evidence, ReviewState: initialState,
					})
					if err != nil {
						return err
					}
					f.id = e.ID
					operator := sql.NullString{String: "operator", Valid: true}
					switch f.state {
					case "CONFIRMED":
						_, err = q.ConfirmMediaEdge(ctx, sqlcgen.ConfirmMediaEdgeParams{ID: e.ID, ReviewedBy: operator})
					case "REJECTED":
						_, err = q.RejectMediaEdge(ctx, sqlcgen.RejectMediaEdgeParams{ID: e.ID, ReviewedBy: operator})
					}
					if err != nil {
						return err
					}
				}
				for _, id := range []int64{source, target} {
					if err := q.UpdateMediaNodeGraphStatus(ctx, sqlcgen.UpdateMediaNodeGraphStatusParams{
						ID: id, GraphStatus: "NEEDS_REVIEW",
					}); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatalf("seed edges: %v", err)
			}

			if n, err := RetireXMPStemEdges(ctx, database); n != 1 || err != nil {
				t.Fatalf("first retirement = %d, %v, want 1, nil", n, err)
			}
			for _, f := range edges {
				e, err := database.Reader.GetMediaEdge(ctx, f.id)
				if err != nil || e.IsActive != f.active || e.ReviewState != f.state {
					t.Errorf("edge %d active = %d, state = %s, error = %v, want %d, %s, nil",
						f.id, e.IsActive, e.ReviewState, err, f.active, f.state)
				}
			}
			for _, id := range []int64{source, target} {
				status, err := database.Reader.GetMediaNodeGraphStatus(ctx, id)
				if err != nil || status != "UNLINKED" {
					t.Errorf("node %d status = %q, %v, want UNLINKED, nil", id, status, err)
				}
			}
			if fp, err := database.Reader.GetWorkerFingerprint(ctx, xmpStemRetireKey); fp != xmpStemRetireVersion || err != nil {
				t.Fatalf("retirement marker = %q, %v, want %q, nil", fp, err, xmpStemRetireVersion)
			}
			if n, err := RetireXMPStemEdges(ctx, database); n != 0 || err != nil {
				t.Fatalf("second retirement = %d, %v, want 0, nil", n, err)
			}
		})
	}
}
