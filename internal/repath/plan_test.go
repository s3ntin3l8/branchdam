package repath

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "repath.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func createLocation(t *testing.T, database *db.DB, name, root, tier string, readOnly, isVirtual bool) sqlcgen.StorageLocation {
	t.Helper()
	var ro, virt int64
	if readOnly {
		ro = 1
	}
	if isVirtual {
		virt = 1
	}
	var loc sqlcgen.StorageLocation
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		loc, err = q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
			Name:      name,
			RootPath:  root,
			Tier:      tier,
			ReadOnly:  ro,
			IsVirtual: virt,
		})
		return err
	})
	require.NoError(t, err)
	return loc
}

type nodeSeed struct {
	relPath           string
	lifecycleState    string
	capturedAt        *int64
	cameraMake        string
	cameraModel       string
	uploadCapturedAt  *int64
	uploadCameraModel string
	createOnDisk      bool
}

func seedNode(t *testing.T, database *db.DB, loc sqlcgen.StorageLocation, s nodeSeed) sqlcgen.MediaNode {
	t.Helper()
	abs := filepath.Join(loc.RootPath, filepath.FromSlash(s.relPath))
	if s.createOnDisk {
		require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
		require.NoError(t, os.WriteFile(abs, []byte("data"), 0o644))
	}
	state := s.lifecycleState
	if state == "" {
		state = "ACTIVE"
	}
	var capAt sql.NullInt64
	if s.capturedAt != nil {
		capAt = sql.NullInt64{Int64: *s.capturedAt, Valid: true}
	}
	var makeNull, modelNull sql.NullString
	if s.cameraMake != "" {
		makeNull = sql.NullString{String: s.cameraMake, Valid: true}
	}
	if s.cameraModel != "" {
		modelNull = sql.NullString{String: s.cameraModel, Valid: true}
	}

	var uploadCapAt sql.NullInt64
	if s.uploadCapturedAt != nil {
		uploadCapAt = sql.NullInt64{Int64: *s.uploadCapturedAt, Valid: true}
	}
	var uploadModelNull sql.NullString
	if s.uploadCameraModel != "" {
		uploadModelNull = sql.NullString{String: s.uploadCameraModel, Valid: true}
	}

	var node sqlcgen.MediaNode
	err := database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		var err error
		node, err = q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
			NodeUuid:             "uuid-" + s.relPath + "-" + state,
			StorageLocationID:    loc.ID,
			FilePath:             abs,
			FileName:             filepath.Base(abs),
			FileExt:              filepath.Ext(abs),
			SizeBytes:            4,
			MtimeUnix:            1700000000,
			IndexingStatus:       "INDEXED_FULL",
			GraphStatus:          "UNLINKED",
			LifecycleState:       state,
			CapturedAtUnix:       capAt,
			CameraMake:           makeNull,
			CameraModel:          modelNull,
			UploadCapturedAtUnix: uploadCapAt,
			UploadCameraModel:    uploadModelNull,
		})
		return err
	})
	require.NoError(t, err)
	return node
}

func int64Ptr(v int64) *int64 { return &v }

func TestRunner_SplitStemGroup(t *testing.T) {
	for _, tc := range []struct {
		name       string
		source     string
		newSidecar bool
		newPhoto   bool
	}{
		{name: "both target groups move", source: "unsorted"},
		{name: "photo and its companion are already in place", source: "photo"},
		{name: "new same-stem companion blocks the move", source: "unsorted", newSidecar: true},
		{name: "new same-stem photo in its target directory blocks the move", source: "photo", newPhoto: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := openTestDB(t)
			root := t.TempDir()
			loc := createLocation(t, database, "Archive", root, "TIER3_MASTER_ARCHIVE", false, false)
			guard := storage.NewGuard([]storage.Location{{ID: loc.ID, RootPath: root, Tier: loc.Tier}})

			photoSeed := nodeSeed{
				relPath: tc.source + "/X.JPG", capturedAt: int64Ptr(1700000000), createOnDisk: true,
			}
			video := seedNode(t, database, loc, nodeSeed{
				relPath: tc.source + "/X.MP4", capturedAt: int64Ptr(1700000000), createOnDisk: true,
			})
			type testFile struct {
				name, target string
				nodeID       int64
			}
			files := []testFile{
				{"X.MP4", "video", video.ID},
				{"X.MP4.xmp", "video", 0},
			}
			if !tc.newPhoto {
				photo := seedNode(t, database, loc, photoSeed)
				files = append(files, testFile{"X.JPG", "photo", photo.ID}, testFile{"X.JPG.xmp", "photo", 0})
			}
			for _, file := range files {
				if file.nodeID == 0 {
					require.NoError(t, guard.WriteFile(filepath.Join(root, tc.source, file.name), []byte("data"), 0o644))
				}
			}
			params := PlanParams{Location: loc, NamingTemplate: "{media_type}/{original_name}"}
			plan, err := Plan(t.Context(), database.Reader, params)
			require.NoError(t, err)
			wantMoves := 4
			if tc.source == "photo" {
				wantMoves = 2
			}
			require.Equal(t, Counts{Move: wantMoves}, plan.Counts)
			items := make([]ApplyItem, 0, wantMoves)
			for _, item := range plan.Items {
				items = append(items, ApplyItem{
					NodeID: item.NodeID, From: item.From, To: item.To,
					SourceFingerprint: plan.SourceFingerprint(item.From),
				})
			}

			if tc.newSidecar {
				require.NoError(t, guard.WriteFile(filepath.Join(root, tc.source, "x.SRT"), []byte("new"), 0o644))
			}
			if tc.newPhoto {
				seedNode(t, database, loc, photoSeed)
				updated, err := Plan(t.Context(), database.Reader, params)
				require.NoError(t, err)
				assert.Equal(t, plan.Items, updated.Items)
				assert.NotEqual(t, plan.Fingerprint(), updated.Fingerprint())
			}
			runner := NewRunner(database, guard, nil, nil, nil)
			require.NoError(t, runner.Start(t.Context(), ApplyParams{Plan: params, Items: items}))
			runner.Wait()

			status := runner.Status()
			require.Empty(t, status.Error)
			wantSkipped := 0
			changed := tc.newSidecar || tc.newPhoto
			if changed {
				wantSkipped, wantMoves = wantMoves, 0
				for _, item := range status.SkippedItems {
					assert.Equal(t, reasonMismatch, item.Reason)
				}
			}
			if tc.newSidecar {
				assert.FileExists(t, filepath.Join(root, tc.source, "x.SRT"))
			}
			if tc.newPhoto {
				assert.FileExists(t, filepath.Join(root, tc.source, "X.JPG"))
			}
			assert.Equal(t, wantMoves, status.Moved)
			assert.Equal(t, wantSkipped, status.Skipped)
			for _, file := range files {
				wantDir := file.target
				if changed {
					wantDir = tc.source
					assert.NoFileExists(t, filepath.Join(root, file.target, file.name))
				}
				wantPath := filepath.Join(root, wantDir, file.name)
				assert.FileExists(t, wantPath)
				if wantDir != tc.source {
					assert.NoFileExists(t, filepath.Join(root, tc.source, file.name))
				}
				if file.nodeID != 0 {
					node, err := database.Reader.GetMediaNodeByID(t.Context(), file.nodeID)
					require.NoError(t, err)
					assert.Equal(t, wantPath, node.FilePath)
				}
			}
		})
	}
}

