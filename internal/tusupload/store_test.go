package tusupload

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tus/tusd/v2/pkg/handler"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/clock"
)

func TestParamsFromMetaData(t *testing.T) {
	params, err := ParamsFromMetaData(handler.MetaData{"filename": "IMG_0001.jpg"})
	require.NoError(t, err)
	assert.Equal(t, "IMG_0001.jpg", params.Filename)
	assert.True(t, params.ApplyNamingTemplate, "the naming template is the default, as for the header upload")
	assert.Zero(t, params.StorageLocationID)

	params, err = ParamsFromMetaData(handler.MetaData{
		"filename":            "clip.mp4",
		"storageLocationId":   "7",
		"applyNamingTemplate": "false",
		"relativePath":        "trips/2026",
		"cameraModel":         "Pixel 9 Pro",
		"capturedAt":          "1700000000",
		"blake3":              "abc",
		"sourcePathHash":      "def",
	})
	require.NoError(t, err)
	assert.Equal(t, Params{
		Filename:            "clip.mp4",
		StorageLocationID:   7,
		ApplyNamingTemplate: false,
		RelativePath:        "trips/2026",
		CameraModel:         "Pixel 9 Pro",
		CapturedAtUnix:      1700000000,
		ExpectedBlake3:      "abc",
		SourcePathHash:      "def",
	}, params)

	for name, md := range map[string]handler.MetaData{
		"missing filename":         {},
		"negative location":        {"filename": "a.jpg", "storageLocationId": "-1"},
		"non-numeric location":     {"filename": "a.jpg", "storageLocationId": "seven"},
		"bad capturedAt":           {"filename": "a.jpg", "capturedAt": "yesterday"},
		"bad applyNamingTemplate":  {"filename": "a.jpg", "applyNamingTemplate": "maybe"},
		"oversized metadata value": {"filename": "a.jpg", "cameraModel": string(make([]byte, 2048))},
	} {
		_, err := ParamsFromMetaData(md)
		assert.Error(t, err, name)
	}
}

func TestNewUploadRequiresOwnerAndParams(t *testing.T) {
	store, err := NewStore(Config{Root: t.TempDir()})
	require.NoError(t, err)

	// No owner on the context: the store refuses to create anything.
	_, err = store.NewUpload(context.Background(), handler.FileInfo{Size: 1})
	require.Error(t, err)

	// Owner present but the pre-create callback did not run: no parameters,
	// so no upload either.
	ctx := WithOwner(context.Background(), "user:forward:alice")
	_, err = store.NewUpload(ctx, handler.FileInfo{Size: 1})
	require.Error(t, err)

	staged, err := os.ReadDir(store.Root())
	require.NoError(t, err)
	assert.Empty(t, staged, "a refused creation must not leave a staging directory")
}

func TestGetUploadIsOwnerScoped(t *testing.T) {
	store, err := NewStore(Config{Root: t.TempDir()})
	require.NoError(t, err)
	alice := WithOwner(context.Background(), "user:forward:alice")

	u, err := store.NewUpload(alice, handler.FileInfo{
		Size:    4,
		Storage: map[string]string{StorageKeyParams: `{"filename":"a.jpg"}`},
	})
	require.NoError(t, err)
	info, err := u.GetInfo(alice)
	require.NoError(t, err)

	if _, err := store.GetUpload(WithOwner(context.Background(), "user:forward:bob"), info.ID); err == nil {
		t.Fatal("another principal must not reach the upload")
	}
	if _, err := store.GetUpload(alice, "../../etc/passwd"); err == nil {
		t.Fatal("a path-like id must not address anything")
	}
	if _, err := store.GetUpload(alice, info.ID); err != nil {
		t.Fatalf("the owner must reach its own upload: %v", err)
	}
}

