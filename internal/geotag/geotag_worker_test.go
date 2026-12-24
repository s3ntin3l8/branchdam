package geotag

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// exiftoolDouble installs a test double for exiftool on PATH, matching the
// double in internal/pipeline/inherit_test.go.
func exiftoolDouble(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "writes.log")
	script := `#!/bin/sh
mode=read
path=""
seen=0
for arg in "$@"; do
  if [ "$arg" = "-overwrite_original" ]; then
    mode=write
  fi
  if [ "$seen" = 1 ]; then
    path="$arg"
    break
  fi
  if [ "$arg" = "--" ]; then
    seen=1
  fi
done
if [ "$mode" = write ]; then
  for arg in "$@"; do
    case "$arg" in
      ?*=*)
        printf '%s\n' "$arg" >> "$EXIFTOOL_WRITE_LOG"
        printf '%s\n' "${arg#-}" >> "$path"
        ;;
    esac
  done
  echo "1 image files updated"
  exit 0
fi
tags=""
while IFS= read -r line; do
  case "$line" in
    *:*=*)
      name="${line%%=*}"
      value="${line#*=}"
      case "$name" in
        XMP-*:*) key="XMP:${name#*:}" ;;
        *) key="$name" ;;
      esac
      value=$(printf '%s' "$value" | sed 's/\\/\\\\/g; s/"/\\"/g')
      if [ -z "$tags" ]; then
        tags="\"$key\":\"$value\""
      else
        tags="$tags,\"$key\":\"$value\""
      fi
      ;;
  esac
done < "$path"
if [ -z "$tags" ]; then
  printf '[{"SourceFile":"%s"}]\n' "$path"
else
  printf '[{"SourceFile":"%s",%s}]\n' "$path" "$tags"
fi
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "exiftool"), []byte(script), 0o755); err != nil {
		t.Fatalf("write exiftool double: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("EXIFTOOL_WRITE_LOG", logPath)
	return logPath
}

func writtenTags(t *testing.T, logPath string) []string {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read exiftool write log: %v", err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func hasWrittenTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

func hasWrittenKeyPrefix(tags []string, prefix string) bool {
	for _, t := range tags {
		if strings.HasPrefix(t, prefix) {
			return true
		}
	}
	return false
}

// waitForWrittenTag waits until the exiftool double has logged the tag. The
// worker stamps in the background, so the write lands a moment after the
// queue is handed over.
func waitForWrittenTag(t *testing.T, logPath, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		tags := writtenTags(t, logPath)
		if hasWrittenTag(tags, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q, got %v", want, tags)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWorkerStampsResolvedPlaceIntoInheritanceChild(t *testing.T) {
	t.Run("stamps child's own resolved place, not parent's", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("child bytes\n"))

		// Parent was shot in Berlin, child has its own GPS in Paris.
		e.gps(parent, berlinLat, berlinLon)
		e.gps(child, parisLat, parisLon)
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return true }, prober))
		stats, err := w.Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.Written != 2 {
			t.Fatalf("stats.Written = %d, want 2", stats.Written)
		}

		// Child must be stamped with Paris (its own resolved place), not Berlin.
		writes := writtenTags(t, writeLog)
		for _, want := range []string{
			"-XMP-iptcExt:LocationShownCity=Paris",
			"-XMP-photoshop:City=Paris",
			"-XMP-photoshop:Country=France",
			"-XMP-iptcCore:CountryCode=FR",
		} {
			if !hasWrittenTag(writes, want) {
				t.Errorf("missing write %q in %v", want, writes)
			}
		}
		if hasWrittenTag(writes, "-XMP-photoshop:City=Berlin") {
			t.Errorf("child was stamped with parent's place Berlin: %v", writes)
		}

		// A second pass changes nothing and must not re-inherit.
		if err := os.RemoveAll(writeLog); err != nil {
			t.Fatal(err)
		}
		stats, err = w.Run(context.Background())
		if err != nil {
			t.Fatalf("second Run: %v", err)
		}
		if stats.Written != 0 {
			t.Fatalf("second stats.Written = %d, want 0", stats.Written)
		}
		if got := writtenTags(t, writeLog); len(got) != 0 {
			t.Errorf("second pass must not write anything, got %v", got)
		}
	})

	t.Run("does not overwrite a place field the file already carries", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("XMP-photoshop:City=Montmartre\n"))

		e.gps(parent, berlinLat, berlinLon)
		e.gps(child, parisLat, parisLon)
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return true }, prober))
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatalf("Run: %v", err)
		}

		writes := writtenTags(t, writeLog)
		if hasWrittenKeyPrefix(writes, "-XMP-photoshop:City=") || hasWrittenKeyPrefix(writes, "-XMP-iptcExt:LocationShownCity=") {
			t.Errorf("must not overwrite city the file already carries, got %v", writes)
		}
		if !hasWrittenTag(writes, "-XMP-photoshop:Country=France") || !hasWrittenTag(writes, "-XMP-iptcCore:CountryCode=FR") {
			t.Errorf("missing missing-field writes in %v", writes)
		}
	})

	t.Run("writes no file when metadata.autoInherit is off", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("child bytes\n"))

		e.gps(parent, berlinLat, berlinLon)
		e.gps(child, parisLat, parisLon)
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return false }, prober))
		stats, err := w.Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.Written != 2 {
			t.Fatalf("stats.Written = %d, want 2", stats.Written)
		}
		if got := writtenTags(t, writeLog); len(got) != 0 {
			t.Errorf("autoInherit off must write no file, got %v", got)
		}
	})

	t.Run("writes no file on a read-only tier", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		roRoot, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var roLocID int64
		e.tx(func(q *sqlcgen.Queries) error {
			loc, err := q.CreateStorageLocation(context.Background(), sqlcgen.CreateStorageLocationParams{
				Name: "ro-exports", RootPath: roRoot, Tier: "TIER2_EXPORTS", ReadOnly: 1,
			})
			roLocID = loc.ID
			return err
		})
		guard := storage.NewGuard([]storage.Location{
			{ID: e.locID, Name: "exports", RootPath: e.root, Tier: "TIER2_EXPORTS"},
			{ID: roLocID, Name: "ro-exports", RootPath: roRoot, Tier: "TIER2_EXPORTS", ReadOnly: true},
		})

		parent := e.nodeNamed("parent", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.gps(parent, berlinLat, berlinLon)

		roChildPath := filepath.Join(roRoot, "ro_child.jpg")
		if err := os.WriteFile(roChildPath, []byte("ro child bytes\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var roChild int64
		e.tx(func(q *sqlcgen.Queries) error {
			n, err := q.InsertMediaNode(context.Background(), sqlcgen.InsertMediaNodeParams{
				NodeUuid: "ro-child-uuid", StorageLocationID: roLocID,
				FilePath: roChildPath, FileName: "ro_child.jpg", FileExt: ".jpg",
				SizeBytes: 15, IndexingStatus: "INDEXED_SHALLOW", GraphStatus: "LINKED", LifecycleState: "ACTIVE",
			})
			roChild = n.ID
			return err
		})
		e.gps(roChild, parisLat, parisLon)
		e.edge(parent, roChild, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		w := NewWorker(e.db, guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return true }, prober))
		stats, err := w.Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.Written != 2 {
			t.Fatalf("stats.Written = %d, want 2", stats.Written)
		}
		if got := writtenTags(t, writeLog); len(got) != 0 {
			t.Errorf("read-only tier must not be written to, got %v", got)
		}
	})

	t.Run("does not touch a node with no winning parent edge", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		standalone := e.nodeNamed("standalone", ".jpg")
		e.writeFile("standalone.jpg", []byte("standalone bytes\n"))
		e.gps(standalone, parisLat, parisLon)

		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return true }, prober))
		stats, err := w.Run(context.Background())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.Written != 1 {
			t.Fatalf("stats.Written = %d, want 1", stats.Written)
		}
		if got := writtenTags(t, writeLog); len(got) != 0 {
			t.Errorf("standalone node must not be written to, got %v", got)
		}
	})

	t.Run("retries queued node when autoInherit is toggled off then back on", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("child bytes\n"))

		e.gps(parent, berlinLat, berlinLon)
		e.gps(child, parisLat, parisLon)
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		enabled := false
		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return enabled }, prober))
		stats, err := w.Run(context.Background())
		if err != nil {
			t.Fatalf("first Run: %v", err)
		}
		if stats.Written != 2 {
			t.Fatalf("first stats.Written = %d, want 2", stats.Written)
		}
		if got := writtenTags(t, writeLog); len(got) != 0 {
			t.Fatalf("autoInherit off must write no file, got %v", got)
		}

		// Re-enabling autoInherit must stamp the queued child on the next Run.
		enabled = true
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatalf("second Run: %v", err)
		}
		writes := writtenTags(t, writeLog)
		if !hasWrittenTag(writes, "-XMP-photoshop:City=Paris") {
			t.Errorf("expected queued child to be stamped with Paris after re-enabling, got %v", writes)
		}
	})

	t.Run("retries when exiftool fails transiently", func(t *testing.T) {
		e := newEnv(t)
		dir := t.TempDir()
		logPath := filepath.Join(dir, "writes.log")
		failFlag := filepath.Join(dir, "fail")
		if err := os.WriteFile(failFlag, []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
		script := `#!/bin/sh