func TestRunner_SplitStemGroupRejectsArrivalDuringApply(t *testing.T) {
	database := openTestDB(t)
	root := t.TempDir()
	loc := createLocation(t, database, "Archive", root, "TIER3_MASTER_ARCHIVE", false, false)
	guard := storage.NewGuard([]storage.Location{{ID: loc.ID, RootPath: root, Tier: loc.Tier}})
	for _, file := range []string{"X.JPG", "X.MP4"} {
		seedNode(t, database, loc, nodeSeed{
			relPath: file, capturedAt: int64Ptr(1700000000), createOnDisk: true,
		})
	}
	params := PlanParams{Location: loc, NamingTemplate: "{media_type}/{original_name}"}
	plan, err := Plan(t.Context(), database.Reader, params)
	require.NoError(t, err)
	require.Equal(t, Counts{Move: 2}, plan.Counts)
	var items []ApplyItem
	for _, item := range plan.Items {
		items = append(items, ApplyItem{
			NodeID: item.NodeID, From: item.From, To: item.To,
			SourceFingerprint: plan.SourceFingerprint(item.From),
		})
	}

	var nudges int
	var arrivalErr error
	runner := NewRunner(database, guard, nil, func() {
		nudges++
		// After the photo moved, a different file arrives at its old path.
		if nudges == 2 {
			arrivalErr = guard.WriteFile(filepath.Join(root, "X.JPG"), []byte("new"), 0o644)
		}
	}, nil)
	require.NoError(t, runner.Start(t.Context(), ApplyParams{Plan: params, Items: items}))
	runner.Wait()

	require.NoError(t, arrivalErr)
	status := runner.Status()
	require.Empty(t, status.Error)
	assert.Equal(t, 1, status.Moved)
	require.Equal(t, 1, status.Skipped)
	require.Len(t, status.SkippedItems, 1)
	assert.Equal(t, "X.JPG appeared next to the group; preview again", status.SkippedItems[0].Reason)
	assert.FileExists(t, filepath.Join(root, "photo", "X.JPG"))
	assert.FileExists(t, filepath.Join(root, "X.MP4"))
	assert.NoFileExists(t, filepath.Join(root, "video", "X.MP4"))
}

func TestPlan_IndexedAACUsesOwnTemplate(t *testing.T) {
	database := openTestDB(t)
	root := t.TempDir()
	loc := createLocation(t, database, "Archive", root, "TIER3_MASTER_ARCHIVE", false, false)
	captured := time.Date(2026, 8, 14, 6, 16, 18, 0, time.UTC).Unix()
	for _, file := range []struct{ name, camera string }{
		{"unsorted/notes.JPG", "Camera"},
		{"unsorted/notes.AAC", "Recorder"},
		{"unsorted/notes.AAC.xmp", ""},
	} {
		seedNode(t, database, loc, nodeSeed{
			relPath: file.name, capturedAt: &captured, cameraModel: file.camera, createOnDisk: true,
		})
	}

	plan, err := Plan(t.Context(), database.Reader, PlanParams{
		Location: loc, NamingTemplate: "{yyyy}/{camera_model}/{original_name}",
	})
	require.NoError(t, err)
	require.Equal(t, Counts{Move: 3}, plan.Counts)
	destinations := make(map[string]string)
	for _, item := range plan.Items {
		destinations[item.From] = item.To
	}
	require.Equal(t, map[string]string{
		"unsorted/notes.JPG":     "2026/Camera/notes.JPG",
		"unsorted/notes.AAC":     "2026/Recorder/notes.AAC",
		"unsorted/notes.AAC.xmp": "2026/Recorder/notes.AAC.xmp",
	}, destinations)
}