func TestCleanupExpiredReclaimsOrphanedDirectories(t *testing.T) {
	root := t.TempDir()
	store, err := NewStore(Config{Root: root, PartialTTL: time.Hour})
	require.NoError(t, err)

	// A directory whose state file never got written (crash between the
	// directory and its metadata) is judged by its own mtime.
	orphan := filepath.Join(root, "0123456789abcdef0123456789abcdef")
	require.NoError(t, os.Mkdir(orphan, 0o700))
	old := clock.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(orphan, old, old))

	// A fresh one survives.
	fresh := filepath.Join(root, "fedcba9876543210fedcba9876543210")
	require.NoError(t, os.Mkdir(fresh, 0o700))

	removed, err := store.CleanupExpired(clock.Now())
	require.NoError(t, err)
	assert.Equal(t, 1, removed)
	assert.NoDirExists(t, orphan)
	assert.DirExists(t, fresh)

	// Anything that is not an upload directory is left alone.
	assert.NoError(t, os.Mkdir(filepath.Join(root, "not-an-upload"), 0o700))
	_, err = store.CleanupExpired(clock.Now().Add(24 * time.Hour))
	require.NoError(t, err)
	assert.DirExists(t, filepath.Join(root, "not-an-upload"))
}

// newStagedUpload creates an upload of size bytes under alice's scope and
// returns it with the context to use for the store calls.
func newStagedUpload(t *testing.T, store *Store, size int64) (context.Context, handler.Upload, string) {
	t.Helper()
	ctx := WithOwner(context.Background(), "user:forward:alice")
	u, err := store.NewUpload(ctx, handler.FileInfo{
		Size:    size,
		Storage: map[string]string{StorageKeyParams: `{"filename":"a.jpg"}`},
	})
	require.NoError(t, err)
	info, err := u.GetInfo(ctx)
	require.NoError(t, err)
	return ctx, u, info.ID
}

// A fully staged upload whose ingest failed must not be advertised as
// complete: tusd answers a PATCH at offset == size with 204 and never calls
// FinishUpload again, so GetInfo is the last place that can run the ingest.
func TestGetInfoIngestsAFullButUnfinishedUpload(t *testing.T) {
	store, err := NewStore(Config{Root: t.TempDir()})
	require.NoError(t, err)
	ctx, u, id := newStagedUpload(t, store, 4)

	var calls int
	store.SetComplete(func(_ context.Context, _ Params, stagingPath string) (*Result, error) {
		calls++
		if calls == 1 {
			return nil, handler.NewError("ERR_STORAGE_NOT_CONFIGURED", "no writable storage location configured", http.StatusServiceUnavailable)
		}
		require.FileExists(t, stagingPath, "the ingest must see the staged bytes")
		return &Result{NodeUUID: "node-uuid", Status: "UPLOADED"}, nil
	})

	// Every byte arrives, but the ingest fails.
	_, err = u.WriteChunk(ctx, 0, strings.NewReader("abcd"))
	require.NoError(t, err)
	require.Error(t, u.FinishUpload(ctx))
	assert.Nil(t, store.Completion(id), "a failed ingest must not record a completion")

	// A fresh read with a full staging file (a HEAD after the failed PATCH,
	// or after a restart) ingests rather than answering offset == size.
	reloaded, err := store.GetUpload(ctx, id)
	require.NoError(t, err)
	info, err := reloaded.GetInfo(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(4), info.Offset)
	assert.Equal(t, 2, calls)
	require.NotNil(t, store.Completion(id))
	assert.Equal(t, "node-uuid", store.Completion(id).NodeUUID)
	assert.NoFileExists(t, filepath.Join(store.Root(), id, dataFile), "the staging copy is gone once ingested")

	// Once complete, further reads are a no-op.
	info, err = reloaded.GetInfo(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(4), info.Offset)
	assert.Equal(t, 2, calls)
}

// When the retried ingest keeps failing, GetInfo must return the error, not a
// complete-looking offset.
func TestGetInfoReportsAFailingIngestInsteadOfACompleteOffset(t *testing.T) {
	store, err := NewStore(Config{Root: t.TempDir()})
	require.NoError(t, err)
	ctx, u, _ := newStagedUpload(t, store, 4)

	want := handler.NewError("ERR_STORAGE_NOT_CONFIGURED", "no writable storage location configured", http.StatusServiceUnavailable)
	store.SetComplete(func(context.Context, Params, string) (*Result, error) { return nil, want })

	_, err = u.WriteChunk(ctx, 0, strings.NewReader("abcd"))
	require.NoError(t, err)
	require.Error(t, u.FinishUpload(ctx))

	_, err = u.GetInfo(ctx)
	require.Error(t, err)
	var tusErr handler.Error
	require.True(t, errors.As(err, &tusErr))
	assert.Equal(t, http.StatusServiceUnavailable, tusErr.HTTPResponse.StatusCode)
}