if [ -f "$EXIFTOOL_FAIL_FLAG" ]; then
  echo "transient exiftool error" >&2
  exit 1
fi
mode=read
path=""
seen=0
for arg in "$@"; do
  if [ "$arg" = "-overwrite_original" ]; then
    mode=write
  fi
  if [ "$seen" = 1 ]; then
    path="$arg"
    break
  fi
  if [ "$arg" = "--" ]; then
    seen=1
  fi
done
if [ "$mode" = write ]; then
  for arg in "$@"; do
    case "$arg" in
      ?*=*)
        printf '%s\n' "$arg" >> "$EXIFTOOL_WRITE_LOG"
        printf '%s\n' "${arg#-}" >> "$path"
        ;;
    esac
  done
  echo "1 image files updated"
  exit 0
fi
printf '[{"SourceFile":"%s"}]\n' "$path"
exit 0
`
		if err := os.WriteFile(filepath.Join(dir, "exiftool"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		t.Setenv("EXIFTOOL_WRITE_LOG", logPath)
		t.Setenv("EXIFTOOL_FAIL_FLAG", failFlag)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("child bytes\n"))
		e.gps(parent, berlinLat, berlinLon)
		e.gps(child, parisLat, parisLon)
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return true }, prober))
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatalf("first Run: %v", err)
		}
		if got := writtenTags(t, logPath); len(got) != 0 {
			t.Fatalf("expected no writes on failed exiftool run, got %v", got)
		}

		// Clear transient failure and run again.
		if err := os.Remove(failFlag); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatalf("second Run: %v", err)
		}
		writes := writtenTags(t, logPath)
		if !hasWrittenTag(writes, "-XMP-photoshop:City=Paris") {
			t.Errorf("expected retry to stamp Paris, got %v", writes)
		}
	})

	t.Run("caps inheritance per Run by inheritBudget and drains the rest next Run", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child1 := e.nodeNamed("child1", ".jpg")
		child2 := e.nodeNamed("child2", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child1.jpg", []byte("child1 bytes\n"))
		e.writeFile("child2.jpg", []byte("child2 bytes\n"))

		e.gps(parent, berlinLat, berlinLon)
		e.gps(child1, parisLat, parisLon)
		e.gps(child2, lisbonLat, lisbonLon)
		e.edge(parent, child1, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")
		e.edge(parent, child2, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		// Budget of 2 covers parent (expected skip) + child1; child2 waits for the next Run.
		w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithInheritBudget(2), WithAutoInherit(func() bool { return true }, prober))
		if _, err := w.Run(context.Background()); err != nil {
			t.Fatalf("first Run: %v", err)
		}
		writes := writtenTags(t, writeLog)
		if !hasWrittenTag(writes, "-XMP-photoshop:City=Paris") {
			t.Errorf("expected child1 (Paris) in first Run, got %v", writes)
		}
		if hasWrittenTag(writes, "-XMP-photoshop:City=Lisbon") {
			t.Errorf("child2 (Lisbon) exceeded inheritBudget=2 in first Run: %v", writes)
		}

		if _, err := w.Run(context.Background()); err != nil {
			t.Fatalf("second Run: %v", err)
		}
		writes = writtenTags(t, writeLog)
		if !hasWrittenTag(writes, "-XMP-photoshop:City=Lisbon") {
			t.Errorf("expected child2 (Lisbon) in second Run, got %v", writes)
		}
	})
}

// QueueInherit is how a caller that decided a location outside the worker
// (a person confirmed a location suggestion) gets the file stamped without
// doing the write inside the request: the node is queued, and the worker
// stamps it on a later pass, in its own budget.
func TestQueueInheritStampsTheQueuedNodeOnALaterPass(t *testing.T) {
	e := newEnv(t)
	writeLog := exiftoolDouble(t)
	prober := probe.New()

	parent := e.nodeNamed("parent", ".jpg")
	child := e.nodeNamed("child", ".jpg")
	e.writeFile("parent.jpg", []byte("parent bytes\n"))
	e.writeFile("child.jpg", []byte("child bytes\n"))
	e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

	// A person set the child's place by hand.
	e.tx(func(q *sqlcgen.Queries) error {
		return SetUserLocationTx(context.Background(), q, child, lisbonLat, lisbonLon, e.userID)
	})

	w := NewWorker(e.db, e.guard, nil, WithBatchSize(10), WithAutoInherit(func() bool { return true }, prober))
	w.QueueInherit([]int64{child})

	// The queue only holds the node: nothing is written until the worker
	// drains it.
	if got := writtenTags(t, writeLog); len(got) != 0 {
		t.Fatalf("queueing must write no file, got %v", got)
	}

	if _, err := w.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	writes := writtenTags(t, writeLog)
	if !hasWrittenTag(writes, "-XMP-photoshop:City=Lisbon") {
		t.Errorf("expected the queued child to be stamped with Lisbon, got %v", writes)
	}
}

// A nil worker is a no-op: the queue is optional wiring.
func TestQueueInheritOnANilWorker(t *testing.T) {
	var w *Worker
	w.QueueInherit([]int64{1, 2, 3})
	w.Kick()
}

// The location pass can be off while a queued stamp still has to happen:
// the queue holds assets whose place a person set, and stamping one writes
// no location.
func TestQueuedStampRunsWithTheLocationPassDisabled(t *testing.T) {
	e := newEnv(t)
	writeLog := exiftoolDouble(t)
	prober := probe.New()

	parent := e.nodeNamed("parent", ".jpg")
	child := e.nodeNamed("child", ".jpg")
	e.writeFile("parent.jpg", []byte("parent bytes\n"))
	e.writeFile("child.jpg", []byte("child bytes\n"))
	e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

	// A person set the child's place by hand.
	e.tx(func(q *sqlcgen.Queries) error {
		return SetUserLocationTx(context.Background(), q, child, lisbonLat, lisbonLon, e.userID)
	})

	w := NewWorker(e.db, e.guard, nil, WithEnabled(func() bool { return false }),
		WithAutoInherit(func() bool { return true }, prober))
	w.QueueInherit([]int64{child})

	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx, time.Hour)
	defer func() { cancel(); w.Wait() }()

	waitForWrittenTag(t, writeLog, "-XMP-photoshop:City=Lisbon")

	// The disabled worker wrote no location of its own: the child's row is
	// still the person's.
	loc := e.mustLoc(child, "user", "Lisbon")
	if !loc.SetByUserID.Valid || loc.SetByUserID.Int64 != e.userID {
		t.Errorf("location set_by_user_id = %v, want %d", loc.SetByUserID, e.userID)
	}
}

// The stamp queue lives in memory, so a restart between a confirm and the
// pass that would have drained it loses the pending stamp. The confirmed
// suggestion row is the durable record: a worker that starts after the
// restart re-queues every unstamped confirmed suggestion (regardless of age)
// and marks stamped_at once the file is stamped, leaving skipped ones NULL.
func TestWorkerRequeuesAConfirmedSuggestionAfterARestart(t *testing.T) {
	confirmSuggestion := func(t *testing.T, e *env, nodeID, basisID int64) int64 {
		t.Helper()
		var sugID int64
		e.tx(func(q *sqlcgen.Queries) error {
			if err := SetUserLocationTx(context.Background(), q, nodeID, lisbonLat, lisbonLon, e.userID); err != nil {
				return err
			}
			id, err := q.InsertLocationSuggestion(context.Background(), sqlcgen.InsertLocationSuggestionParams{
				NodeID: nodeID, Lat: lisbonLat, Lon: lisbonLon, BasisNodeID: basisID, EvidenceJson: "{}",
			})
			if err != nil {
				return err
			}
			_, err = q.ConfirmLocationSuggestion(context.Background(), sqlcgen.ConfirmLocationSuggestionParams{
				ID: id, ReviewedByUserID: sql.NullInt64{Int64: e.userID, Valid: true},
			})
			sugID = id
			return err
		})
		return sugID
	}

	waitForStamped := func(t *testing.T, e *env, sugID int64) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			row, err := e.db.Reader.GetLocationSuggestion(context.Background(), sugID)
			if err == nil && row.StampedAt.Valid {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for suggestion %d stamped_at to be set", sugID)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	t.Run("re-queues unstamped confirmed suggestions with no time window and marks stamped_at", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		oldChild := e.nodeNamed("old_child", ".jpg")
		alreadyStamped := e.nodeNamed("already_stamped", ".jpg")
		standalone := e.nodeNamed("standalone", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("child bytes\n"))
		e.writeFile("old_child.jpg", []byte("old child bytes\n"))
		e.writeFile("already_stamped.jpg", []byte("already stamped bytes\n"))
		e.writeFile("standalone.jpg", []byte("standalone bytes\n"))
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")
		e.edge(parent, oldChild, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")
		e.edge(parent, alreadyStamped, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		// Confirm sugOld 8 days ago (well past any 24h window).
		clock.Freeze(time.Now().Add(-8 * 24 * time.Hour))
		t.Cleanup(clock.Unfreeze)
		sugOld := confirmSuggestion(t, e, oldChild, parent)
		clock.Unfreeze()

		sugRecent := confirmSuggestion(t, e, child, parent)
		sugAlreadyStamped := confirmSuggestion(t, e, alreadyStamped, parent)
		sugStandalone := confirmSuggestion(t, e, standalone, parent)

		e.tx(func(q *sqlcgen.Queries) error {
			return q.MarkLocationSuggestionStamped(context.Background(), alreadyStamped)
		})
		if err := e.db.InTx(context.Background(), func(q *sqlcgen.Queries) error {
			// Verify before Start that recent/old/standalone are unstamped.
			for _, id := range []int64{sugRecent, sugOld, sugStandalone} {
				row, err := q.GetLocationSuggestion(context.Background(), id)
				if err != nil {
					return err
				}
				if row.StampedAt.Valid {
					t.Fatalf("suggestion %d unexpectedly stamped before worker start", id)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// A worker that starts now knows nothing about the pending stamps: it
		// re-derives the queue from the unstamped confirmed suggestions.
		w := NewWorker(e.db, e.guard, nil, WithEnabled(func() bool { return false }),
			WithAutoInherit(func() bool { return true }, prober))
		ctx, cancel := context.WithCancel(context.Background())
		w.Start(ctx, time.Hour)
		defer func() { cancel(); w.Wait() }()

		waitForStamped(t, e, sugRecent)
		waitForStamped(t, e, sugOld)

		// Both recent and old children were stamped; alreadyStamped and standalone were not.
		writes := writtenTags(t, writeLog)
		cityWrites := 0
		for _, line := range writes {
			if line == "-XMP-photoshop:City=Lisbon" {
				cityWrites++
			}
		}
		if cityWrites != 2 {
			t.Errorf("expected 2 City=Lisbon writes (recent + old), got %d in %v", cityWrites, writes)
		}

		// Standalone node has no winning parent edge, so its stamp was skipped and stamped_at stays NULL.
		standaloneRow, err := e.db.Reader.GetLocationSuggestion(context.Background(), sugStandalone)
		if err != nil {
			t.Fatal(err)
		}
		if standaloneRow.StampedAt.Valid {
			t.Errorf("skipped standalone suggestion must leave stamped_at NULL, got %v", standaloneRow.StampedAt)
		}
		alreadyRow, err := e.db.Reader.GetLocationSuggestion(context.Background(), sugAlreadyStamped)
		if err != nil {
			t.Fatal(err)
		}
		if !alreadyRow.StampedAt.Valid {
			t.Errorf("already-stamped suggestion lost stamped_at")
		}
	})

	t.Run("does not rewrite a file that already carries the place, and still marks stamped_at", func(t *testing.T) {
		e := newEnv(t)
		writeLog := exiftoolDouble(t)
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("XMP-photoshop:City=Lisbon\nXMP-photoshop:State=Lisbon\nXMP-photoshop:Country=Portugal\nXMP-iptcCore:CountryCode=PT\nXMP-dc:Identifier=node-2\nXMP-xmpMM:DerivedFrom=node-1\n"))
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		sugID := confirmSuggestion(t, e, child, parent)

		w := NewWorker(e.db, e.guard, nil, WithEnabled(func() bool { return false }),
			WithAutoInherit(func() bool { return true }, prober))
		ctx, cancel := context.WithCancel(context.Background())
		w.Start(ctx, time.Hour)
		defer func() { cancel(); w.Wait() }()

		waitForStamped(t, e, sugID)

		writes := writtenTags(t, writeLog)
		for _, prefix := range []string{
			"-XMP-photoshop:City=",
			"-XMP-photoshop:State=",
			"-XMP-photoshop:Country=",
			"-XMP-iptcCore:CountryCode=",
			"-XMP-iptcExt:LocationShown",
		} {
			if hasWrittenKeyPrefix(writes, prefix) {
				t.Errorf("file already carrying place must not rewrite %s, got %v", prefix, writes)
			}
		}
	})

	t.Run("leaves stamped_at NULL when place probe fails even if identity tags write", func(t *testing.T) {
		e := newEnv(t)

		binDir := t.TempDir()
		logPath := filepath.Join(binDir, "writes.log")
		script := `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = "-overwrite_original" ]; then
    for w in "$@"; do
      case "$w" in
        ?*=*) printf '%s\n' "$w" >> "$EXIFTOOL_WRITE_LOG" ;;
      esac
    done
    echo "1 image files updated"
    exit 0
  fi