func TestPlan_GroupingAndPrimarySelection(t *testing.T) {
	database := openTestDB(t)
	root := filepath.Join(t.TempDir(), "archive")
	require.NoError(t, os.MkdirAll(root, 0o755))
	loc := createLocation(t, database, "Archive", root, "TIER3_MASTER_ARCHIVE", false, false)

	// 2025-06-15 12:00:00 UTC
	ts := time.Date(2025, 6, 15, 12, 0, 0, 0, time.UTC).Unix()
	tsOther := time.Date(2025, 6, 16, 12, 0, 0, 0, time.UTC).Unix()

	// RAW and JPEG render from their own metadata. The explicit XMP follows
	// the RAW, and the SRT has no video match so it follows the newer JPEG.
	rawNode := seedNode(t, database, loc, nodeSeed{
		relPath:      "unsorted/IMG_001.CR2",
		capturedAt:   int64Ptr(ts),
		cameraMake:   "Canon",
		cameraModel:  "EOS R5",
		createOnDisk: true,
	})
	jpgNode := seedNode(t, database, loc, nodeSeed{
		relPath:      "unsorted/IMG_001.JPG",
		capturedAt:   int64Ptr(tsOther),
		cameraMake:   "Canon",
		cameraModel:  "Other",
		createOnDisk: true,
	})
	xmpNode := seedNode(t, database, loc, nodeSeed{
		relPath:      "unsorted/IMG_001.CR2.xmp",
		createOnDisk: true,
	})
	srtAbs := filepath.Join(root, "unsorted", "img_001.SRT")
	require.NoError(t, os.WriteFile(srtAbs, []byte("1\n00:00:00,000 --> 00:00:01,000\n"), 0o644))

	// Video (.MP4) + proxy (.LRF) + .SRT -> .MP4 beats .LRF.
	mp4Node := seedNode(t, database, loc, nodeSeed{
		relPath:      "drone/DJI_0001.MP4",
		capturedAt:   int64Ptr(ts),
		cameraMake:   "DJI",
		cameraModel:  "Mavic 3",
		createOnDisk: true,
	})
	lrfNode := seedNode(t, database, loc, nodeSeed{
		relPath:      "drone/DJI_0001.LRF",
		capturedAt:   int64Ptr(tsOther),
		cameraModel:  "LRF_Cam",
		createOnDisk: true,
	})

	// Already in place -> omitted.
	seedNode(t, database, loc, nodeSeed{
		relPath:      "2025/2025-06-15_Sony A7IV/INPLACE.ARW",
		capturedAt:   int64Ptr(ts),
		cameraMake:   "Sony",
		cameraModel:  "Sony A7IV",
		createOnDisk: true,
	})

	res, err := Plan(context.Background(), database.Reader, PlanParams{
		Location:       loc,
		NamingTemplate: "{yyyy}/{yyyy}-{mm}-{dd}_{camera_model}/{original_name}",
	})
	require.NoError(t, err)

	assert.Equal(t, Counts{Move: 6}, res.Counts)
	require.Len(t, res.Items, 6)

	byFrom := make(map[string]Item, len(res.Items))
	for _, it := range res.Items {
		byFrom[it.From] = it
	}

	assert.Equal(t, Item{
		NodeID: mp4Node.ID,
		From:   "drone/DJI_0001.MP4",
		To:     "2025/2025-06-15_Mavic 3/DJI_0001.MP4",
		Status: StatusMove,
	}, byFrom["drone/DJI_0001.MP4"])
	assert.Equal(t, Item{
		NodeID: lrfNode.ID,
		From:   "drone/DJI_0001.LRF",
		To:     "2025/2025-06-15_Mavic 3/DJI_0001.LRF",
		Status: StatusMove,
	}, byFrom["drone/DJI_0001.LRF"])

	assert.Equal(t, Item{
		NodeID: rawNode.ID,
		From:   "unsorted/IMG_001.CR2",
		To:     "2025/2025-06-15_EOS R5/IMG_001.CR2",
		Status: StatusMove,
	}, byFrom["unsorted/IMG_001.CR2"])
	assert.Equal(t, Item{
		NodeID: jpgNode.ID,
		From:   "unsorted/IMG_001.JPG",
		To:     "2025/2025-06-16_Other/IMG_001.JPG",
		Status: StatusMove,
	}, byFrom["unsorted/IMG_001.JPG"])
	assert.Equal(t, Item{
		NodeID: xmpNode.ID,
		From:   "unsorted/IMG_001.CR2.xmp",
		To:     "2025/2025-06-15_EOS R5/IMG_001.CR2.xmp",
		Status: StatusMove,
	}, byFrom["unsorted/IMG_001.CR2.xmp"])
	assert.Equal(t, Item{
		NodeID: 0,
		From:   "unsorted/img_001.SRT",
		To:     "2025/2025-06-16_Other/img_001.SRT",
		Status: StatusMove,
	}, byFrom["unsorted/img_001.SRT"])
}