// A failed ingest is activity. A client retrying a 503 (while the operator
// fixes the target) must not have the staged bytes reclaimed under it by the
// expiry sweep, or the retry starts the whole file over.
func TestFailedIngestRefreshesActivityForExpirySweep(t *testing.T) {
	store, err := NewStore(Config{Root: t.TempDir(), PartialTTL: time.Hour})
	require.NoError(t, err)
	ctx, u, id := newStagedUpload(t, store, 4)
	store.SetComplete(func(context.Context, Params, string) (*Result, error) {
		return nil, handler.NewError("ERR_STORAGE_NOT_CONFIGURED", "no writable storage location configured", http.StatusServiceUnavailable)
	})

	_, err = u.WriteChunk(ctx, 0, strings.NewReader("abcd"))
	require.NoError(t, err)

	// Without the refresh below, this upload already looks abandoned.
	dir := filepath.Join(store.Root(), id)
	st, err := readState(dir)
	require.NoError(t, err)
	st.UpdatedUnix = clock.Now().Add(-2 * time.Hour).Unix()
	require.NoError(t, writeState(dir, st))

	require.Error(t, u.FinishUpload(ctx))

	removed, err := store.CleanupExpired(clock.Now())
	require.NoError(t, err)
	assert.Zero(t, removed, "an upload the client is still retrying must not expire")
	assert.DirExists(t, dir)
}

// FinishUpload is idempotent: a second call must not ingest twice.
func TestFinishUploadIsIdempotent(t *testing.T) {
	store, err := NewStore(Config{Root: t.TempDir()})
	require.NoError(t, err)
	ctx, u, _ := newStagedUpload(t, store, 2)

	var calls int
	store.SetComplete(func(context.Context, Params, string) (*Result, error) {
		calls++
		return &Result{NodeUUID: "node-uuid", Status: "UPLOADED"}, nil
	})

	_, err = u.WriteChunk(ctx, 0, strings.NewReader("ab"))
	require.NoError(t, err)
	require.NoError(t, u.FinishUpload(ctx))
	require.NoError(t, u.FinishUpload(ctx))
	assert.Equal(t, 1, calls)
}

// inFlightUpload creates a partial upload of the given owner and returns it.
func inFlightUpload(t *testing.T, store *Store, owner string) (context.Context, handler.Upload) {
	t.Helper()
	ctx := WithOwner(context.Background(), owner)
	u, err := store.NewUpload(ctx, handler.FileInfo{
		Size:    4,
		Storage: map[string]string{StorageKeyParams: `{"filename":"a.jpg"}`},
	})
	require.NoError(t, err)
	return ctx, u
}