done
echo "simulated read timeout" >&2
exit 1
`
		if err := os.WriteFile(filepath.Join(binDir, "exiftool"), []byte(script), 0o755); err != nil {
			t.Fatalf("write exiftool double: %v", err)
		}
		t.Setenv("EXIFTOOL_WRITE_LOG", logPath)
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		prober := probe.New()

		parent := e.nodeNamed("parent", ".jpg")
		child := e.nodeNamed("child", ".jpg")
		e.writeFile("parent.jpg", []byte("parent bytes\n"))
		e.writeFile("child.jpg", []byte("child bytes\n"))
		e.edge(parent, child, "DERIVED_FROM", "AUTO_ACCEPTED", 0.95, "test", "")

		sugID := confirmSuggestion(t, e, child, parent)

		w := NewWorker(e.db, e.guard, nil, WithEnabled(func() bool { return false }),
			WithAutoInherit(func() bool { return true }, prober))
		ctx, cancel := context.WithCancel(context.Background())
		w.Start(ctx, time.Hour)
		defer func() { cancel(); w.Wait() }()

		// Wait until the identity tag write has happened (meaning drainPendingInherit ran).
		deadline := time.Now().Add(10 * time.Second)
		for len(writtenTags(t, logPath)) == 0 {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for drainPendingInherit to run")
			}
			time.Sleep(15 * time.Millisecond)
		}

		row, err := e.db.Reader.GetLocationSuggestion(context.Background(), sugID)
		if err != nil {
			t.Fatal(err)
		}
		if row.StampedAt.Valid {
			t.Errorf("stamped_at must stay NULL when place probe failed, got %v", row.StampedAt)
		}
	})

	t.Run("ListUnstampedConfirmedSuggestions respects limit", func(t *testing.T) {
		e := newEnv(t)
		parent := e.nodeNamed("parent", ".jpg")
		c1 := e.nodeNamed("c1", ".jpg")
		c2 := e.nodeNamed("c2", ".jpg")
		c3 := e.nodeNamed("c3", ".jpg")
		confirmSuggestion(t, e, c1, parent)
		confirmSuggestion(t, e, c2, parent)
		confirmSuggestion(t, e, c3, parent)

		got, err := e.db.Reader.ListUnstampedConfirmedSuggestions(context.Background(), 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0] != c1 || got[1] != c2 {
			t.Errorf("expected [%d, %d] with limit=2, got %v", c1, c2, got)
		}
	})
}

// The default log level is info, so the pass detail stays a debug line --
// except for the one case worth seeing there: a pass that examined rows
// and proposed nothing.
func TestSuggestionPassLogsTheEmptyPassAtInfo(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	w := NewWorker(nil, nil, logger)

	w.logSuggestionPass(context.Background(), Stats{Candidates: 3})
	if !strings.Contains(buf.String(), `"level":"INFO"`) {
		t.Errorf("a pass that examined rows and proposed nothing logged no info line: %s", buf.String())
	}

	buf.Reset()
	w.logSuggestionPass(context.Background(), Stats{Suggested: 2, Candidates: 3})
	if strings.Contains(buf.String(), `"level":"INFO"`) {
		t.Errorf("a pass that proposed something logged at info: %s", buf.String())
	}
}