func TestPlan_SkipsAndCollisionsAndReadOnly(t *testing.T) {
	database := openTestDB(t)
	root := filepath.Join(t.TempDir(), "archive")
	require.NoError(t, os.MkdirAll(root, 0o755))
	loc := createLocation(t, database, "Archive", root, "TIER3_MASTER_ARCHIVE", false, false)

	ts := time.Date(2025, 7, 1, 10, 0, 0, 0, time.UTC).Unix()

	// 1. Missing capture time -> skipped.
	seedNode(t, database, loc, nodeSeed{
		relPath:      "inbox/NO_DATE.JPG",
		cameraModel:  "Cam",
		createOnDisk: true,
	})

	// 2. Group with a project file -> whole group skipped.
	seedNode(t, database, loc, nodeSeed{
		relPath:      "proj/CLIP.MP4",
		capturedAt:   int64Ptr(ts),
		cameraModel:  "Cam",
		createOnDisk: true,
	})
	require.NoError(t, os.WriteFile(filepath.Join(root, "proj", "CLIP.drp"), []byte("<drp/>"), 0o644))

	// 3. Group with a MISSING member -> whole group skipped.
	seedNode(t, database, loc, nodeSeed{
		relPath:      "missing/PAIR.CR2",
		capturedAt:   int64Ptr(ts),
		cameraModel:  "Cam",
		createOnDisk: true,
	})
	seedNode(t, database, loc, nodeSeed{
		relPath:        "missing/PAIR.JPG",
		lifecycleState: "MISSING",
		createOnDisk:   false,
	})

	// 4. Occupied target on disk -> whole group collision.
	seedNode(t, database, loc, nodeSeed{
		relPath:      "dup_disk/OCC.JPG",
		capturedAt:   int64Ptr(ts),
		cameraMake:   "Sony",
		cameraModel:  "A7",
		createOnDisk: true,
	})
	occTarget := filepath.Join(root, "2025", "Sony", "A7", "OCC.JPG")
	require.NoError(t, os.MkdirAll(filepath.Dir(occTarget), 0o755))
	require.NoError(t, os.WriteFile(occTarget, []byte("occupied"), 0o644))

	// 5. Two groups rendering to the same target -> both collision.
	seedNode(t, database, loc, nodeSeed{
		relPath:      "src1/SAME.JPG",
		capturedAt:   int64Ptr(ts),
		cameraMake:   "Sony",
		cameraModel:  "A7",
		createOnDisk: true,
	})
	seedNode(t, database, loc, nodeSeed{
		relPath:      "src2/SAME.JPG",
		capturedAt:   int64Ptr(ts),
		cameraMake:   "Sony",
		cameraModel:  "A7",
		createOnDisk: true,
	})

	res, err := Plan(context.Background(), database.Reader, PlanParams{
		Location:       loc,
		NamingTemplate: "{yyyy}/{camera_make}/{camera_model}/{original_name}",
	})
	require.NoError(t, err)

	// 5 skipped (NO_DATE.JPG, CLIP.MP4, CLIP.drp, PAIR.CR2, PAIR.JPG) + 3 collision (OCC.JPG, src1/SAME.JPG, src2/SAME.JPG) + 1 skipped unindexed occTarget?
	// Note: occTarget on disk is unindexed -> "primary media file is not indexed" -> skipped!
	byFrom := make(map[string]Item, len(res.Items))
	for _, it := range res.Items {
		byFrom[it.From] = it
	}
	assert.Equal(t, StatusSkipped, byFrom["inbox/NO_DATE.JPG"].Status)
	assert.Equal(t, StatusSkipped, byFrom["proj/CLIP.MP4"].Status)
	assert.Equal(t, StatusSkipped, byFrom["proj/CLIP.drp"].Status)
	assert.Equal(t, StatusSkipped, byFrom["missing/PAIR.CR2"].Status)
	assert.Equal(t, StatusSkipped, byFrom["missing/PAIR.JPG"].Status)
	assert.Equal(t, StatusCollision, byFrom["dup_disk/OCC.JPG"].Status)
	assert.Equal(t, StatusCollision, byFrom["src1/SAME.JPG"].Status)
	assert.Equal(t, StatusCollision, byFrom["src2/SAME.JPG"].Status)

	// Read-only location marks movable items read_only.
	loc.ReadOnly = 1
	roRes, err := Plan(context.Background(), database.Reader, PlanParams{
		Location:       loc,
		PathPrefix:     "src1",
		NamingTemplate: "{yyyy}/{camera_make}/{camera_model}/{original_name}",
	})
	require.NoError(t, err)
	assert.Equal(t, Counts{ReadOnly: 1}, roRes.Counts)
	require.Len(t, roRes.Items, 1)
	assert.Equal(t, StatusReadOnly, roRes.Items[0].Status)
	assert.Equal(t, "2025/Sony/A7/SAME.JPG", roRes.Items[0].To)
}