// One principal cannot create partial uploads without bound: each one can grow
// to MaxSize and holds its bytes for the TTL, so a create/retry loop would fill
// the volume. Finishing, deleting or expiry frees the slot again.
func TestNewUploadCapsInFlightUploadsPerOwner(t *testing.T) {
	store, err := NewStore(Config{Root: t.TempDir(), MaxUploadsPerOwner: 2})
	require.NoError(t, err)
	const alice = "user:forward:alice"
	ctx, first := inFlightUpload(t, store, alice)
	_, second := inFlightUpload(t, store, alice)

	// The third is refused with a tus error so the handler answers 429.
	_, err = store.NewUpload(ctx, handler.FileInfo{
		Size:    4,
		Storage: map[string]string{StorageKeyParams: `{"filename":"c.jpg"}`},
	})
	require.Error(t, err)
	var tusErr handler.Error
	require.True(t, errors.As(err, &tusErr))
	assert.Equal(t, http.StatusTooManyRequests, tusErr.HTTPResponse.StatusCode)
	assert.Equal(t, "ERR_TOO_MANY_UPLOADS", tusErr.ErrorCode)
	staged, err := os.ReadDir(store.Root())
	require.NoError(t, err)
	assert.Len(t, staged, 2, "a refused creation must not leave a staging directory")

	// The cap is per owner: another principal has its own budget.
	_, bob := inFlightUpload(t, store, "user:forward:bob")

	// DELETE frees the slot at once.
	require.NoError(t, store.AsTerminatableUpload(second).Terminate(ctx))
	_, third := inFlightUpload(t, store, alice)

	// So does a completed ingest.
	store.SetComplete(func(context.Context, Params, string) (*Result, error) {
		return &Result{NodeUUID: "node-uuid", Status: "UPLOADED"}, nil
	})
	_, err = first.WriteChunk(ctx, 0, strings.NewReader("abcd"))
	require.NoError(t, err)
	require.NoError(t, first.FinishUpload(ctx))
	_, fourth := inFlightUpload(t, store, alice)
	assert.NotNil(t, fourth)
	assert.NotNil(t, third)
	assert.NotNil(t, bob)
}

// A partial upload reclaimed by the expiry sweep frees its owner's slot too;
// otherwise an abandoned upload would block new ones past its TTL.
func TestCleanupExpiredFreesOwnerSlot(t *testing.T) {
	root := t.TempDir()
	store, err := NewStore(Config{Root: root, PartialTTL: time.Hour, MaxUploadsPerOwner: 1})
	require.NoError(t, err)
	ctx, u := inFlightUpload(t, store, "user:forward:alice")
	info, err := u.GetInfo(ctx)
	require.NoError(t, err)

	dir := filepath.Join(root, info.ID)
	st, err := readState(dir)
	require.NoError(t, err)
	st.UpdatedUnix = clock.Now().Add(-2 * time.Hour).Unix()
	require.NoError(t, writeState(dir, st))

	removed, err := store.CleanupExpired(clock.Now())
	require.NoError(t, err)
	assert.Equal(t, 1, removed)

	// The slot is free again.
	inFlightUpload(t, store, "user:forward:alice")
}

// A restart must not hand a principal a fresh allowance on top of the partial
// uploads still sitting on disk.
func TestNewStoreSeedsOwnerSlotsFromDisk(t *testing.T) {
	root := t.TempDir()
	first, err := NewStore(Config{Root: root, MaxUploadsPerOwner: 1})
	require.NoError(t, err)
	inFlightUpload(t, first, "user:forward:alice")

	second, err := NewStore(Config{Root: root, MaxUploadsPerOwner: 1})
	require.NoError(t, err)
	_, err = second.NewUpload(WithOwner(context.Background(), "user:forward:alice"), handler.FileInfo{
		Size:    4,
		Storage: map[string]string{StorageKeyParams: `{"filename":"b.jpg"}`},
	})
	require.Error(t, err, "the seeded partial upload already holds the only slot")
	var tusErr handler.Error
	require.True(t, errors.As(err, &tusErr))
	assert.Equal(t, http.StatusTooManyRequests, tusErr.HTTPResponse.StatusCode)
}