func TestPlan_ValidationErrors(t *testing.T) {
	database := openTestDB(t)
	scratchRoot := filepath.Join(t.TempDir(), "scratch")
	require.NoError(t, os.MkdirAll(scratchRoot, 0o755))
	archiveRoot := filepath.Join(t.TempDir(), "archive")
	require.NoError(t, os.MkdirAll(archiveRoot, 0o755))

	tier1 := createLocation(t, database, "Scratch", scratchRoot, "TIER1_LOCAL_SCRATCH", false, false)
	_, err := Plan(context.Background(), database.Reader, PlanParams{Location: tier1})
	require.ErrorIs(t, err, ErrInvalidLocation)

	virt := createLocation(t, database, "Virtual", "/virtual/archive", "TIER3_MASTER_ARCHIVE", true, true)
	_, err = Plan(context.Background(), database.Reader, PlanParams{Location: virt})
	require.ErrorIs(t, err, ErrInvalidLocation)

	tier3 := createLocation(t, database, "Archive", archiveRoot, "TIER3_MASTER_ARCHIVE", false, false)
	for _, bad := range []string{"../outside", "/etc/passwd", "sub/../../outside"} {
		_, err = Plan(context.Background(), database.Reader, PlanParams{
			Location:   tier3,
			PathPrefix: bad,
		})
		require.ErrorIs(t, err, ErrInvalidPathPrefix, "prefix %q", bad)
	}

	// A file-valued pathPrefix is refused so a group can never be truncated away from its companions.
	require.NoError(t, os.MkdirAll(filepath.Join(archiveRoot, "inbox"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(archiveRoot, "inbox", "DJI_1.MP4"), []byte("mp4"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(archiveRoot, "inbox", "DJI_1.SRT"), []byte("srt"), 0o644))
	_, err = Plan(context.Background(), database.Reader, PlanParams{
		Location:   tier3,
		PathPrefix: "inbox/DJI_1.MP4",
	})
	require.ErrorIs(t, err, ErrInvalidPathPrefix)

	// A pathPrefix whose parent component is a regular file (ENOTDIR) is refused as 422, not a 500.
	require.NoError(t, os.WriteFile(filepath.Join(archiveRoot, "file-parent"), []byte("file"), 0o644))
	_, err = Plan(context.Background(), database.Reader, PlanParams{
		Location:   tier3,
		PathPrefix: "file-parent/sub",
	})
	require.ErrorIs(t, err, ErrInvalidPathPrefix)

	// A symlinked directory inside the root is also refused as pathPrefix.
	require.NoError(t, os.Symlink(filepath.Join(archiveRoot, "inbox"), filepath.Join(archiveRoot, "inbox-link")))
	_, err = Plan(context.Background(), database.Reader, PlanParams{
		Location:   tier3,
		PathPrefix: "inbox-link",
	})
	require.ErrorIs(t, err, ErrInvalidPathPrefix)
}

func TestPlan_TargetSymlinkEscapesRootSkipped(t *testing.T) {
	database := openTestDB(t)
	archiveRoot := filepath.Join(t.TempDir(), "archive")
	require.NoError(t, os.MkdirAll(archiveRoot, 0o755))
	outsideDir := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.MkdirAll(outsideDir, 0o755))

	// Case 1: target's immediate parent ("2025/Cam") is a symlink outside archiveRoot.
	require.NoError(t, os.MkdirAll(filepath.Join(archiveRoot, "2025"), 0o755))
	require.NoError(t, os.Symlink(outsideDir, filepath.Join(archiveRoot, "2025", "Cam")))
	// Case 2: an intermediate ancestor ("2024") is a symlink outside archiveRoot.
	require.NoError(t, os.Symlink(outsideDir, filepath.Join(archiveRoot, "2024")))
	// Case 3: an ancestor ("2023") is a regular file blocking the target directory.
	require.NoError(t, os.WriteFile(filepath.Join(archiveRoot, "2023"), []byte("not-a-dir"), 0o644))
	// Case 4: the target directory itself ("2022/Cam") is a regular file.
	require.NoError(t, os.MkdirAll(filepath.Join(archiveRoot, "2022"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(archiveRoot, "2022", "Cam"), []byte("not-a-dir"), 0o644))

	loc := createLocation(t, database, "Archive", archiveRoot, "TIER3_MASTER_ARCHIVE", false, false)

	t2025 := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC).Unix()
	t2024 := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC).Unix()
	t2023 := time.Date(2023, 6, 1, 12, 0, 0, 0, time.UTC).Unix()
	t2022 := time.Date(2022, 6, 1, 12, 0, 0, 0, time.UTC).Unix()
	seedNode(t, database, loc, nodeSeed{
		relPath:      "inbox/A.JPG",
		capturedAt:   &t2025,
		cameraModel:  "Cam",
		createOnDisk: true,
	})
	seedNode(t, database, loc, nodeSeed{
		relPath:      "inbox/B.JPG",
		capturedAt:   &t2024,
		cameraModel:  "Cam",
		createOnDisk: true,
	})
	// In-place group already at 2024/Cam/INPLACE.JPG (not moving, so omitted even though 2024 is a symlink).
	seedNode(t, database, loc, nodeSeed{
		relPath:      "2024/Cam/INPLACE.JPG",
		capturedAt:   &t2024,
		cameraModel:  "Cam",
		createOnDisk: false,
	})
	seedNode(t, database, loc, nodeSeed{
		relPath:      "inbox/C.JPG",
		capturedAt:   &t2023,
		cameraModel:  "Cam",
		createOnDisk: true,
	})
	seedNode(t, database, loc, nodeSeed{
		relPath:      "inbox/D.JPG",
		capturedAt:   &t2022,
		cameraModel:  "Cam",
		createOnDisk: true,
	})

	res, err := Plan(context.Background(), database.Reader, PlanParams{
		Location:       loc,
		PathPrefix:     "inbox",
		NamingTemplate: "{yyyy}/{camera_model}/{original_name}",
	})
	require.NoError(t, err)
	assert.Equal(t, Counts{Skipped: 4}, res.Counts)
	require.Len(t, res.Items, 4)
	byFrom := make(map[string]Item, len(res.Items))
	for _, it := range res.Items {
		assert.Equal(t, StatusSkipped, it.Status)
		byFrom[it.From] = it
	}
	assert.Equal(t, "target escapes location root", byFrom["inbox/A.JPG"].Reason)
	assert.Equal(t, "target escapes location root", byFrom["inbox/B.JPG"].Reason)
	assert.Equal(t, "target directory is blocked by a non-directory", byFrom["inbox/C.JPG"].Reason)
	assert.Equal(t, "target directory is blocked by a non-directory", byFrom["inbox/D.JPG"].Reason)

	// Without pathPrefix, 2024/Cam/INPLACE.JPG is still omitted as in-place.
	resAll, err := Plan(context.Background(), database.Reader, PlanParams{
		Location:       loc,
		NamingTemplate: "{yyyy}/{camera_model}/{original_name}",
	})
	require.NoError(t, err)
	for _, it := range resAll.Items {
		assert.NotEqual(t, "2024/Cam/INPLACE.JPG", it.From)
	}
}