func TestStoreList(t *testing.T) {
	root := t.TempDir()
	store, err := NewStore(Config{Root: root})
	require.NoError(t, err)

	var completeCalls atomic.Int32
	store.SetComplete(func(_ context.Context, _ Params, _ string) (*Result, error) {
		completeCalls.Add(1)
		return &Result{NodeUUID: "n1", Status: "UPLOADED"}, nil
	})

	// Empty store returns empty list.
	items, err := store.List()
	require.NoError(t, err)
	assert.Empty(t, items)

	// Unreadable / non-upload directories are skipped.
	require.NoError(t, os.Mkdir(filepath.Join(root, "not-an-upload"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(root, "0123456789abcdef0123456789abcdef"), 0o700))

	ctx := WithOwner(context.Background(), "agent:dev-1")
	u1, err := store.NewUpload(ctx, handler.FileInfo{
		Size:    10,
		Storage: map[string]string{StorageKeyParams: `{"filename":"partial.mov"}`},
	})
	require.NoError(t, err)
	_, err = u1.WriteChunk(ctx, 0, strings.NewReader("abcd"))
	require.NoError(t, err)

	// A second upload that has all bytes staged but hasn't had FinishUpload
	// called must NOT trigger an ingest during List().
	u2, err := store.NewUpload(ctx, handler.FileInfo{
		Size:    3,
		Storage: map[string]string{StorageKeyParams: `{"filename":"staged.jpg"}`},
	})
	require.NoError(t, err)
	_, err = u2.WriteChunk(ctx, 0, strings.NewReader("xyz"))
	require.NoError(t, err)

	// A third upload that is completed is excluded.
	u3, err := store.NewUpload(ctx, handler.FileInfo{
		Size:    2,
		Storage: map[string]string{StorageKeyParams: `{"filename":"done.jpg"}`},
	})
	require.NoError(t, err)
	_, err = u3.WriteChunk(ctx, 0, strings.NewReader("ok"))
	require.NoError(t, err)
	require.NoError(t, u3.FinishUpload(ctx))
	assert.Equal(t, int32(1), completeCalls.Load())

	items, err = store.List()
	require.NoError(t, err)
	assert.Equal(t, int32(1), completeCalls.Load(), "List must not call GetInfo or trigger ingest")
	require.Len(t, items, 2)

	byName := make(map[string]UploadInfo, len(items))
	for _, it := range items {
		byName[it.Filename] = it
	}
	assert.Equal(t, int64(4), byName["partial.mov"].Offset)
	assert.Equal(t, int64(10), byName["partial.mov"].Size)
	assert.Equal(t, "agent:dev-1", byName["partial.mov"].Owner)
	assert.False(t, byName["partial.mov"].Active)
	assert.NotZero(t, byName["partial.mov"].UpdatedUnix)
	assert.Equal(t, int64(3), byName["staged.jpg"].Offset)
}

type blockingReader struct {
	data    []byte
	started chan struct{}
	once    sync.Once
	release chan struct{}
}

func (r *blockingReader) Read(p []byte) (int, error) {
	r.once.Do(func() { close(r.started) })
	<-r.release
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestStoreList_ActiveUpload(t *testing.T) {
	store, err := NewStore(Config{Root: t.TempDir()})
	require.NoError(t, err)

	ctx := WithOwner(context.Background(), "user:forward:alice")
	u, err := store.NewUpload(ctx, handler.FileInfo{
		Size:    5,
		Storage: map[string]string{StorageKeyParams: `{"filename":"streaming.mp4"}`},
	})
	require.NoError(t, err)

	reader := &blockingReader{
		data:    []byte("hello"),
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	writeDone := make(chan error, 1)
	go func() {
		_, err := u.WriteChunk(ctx, 0, reader)
		writeDone <- err
	}()

	<-reader.started
	items, err := store.List()
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.True(t, items[0].Active, "upload with a chunk write in flight must report Active=true")

	close(reader.release)
	require.NoError(t, <-writeDone)

	items, err = store.List()
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.False(t, items[0].Active, "upload must report Active=false after WriteChunk returns")
}

func TestStoreNotifyThrottled(t *testing.T) {
	var calls atomic.Int32
	interval := 250 * time.Millisecond
	fakeTimer := clock.NewFakeTimer(clock.Real())
	store, err := NewStore(Config{
		Root:           t.TempDir(),
		NotifyInterval: interval,
	})
	require.NoError(t, err)
	store.notifyNow = fakeTimer.Now
	store.notifyClock = fakeTimer
	store.SetNotify(func() { calls.Add(1) })
	t.Cleanup(func() { store.SetNotify(nil) })

	ctx := WithOwner(context.Background(), "user:forward:alice")
	u, err := store.NewUpload(ctx, handler.FileInfo{
		Size:    100,
		Storage: map[string]string{StorageKeyParams: `{"filename":"big.mov"}`},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(1), calls.Load(), "NewUpload should fire notify")

	// Advance past the throttle window, then send many chunk writes inside one window.
	fakeTimer.Advance(interval)
	calls.Store(0)

	for i := int64(0); i < 10; i++ {
		_, err = u.WriteChunk(ctx, i*2, strings.NewReader("ab"))
		require.NoError(t, err)
	}
	assert.Equal(t, int32(1), calls.Load(), "many chunk writes inside the window must fire leading edge once")
	require.Equal(t, 1, fakeTimer.Pending(), "trailing-edge flush timer must be armed")

	// The suppressed trailing writes must still flush once after the window elapses.
	fakeTimer.Advance(interval)
	require.Eventually(t, func() bool { return calls.Load() == 2 }, time.Second, time.Millisecond,
		"trailing-edge notify must announce the final chunk write")

	// Terminate immediately after a fresh NewUpload inside the window: the
	// trailing edge ensures the removal is still announced.
	fakeTimer.Advance(interval)
	calls.Store(0)
	u2, err := store.NewUpload(ctx, handler.FileInfo{
		Size:    10,
		Storage: map[string]string{StorageKeyParams: `{"filename":"short.mov"}`},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(1), calls.Load())
	require.NoError(t, store.AsTerminatableUpload(u2).Terminate(ctx))
	assert.Equal(t, int32(1), calls.Load(), "Terminate inside the window must not fire a second leading edge")
	require.Equal(t, 1, fakeTimer.Pending(), "trailing-edge flush timer must be armed after Terminate")

	fakeTimer.Advance(interval)
	require.Eventually(t, func() bool { return calls.Load() == 2 }, time.Second, time.Millisecond,
		"Terminate inside the throttle window must still fire via trailing edge")

	// Cancelling an armed trailing-edge timer via SetNotify(nil) must prevent
	// a stale flush from firing even if the timer channel is released and a
	// callback is later re-registered.
	fakeTimer.Advance(interval)
	calls.Store(0)
	_, err = u.WriteChunk(ctx, 20, strings.NewReader("ab"))
	require.NoError(t, err)
	assert.Equal(t, int32(1), calls.Load(), "leading edge must fire once")
	_, err = u.WriteChunk(ctx, 22, strings.NewReader("ab"))
	require.NoError(t, err)
	require.Equal(t, 1, fakeTimer.Pending(), "trailing-edge flush timer must be armed")

	store.SetNotify(nil)
	store.SetNotify(func() { calls.Add(1) })
	fakeTimer.Advance(interval)
	require.Never(t, func() bool { return calls.Load() != 1 }, 50*time.Millisecond, time.Millisecond,
		"cancelled trailing-edge timer must not fire after SetNotify(nil)")

	// Leading-edge notify after the window elapses cancels any armed trailing
	// timer so the window fires at most once across both paths.
	fakeTimer.Advance(interval)
	calls.Store(0)
	_, err = u.WriteChunk(ctx, 24, strings.NewReader("ab"))
	require.NoError(t, err)
	assert.Equal(t, int32(1), calls.Load())
	_, err = u.WriteChunk(ctx, 26, strings.NewReader("ab"))
	require.NoError(t, err)
	require.Equal(t, 1, fakeTimer.Pending(), "trailing-edge flush timer must be armed")

	fakeTimer.Advance(interval)
	_, err = u.WriteChunk(ctx, 28, strings.NewReader("ab"))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return calls.Load() == 2 }, time.Second, time.Millisecond,
		"window transition must notify once")
	require.Never(t, func() bool { return calls.Load() > 2 }, 50*time.Millisecond, time.Millisecond,
		"stale trailing-edge timer must not fire a duplicate notify")
}

func TestStorageFullErrorMapsWrappedENOSPC(t *testing.T) {
	for _, errno := range []error{syscall.ENOSPC, syscall.EDQUOT} {
		wrapped := fmt.Errorf("tusupload: write upload state: %w", &os.PathError{Op: "write", Path: "/data/x", Err: errno})
		assert.Equal(t, ErrStorageFull, storageFullError(wrapped))
	}
	other := errors.New("boom")
	assert.Equal(t, other, storageFullError(other))
	assert.Equal(t, apierr.CodeStorageFull, "STORAGE_FULL")
}