func TestPlan_RespectsContextDeadline(t *testing.T) {
	database := openTestDB(t)
	archiveRoot := filepath.Join(t.TempDir(), "archive")
	require.NoError(t, os.MkdirAll(archiveRoot, 0o755))
	loc := createLocation(t, database, "Archive", archiveRoot, "TIER3_MASTER_ARCHIVE", false, false)

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err := Plan(ctx, database.Reader, PlanParams{Location: loc})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestPlan_UploadNamingPrecedenceAndMetadataEdits(t *testing.T) {
	database := openTestDB(t)
	root := filepath.Join(t.TempDir(), "archive")
	require.NoError(t, os.MkdirAll(root, 0o755))
	loc := createLocation(t, database, "Archive", root, "TIER3_MASTER_ARCHIVE", false, false)

	probedTs := time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC).Unix()
	uploadTs := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC).Unix()
	editedTs := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC).Unix()

	// 1. Uploaded with naming inputs that differ from probed EXIF: already in place.
	uploaded := seedNode(t, database, loc, nodeSeed{
		relPath:           "2025/2025-01-02_ClientCam/IMG_0001.JPG",
		capturedAt:        int64Ptr(probedTs),
		cameraMake:        "Sony",
		cameraModel:       "EXIFCam",
		uploadCapturedAt:  int64Ptr(uploadTs),
		uploadCameraModel: "ClientCam",
		createOnDisk:      true,
	})

	// 2. Pre-fix existing node without stored upload naming inputs: remains plannable.
	legacy := seedNode(t, database, loc, nodeSeed{
		relPath:      "inbox/LEGACY.JPG",
		capturedAt:   int64Ptr(probedTs),
		cameraMake:   "Sony",
		cameraModel:  "EXIFCam",
		createOnDisk: true,
	})

	tpl := "{yyyy}/{yyyy}-{mm}-{dd}_{camera_model}/{original_name}"
	res, err := Plan(context.Background(), database.Reader, PlanParams{
		Location:       loc,
		NamingTemplate: tpl,
	})
	require.NoError(t, err)
	assert.Equal(t, Counts{Move: 1}, res.Counts)
	require.Len(t, res.Items, 1)
	assert.Equal(t, Item{
		NodeID: legacy.ID,
		From:   "inbox/LEGACY.JPG",
		To:     "2026/2026-08-15_EXIFCam/LEGACY.JPG",
		Status: StatusMove,
	}, res.Items[0])

	// 3. Reconciling unchanged promoted columns preserves upload naming inputs.
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.UpdateMediaNodePromotedColumns(context.Background(), sqlcgen.UpdateMediaNodePromotedColumnsParams{
			ID:             uploaded.ID,
			CameraMake:     sql.NullString{String: "Sony", Valid: true},
			CameraModel:    sql.NullString{String: "EXIFCam", Valid: true},
			CapturedAtUnix: sql.NullInt64{Int64: probedTs, Valid: true},
		})
	}))
	res, err = Plan(context.Background(), database.Reader, PlanParams{Location: loc, NamingTemplate: tpl})
	require.NoError(t, err)
	require.Len(t, res.Items, 1)
	assert.Equal(t, legacy.ID, res.Items[0].NodeID)

	// 4. Explicit capture-time correction via SetNodeCapturedAt clears upload_captured_at_unix.
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.SetNodeCapturedAt(context.Background(), sqlcgen.SetNodeCapturedAtParams{
			ID:             uploaded.ID,
			CapturedAtUnix: sql.NullInt64{Int64: editedTs, Valid: true},
		})
	}))
	res, err = Plan(context.Background(), database.Reader, PlanParams{Location: loc, NamingTemplate: tpl})
	require.NoError(t, err)
	assert.Equal(t, Counts{Move: 2}, res.Counts)
	byID := map[int64]Item{}
	for _, it := range res.Items {
		byID[it.NodeID] = it
	}
	assert.Equal(t, "2024/2024-05-06_ClientCam/IMG_0001.JPG", byID[uploaded.ID].To)

	// 5. Explicit camera_model correction via UpdateMediaNodePromotedColumns clears upload_camera_model.
	require.NoError(t, database.InTx(context.Background(), func(q *sqlcgen.Queries) error {
		return q.UpdateMediaNodePromotedColumns(context.Background(), sqlcgen.UpdateMediaNodePromotedColumnsParams{
			ID:             uploaded.ID,
			CameraMake:     sql.NullString{String: "Sony", Valid: true},
			CameraModel:    sql.NullString{String: "CorrectedCam", Valid: true},
			CapturedAtUnix: sql.NullInt64{Int64: editedTs, Valid: true},
		})
	}))
	res, err = Plan(context.Background(), database.Reader, PlanParams{Location: loc, NamingTemplate: tpl})
	require.NoError(t, err)
	byID = map[int64]Item{}
	for _, it := range res.Items {
		byID[it.NodeID] = it
	}
	assert.Equal(t, "2024/2024-05-06_CorrectedCam/IMG_0001.JPG", byID[uploaded.ID].To)
}

func TestPlan_AudioPlacement(t *testing.T) {
	database := openTestDB(t)
	root := t.TempDir()
	loc := createLocation(t, database, "Archive", root, "TIER3_MASTER_ARCHIVE", false, false)
	captured := time.Date(2026, 8, 14, 6, 16, 18, 0, time.UTC).Unix()
	// Seed order is node id order: the .AAC is newer than the .LRF, so the
	// two pick each other in the "cycle" directory.
	for _, name := range []string{
		"other/VOICE_0007.WAV",
		"other/VOICE_0007.WAV.xmp",
		"paired/DJI_0009.MP4",
		"paired/DJI_0009.AAC",
		"paired/DJI_0009.AAC.xmp",
		"still/DJI_0010.JPG",
		"still/DJI_0010.AAC",
		"voice/DJI_0011.MP4",
		"voice/DJI_0011.WAV",
		"proxy/DJI_0012.LRF",
		"proxy/DJI_0012.AAC",
		"cycle/DJI_0013.JPG",
		"cycle/DJI_0013.LRF",
		"cycle/DJI_0013.AAC",
	} {
		seedNode(t, database, loc, nodeSeed{relPath: name, capturedAt: &captured, createOnDisk: true})
	}
	// An unindexed .aac follows its video too, not a higher ranked primary.
	for _, name := range []string{"raw/DJI_0014.ARW", "raw/DJI_0014.MP4"} {
		seedNode(t, database, loc, nodeSeed{relPath: name, capturedAt: &captured, createOnDisk: true})
	}
	for _, name := range []string{"DJI_0014.AAC", "DJI_0014.AAC.xmp"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, "raw", name), []byte("data"), 0o644))
	}

	plan, err := Plan(t.Context(), database.Reader, PlanParams{
		Location: loc, NamingTemplate: "{media_type}/{original_name}",
	})
	require.NoError(t, err)
	require.Equal(t, Counts{Move: 18}, plan.Counts)
	destinations := make(map[string]string)
	for _, item := range plan.Items {
		destinations[item.From] = item.To
	}
	require.Equal(t, map[string]string{
		"other/VOICE_0007.WAV":     "audio/VOICE_0007.WAV",
		"other/VOICE_0007.WAV.xmp": "audio/VOICE_0007.WAV.xmp",
		"paired/DJI_0009.MP4":      "video/DJI_0009.MP4",
		"paired/DJI_0009.AAC":      "video/DJI_0009.AAC",
		"paired/DJI_0009.AAC.xmp":  "video/DJI_0009.AAC.xmp",
		"still/DJI_0010.JPG":       "photo/DJI_0010.JPG",
		"still/DJI_0010.AAC":       "audio/DJI_0010.AAC",
		"voice/DJI_0011.MP4":       "video/DJI_0011.MP4",
		"voice/DJI_0011.WAV":       "audio/DJI_0011.WAV",
		"proxy/DJI_0012.LRF":       "video/DJI_0012.LRF",
		"proxy/DJI_0012.AAC":       "video/DJI_0012.AAC",
		"cycle/DJI_0013.JPG":       "photo/DJI_0013.JPG",
		"cycle/DJI_0013.LRF":       "photo/DJI_0013.LRF",
		"cycle/DJI_0013.AAC":       "photo/DJI_0013.AAC",
		"raw/DJI_0014.ARW":         "photo/DJI_0014.ARW",
		"raw/DJI_0014.MP4":         "video/DJI_0014.MP4",
		"raw/DJI_0014.AAC":         "video/DJI_0014.AAC",
		"raw/DJI_0014.AAC.xmp":     "video/DJI_0014.AAC.xmp",
	}, destinations)
}

func TestPlan_FrameSetFolderMovesAsAWhole(t *testing.T) {
	database := openTestDB(t)
	root := t.TempDir()
	loc := createLocation(t, database, "Archive", root, "TIER3_MASTER_ARCHIVE", false, false)
	august := time.Date(2026, 8, 31, 23, 59, 58, 0, time.UTC).Unix()
	september := august + 4
	const rendered = "2026/08/timelapse_DJI-Pocket-3_001_0189/"
	for _, file := range []struct {
		name     string
		captured *int64
	}{
		// An uploaded set: a later frame crosses the month, one has no time.
		{rendered + "TIMELAPSE_0001.JPG", &august},
		{rendered + "TIMELAPSE_0002.JPG", &september},
		{rendered + "TIMELAPSE_0003.JPG", nil},
		// A card folder copied into the archive as it was.
		{"card/001_0023/PANO_0001.JPG", &august},
		{"card/001_0023/PANO_0002.JPG", &september},
	} {
		seedNode(t, database, loc, nodeSeed{
			relPath: file.name, capturedAt: file.captured, cameraModel: "Other", createOnDisk: true,
		})
	}

	plan, err := Plan(t.Context(), database.Reader, PlanParams{
		Location: loc, NamingTemplate: "{media_type}/{yyyy}/{mm}/{dd}/{original_name}",
	})
	require.NoError(t, err)
	got := map[string]string{}
	for _, item := range plan.Items {
		got[item.From] = item.To
	}
	const moved = "timelapse/2026/08/31/DJI-Pocket-3_001_0189/"
	const card = "panorama/2026/08/31/Other_001_0023/"
	assert.Equal(t, map[string]string{
		rendered + "TIMELAPSE_0001.JPG": moved + "TIMELAPSE_0001.JPG",
		rendered + "TIMELAPSE_0002.JPG": moved + "TIMELAPSE_0002.JPG",
		rendered + "TIMELAPSE_0003.JPG": moved + "TIMELAPSE_0003.JPG",
		"card/001_0023/PANO_0001.JPG":   card + "PANO_0001.JPG",
		"card/001_0023/PANO_0002.JPG":   card + "PANO_0002.JPG",
	}, got)
}

func TestPlan_FrameSetPrefixToggledByTemplate(t *testing.T) {
	august := time.Date(2026, 8, 31, 23, 59, 58, 0, time.UTC).Unix()
	september := august + 4

	t.Run("prefixed to unprefixed under media_type", func(t *testing.T) {
		database := openTestDB(t)
		root := t.TempDir()
		loc := createLocation(t, database, "Archive", root, "TIER3_MASTER_ARCHIVE", false, false)
		const src = "2026/08/timelapse_PP-101_001_0275/"
		seedNode(t, database, loc, nodeSeed{relPath: src + "TIMELAPSE_0001.DNG", capturedAt: &august, cameraModel: "PP-101", createOnDisk: true})
		seedNode(t, database, loc, nodeSeed{relPath: src + "TIMELAPSE_0002.DNG", capturedAt: &september, cameraModel: "PP-101", createOnDisk: true})

		plan, err := Plan(t.Context(), database.Reader, PlanParams{
			Location: loc, NamingTemplate: "{yyyy}/{mm}/{media_type}/{original_name}",
		})
		require.NoError(t, err)
		got := map[string]string{}
		for _, item := range plan.Items {
			got[item.From] = item.To
		}
		const dst = "2026/08/timelapse/PP-101_001_0275/"
		assert.Equal(t, map[string]string{
			src + "TIMELAPSE_0001.DNG": dst + "TIMELAPSE_0001.DNG",
			src + "TIMELAPSE_0002.DNG": dst + "TIMELAPSE_0002.DNG",
		}, got)
	})

	t.Run("unprefixed to prefixed without media_type", func(t *testing.T) {
		database := openTestDB(t)
		root := t.TempDir()
		loc := createLocation(t, database, "Archive", root, "TIER3_MASTER_ARCHIVE", false, false)
		const src = "2026/08/timelapse/PP-101_001_0275/"
		seedNode(t, database, loc, nodeSeed{relPath: src + "TIMELAPSE_0001.DNG", capturedAt: &august, cameraModel: "PP-101", createOnDisk: true})
		seedNode(t, database, loc, nodeSeed{relPath: src + "TIMELAPSE_0002.DNG", capturedAt: &september, cameraModel: "PP-101", createOnDisk: true})

		plan, err := Plan(t.Context(), database.Reader, PlanParams{
			Location: loc, NamingTemplate: "{yyyy}/{mm}/{original_name}",
		})
		require.NoError(t, err)
		got := map[string]string{}
		for _, item := range plan.Items {
			got[item.From] = item.To
		}
		const dst = "2026/08/timelapse_PP-101_001_0275/"
		assert.Equal(t, map[string]string{
			src + "TIMELAPSE_0001.DNG": dst + "TIMELAPSE_0001.DNG",
			src + "TIMELAPSE_0002.DNG": dst + "TIMELAPSE_0002.DNG",
		}, got)
	})
}

func TestPlan_FrameSetStraysRejoinTheirSet(t *testing.T) {
	database := openTestDB(t)
	root := t.TempDir()
	loc := createLocation(t, database, "Archive", root, "TIER3_MASTER_ARCHIVE", false, false)
	august := time.Date(2026, 8, 31, 23, 59, 58, 0, time.UTC).Unix()
	september := august + 4
	const moved = "2026/08/31/timelapse_DJI-Pocket-3_001_0189/"
	const behind = "2026/08/timelapse_DJI-Pocket-3_001_0189/"
	for _, file := range []struct {
		name     string
		captured *int64
	}{
		{moved + "TIMELAPSE_0001.JPG", &august},
		{behind + "TIMELAPSE_0002.JPG", &september},
		{behind + "TIMELAPSE_0001_1.JPG", &september},
	} {
		seedNode(t, database, loc, nodeSeed{
			relPath: file.name, capturedAt: file.captured, cameraModel: "DJI-Pocket-3", createOnDisk: true,
		})
	}

	// The prefix leaves the already-moved anchor out of the plan.
	plan, err := Plan(t.Context(), database.Reader, PlanParams{
		Location: loc, PathPrefix: "2026/08/timelapse_DJI-Pocket-3_001_0189",
		NamingTemplate: "{yyyy}/{mm}/{dd}/{original_name}",
	})
	require.NoError(t, err)
	got := map[string]string{}
	for _, item := range plan.Items {
		got[item.From] = item.To
	}
	assert.Equal(t, map[string]string{
		behind + "TIMELAPSE_0002.JPG":   moved + "TIMELAPSE_0002.JPG",
		behind + "TIMELAPSE_0001_1.JPG": moved + "TIMELAPSE_0001_1.JPG",
	}, got)
}
