// Package tusupload implements branchDAM's tus (resumable upload) store.
//
// Partial uploads live as one directory per upload under a staging root on the
// /data volume -- never inside a storage location, so an abandoned half-file
// can never be indexed, listed or mistaken for an asset. A completed upload is
// handed to the shared ingest function, which moves the bytes into their
// target location through storage.Guard exactly like a single-request upload
// does.
//
// Every upload belongs to exactly one principal (Owner, derived from the
// authenticated request). The store refuses to hand an upload to any other
// caller, with ErrNotFound rather than a distinguishable forbidden, so upload
// IDs neither leak nor work across users.
package tusupload

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/tus/tusd/v2/pkg/handler"
	"github.com/tus/tusd/v2/pkg/memorylocker"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/clock"
)

const (
	// DefaultPartialTTL is how long an abandoned partial upload keeps its
	// bytes before the expiry sweep reclaims them. It matches the .part
	// staging cleanup (pipeline.DefaultStalePartMaxAge).
	DefaultPartialTTL = 24 * time.Hour

	// DefaultCleanupInterval is how often Start's loop runs the expiry
	// sweep. One pass is a single ReadDir plus a stat per upload.
	DefaultCleanupInterval = time.Hour

	// DefaultMaxUploadsPerOwner bounds how many partial uploads one principal
	// may have in flight. Each one can grow to MaxSize and keeps its bytes
	// until the TTL sweep, so a client stuck in a create/retry loop would fill
	// the /data volume without this bound.
	DefaultMaxUploadsPerOwner = 8

	// DefaultNotifyInterval bounds how often the store's progress callback
	// fires across all uploads. Each nudge wakes the SSE hub and triggers SPA
	// query refetches, so chunk writes are coalesced into this window.
	DefaultNotifyInterval = 2 * time.Second

	stateFile = "meta.json"
	dataFile  = "data"

	// StorageKeyParams is the handler.FileInfoChanges.Storage key the
	// HTTP layer uses to hand the resolved upload parameters (target
	// location, naming options, attribution) to NewUpload. tusd passes a
	// pre-create callback's Storage map through to the data store verbatim,
	// which is the only channel that carries structured data from the
	// route into the store.
	StorageKeyParams = "Params"

	// ownerContextKey carries the principal scope the route resolved.
	ownerContextKey contextKey = "branchdam.tusupload.owner"
)

// ErrUploadComplete is returned for a chunk write on an upload whose bytes
// have already been ingested.
var ErrUploadComplete = handler.NewError("ERR_UPLOAD_COMPLETE", "upload is already complete", http.StatusConflict)

// ErrTooManyUploads is returned when a principal already has the configured
// number of partial uploads in flight. It is a tus error so the handler
// answers 429 with a stable code instead of a generic 500.
var ErrTooManyUploads = handler.NewError("ERR_TOO_MANY_UPLOADS", "too many uploads in progress", http.StatusTooManyRequests)

// completeUploadID matches every upload ID this store generates. Enforcing it
// on read and delete keeps a client-supplied ID from ever addressing a path
// outside the staging root.
var completeUploadID = regexp.MustCompile(`^[0-9a-f]{32}$`)

type contextKey string

// Params is everything the ingest needs that the tus protocol itself does not
// carry. It is resolved from the creation request's Upload-Metadata and
// persisted with the upload, so a resumed PATCH (a different HTTP request)
// still ingests with the same options.
type Params struct {
	Filename            string `json:"filename"`
	CameraModel         string `json:"cameraModel,omitempty"`
	RelativePath        string `json:"relativePath,omitempty"`
	ApplyNamingTemplate bool   `json:"applyNamingTemplate"`
	StorageLocationID   int64  `json:"storageLocationId,omitempty"`
	CapturedAtUnix      int64  `json:"capturedAtUnix,omitempty"`
	SourceFolder        string `json:"sourceFolder,omitempty"`
	ExpectedBlake3      string `json:"expectedBlake3,omitempty"`
	SourcePathHash      string `json:"sourcePathHash,omitempty"`
	UserID              int64  `json:"userId,omitempty"`
	CreatorAgentID      string `json:"creatorAgentId,omitempty"`
}

// Result is the outcome of ingesting a finished upload, kept with the upload so
// a client can read it back from the final PATCH response.
type Result struct {
	NodeUUID     string `json:"nodeUuid"`
	Status       string `json:"status"`
	Blake3Hash   string `json:"blake3Hash"`
	BytesWritten int64  `json:"bytesWritten"`
	// RelativePath is the node's path relative to its storage location root,
	// slash-separated; empty when it cannot be stated relative to the root.
	RelativePath string `json:"relativePath,omitempty"`
	// LifecycleState is the matched node's state on a DEDUPLICATED result
	// (ACTIVE, HIDDEN or TRASHED); empty on UPLOADED.
	LifecycleState string `json:"lifecycleState,omitempty"`
}

// CompleteFunc ingests a finished upload from its staging path and returns the
// result reported to the client. The implementation (httpapi) moves the bytes
// into their target storage location through storage.Guard and commits the
// media node.
type CompleteFunc func(ctx context.Context, params Params, stagingPath string) (*Result, error)

// Config configures a Store.
type Config struct {
	// Root is the staging directory for partial uploads. It must be on the
	// /data volume and outside every storage location: the HTTP layer
	// refuses to mount the routes when it resolves into one.
	Root string
	// MaxSize bounds a single upload in bytes. Zero or less means no limit;
	// callers pass the upload engine's limit so tus and the single-request
	// upload agree.
	MaxSize int64
	// PartialTTL is how long an abandoned upload's bytes are kept. Zero
	// means DefaultPartialTTL.
	PartialTTL time.Duration
	// CleanupInterval is how often Start sweeps. Zero means
	// DefaultCleanupInterval.
	CleanupInterval time.Duration
	// MaxUploadsPerOwner bounds how many incomplete uploads one principal may
	// have staged at once. Zero means DefaultMaxUploadsPerOwner; a negative
	// value disables the bound.
	MaxUploadsPerOwner int
	// NotifyInterval is the minimum interval between Notify calls. Zero means
	// DefaultNotifyInterval.
	NotifyInterval time.Duration
	// Log is the logger for sweep and ingest failures. Nil discards.
	Log *slog.Logger
}

// UploadInfo describes one incomplete partial upload in the staging store.
type UploadInfo struct {
	ID          string
	Owner       string
	Filename    string
	Offset      int64
	Size        int64
	UpdatedUnix int64
	Active      bool
}

// Store is a tusd handler.DataStore and handler.TerminaterDataStore backed by
// the staging root.
type Store struct {
	root               string
	maxSize            int64
	partialTTL         time.Duration
	cleanupInterval    time.Duration
	maxUploadsPerOwner int
	log                *slog.Logger
	locker             *memorylocker.MemoryLocker

	completeMu sync.Mutex
	complete   CompleteFunc

	// wrapChunkWriter wraps the staging file's writer in WriteChunk; tests
	// use it to fake a write failure such as ENOSPC. Nil in production.
	wrapChunkWriter func(io.Writer) io.Writer

	notifyMu       sync.Mutex
	notify         func()
	notifyInterval time.Duration
	notifyNow      func() time.Time
	notifyClock    clock.Timer
	lastNotifyAt   time.Time
	notifyPending  bool
	notifyGen      uint64
	notifyCancel   chan struct{}

	activeMu sync.Mutex
	active   map[string]int

	// ownerSlots records which incomplete uploads hold a slot of their
	// owner's in-flight budget. Keyed by upload ID, not just counted, so a
	// repeated release (a DELETE racing the expiry sweep) cannot free a slot
	// a newer upload of the same owner now holds.
	ownerMu    sync.Mutex
	ownerSlots map[string]map[string]struct{}

	startOnce sync.Once
	wg        sync.WaitGroup
}

// NewStore creates the staging root (when missing) and returns a store.
func NewStore(cfg Config) (*Store, error) {
	if cfg.Root == "" {
		return nil, errors.New("tusupload: staging root is required")
	}
	root, err := filepath.Abs(cfg.Root)
	if err != nil {
		return nil, fmt.Errorf("tusupload: resolve staging root: %w", err)
	}
	cfg.Root = root
	if err := os.MkdirAll(cfg.Root, 0o700); err != nil {
		return nil, fmt.Errorf("tusupload: create staging root: %w", err)
	}
	if cfg.PartialTTL <= 0 {
		cfg.PartialTTL = DefaultPartialTTL
	}
	if cfg.CleanupInterval <= 0 {
		cfg.CleanupInterval = DefaultCleanupInterval
	}
	if cfg.MaxUploadsPerOwner == 0 {
		cfg.MaxUploadsPerOwner = DefaultMaxUploadsPerOwner
	}
	if cfg.NotifyInterval <= 0 {
		cfg.NotifyInterval = DefaultNotifyInterval
	}
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Store{
		root:               cfg.Root,
		maxSize:            cfg.MaxSize,
		partialTTL:         cfg.PartialTTL,
		cleanupInterval:    cfg.CleanupInterval,
		maxUploadsPerOwner: cfg.MaxUploadsPerOwner,
		notifyInterval:     cfg.NotifyInterval,
		notifyNow:          clock.Real,
		notifyClock:        clock.SystemTimer{},
		log:                log,
		locker:             memorylocker.New(),
		active:             make(map[string]int),
		ownerSlots:         make(map[string]map[string]struct{}),
	}
	// Seed the budget from partial uploads a previous process left behind, so
	// a restart does not hand the same principal a fresh allowance on top of
	// what is still on disk.
	s.seedOwnerSlots()
	return s, nil
}

// SetChunkWriterWrapper makes WriteChunk write through wrap. Test-only seam
// for faking disk errors; it must be set before the first upload.
func (s *Store) SetChunkWriterWrapper(wrap func(io.Writer) io.Writer) { s.wrapChunkWriter = wrap }

// Root is the staging directory, for the HTTP layer's "not inside a storage
// location" check.
func (s *Store) Root() string { return s.root }

// MaxSize is the configured per-upload byte limit (0 = unlimited).
func (s *Store) MaxSize() int64 { return s.maxSize }

// SetComplete wires the ingest function. It must be set before the routes
// serve; FinishUpload fails closed when it is nil rather than discarding a
// finished upload's bytes.
func (s *Store) SetComplete(fn CompleteFunc) {
	s.completeMu.Lock()
	s.complete = fn
	s.completeMu.Unlock()
}

func (s *Store) completer() CompleteFunc {
	s.completeMu.Lock()
	defer s.completeMu.Unlock()
	return s.complete
}

// SetNotify sets (or clears) the throttled progress callback. Safe to call
// after NewStore (for example, once the SSE hub is constructed).
func (s *Store) SetNotify(fn func()) {
	s.notifyMu.Lock()
	s.notify = fn
	if fn == nil {
		s.cancelNotifyTimerLocked()
	}
	s.notifyMu.Unlock()
}

func (s *Store) cancelNotifyTimerLocked() {
	s.notifyPending = false
	s.notifyGen++
	if s.notifyCancel != nil {
		close(s.notifyCancel)
		s.notifyCancel = nil
	}
}

func (s *Store) scheduleNotifyLocked(remaining time.Duration) {
	if s.notifyCancel != nil {
		close(s.notifyCancel)
	}
	s.notifyGen++
	gen := s.notifyGen
	cancel := make(chan struct{})
	s.notifyCancel = cancel
	ch := s.notifyClock.After(remaining)
	go func() {
		select {
		case <-ch:
			s.flushNotify(gen)
		case <-cancel:
		}
	}()
}

func (s *Store) nudge() {
	s.notifyMu.Lock()
	fn := s.notify
	if fn == nil {
		s.notifyMu.Unlock()
		return
	}
	now := s.notifyNow()
	if s.lastNotifyAt.IsZero() || now.Sub(s.lastNotifyAt) >= s.notifyInterval {
		s.lastNotifyAt = now
		s.cancelNotifyTimerLocked()
		s.notifyMu.Unlock()
		fn()
		return
	}
	if !s.notifyPending {
		s.notifyPending = true
		remaining := s.notifyInterval - now.Sub(s.lastNotifyAt)
		s.scheduleNotifyLocked(remaining)
	}
	s.notifyMu.Unlock()
}

func (s *Store) flushNotify(gen uint64) {
	s.notifyMu.Lock()
	if gen != s.notifyGen || !s.notifyPending || s.notify == nil {
		s.notifyMu.Unlock()
		return
	}
	now := s.notifyNow()
	if !s.lastNotifyAt.IsZero() && now.Sub(s.lastNotifyAt) < s.notifyInterval {
		remaining := s.notifyInterval - now.Sub(s.lastNotifyAt)
		s.scheduleNotifyLocked(remaining)
		s.notifyMu.Unlock()
		return
	}
	s.lastNotifyAt = now
	s.notifyPending = false
	s.notifyCancel = nil
	fn := s.notify
	s.notifyMu.Unlock()
	fn()
}

func (s *Store) stopNotifyTimer() {
	s.notifyMu.Lock()
	s.cancelNotifyTimerLocked()
	s.notifyMu.Unlock()
}

// List returns all incomplete partial uploads currently staged in the store.
// Completed uploads are excluded, and directories whose state or data file
// cannot be read (for example, an upload being created, finished or removed
// concurrently) are skipped without failing the listing. Never calls GetInfo,
// so listing never triggers an ingest.
func (s *Store) List() ([]UploadInfo, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]UploadInfo, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !validID(entry.Name()) {
			continue
		}
		id := entry.Name()
		dir := filepath.Join(s.root, id)
		st, err := readState(dir)
		if err != nil || st.Completed {
			continue
		}
		info, err := os.Stat(filepath.Join(dir, dataFile))
		if err != nil {
			continue
		}
		out = append(out, UploadInfo{
			ID:          id,
			Owner:       st.Owner,
			Filename:    st.Params.Filename,
			Offset:      info.Size(),
			Size:        st.Size,
			UpdatedUnix: st.UpdatedUnix,
			Active:      s.isActive(id),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedUnix != out[j].UpdatedUnix {
			return out[i].UpdatedUnix > out[j].UpdatedUnix
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// UseIn registers the store as the core and terminatable store of a tusd
// composer, with an in-memory per-upload lock.
func (s *Store) UseIn(composer *handler.StoreComposer) {
	composer.UseCore(s)
	composer.UseTerminater(s)
	s.locker.UseIn(composer)
}

// WithOwner attaches the authenticated principal's scope to ctx. Every store
// method compares it with the upload's recorded owner.
func WithOwner(ctx context.Context, owner string) context.Context {
	return context.WithValue(ctx, ownerContextKey, owner)
}

// OwnerFrom returns the owner scope WithOwner attached, or "".
func OwnerFrom(ctx context.Context) string {
	owner, _ := ctx.Value(ownerContextKey).(string)
	return owner
}

// MetaDataError reports an unusable Upload-Metadata value.
type MetaDataError struct {
	Field  string
	Reason string
}

func (e *MetaDataError) Error() string {
	return fmt.Sprintf("upload metadata %q: %s", e.Field, e.Reason)
}

// ParamsFromMetaData parses the branchDAM-specific fields of a tus
// Upload-Metadata header. The standard `filename` field is required; every
// other field is optional and defaults to the single-request upload's
// behaviour (naming template on, auto-selected writable Tier-3 location).
func ParamsFromMetaData(md handler.MetaData) (Params, error) {
	if len(md) > 32 {
		return Params{}, &MetaDataError{Field: "Upload-Metadata", Reason: "too many entries"}
	}
	p := Params{ApplyNamingTemplate: true}
	for k, v := range md {
		if len(v) > 1024 {
			return Params{}, &MetaDataError{Field: k, Reason: "value too long"}
		}
	}
	p.Filename = cleanMetaValue(md["filename"])
	if p.Filename == "" {
		return Params{}, &MetaDataError{Field: "filename", Reason: "required"}
	}
	p.CameraModel = cleanMetaValue(md["cameraModel"])
	p.RelativePath = cleanMetaValue(md["relativePath"])
	p.SourceFolder = cleanMetaValue(md["sourceFolder"])
	p.ExpectedBlake3 = cleanMetaValue(md["blake3"])
	p.SourcePathHash = cleanMetaValue(md["sourcePathHash"])

	if raw := cleanMetaValue(md["storageLocationId"]); raw != "" {
		id, err := parseInt64(raw)
		if err != nil || id < 0 {
			return Params{}, &MetaDataError{Field: "storageLocationId", Reason: "must be a non-negative integer"}
		}
		p.StorageLocationID = id
	}
	if raw := cleanMetaValue(md["capturedAt"]); raw != "" {
		ts, err := parseInt64(raw)
		if err != nil || ts < 0 {
			return Params{}, &MetaDataError{Field: "capturedAt", Reason: "must be a Unix timestamp"}
		}
		p.CapturedAtUnix = ts
	}
	if raw := cleanMetaValue(md["applyNamingTemplate"]); raw != "" {
		switch raw {
		case "true", "1":
			p.ApplyNamingTemplate = true
		case "false", "0":
			p.ApplyNamingTemplate = false
		default:
			return Params{}, &MetaDataError{Field: "applyNamingTemplate", Reason: "must be true or false"}
		}
	}
	return p, nil
}

func cleanMetaValue(v string) string {
	// Values come from a request header; trim only the surrounding space tus
	// clients pad base64 pairs with.
	for len(v) > 0 && (v[0] == ' ' || v[0] == '\t') {
		v = v[1:]
	}
	for len(v) > 0 && (v[len(v)-1] == ' ' || v[len(v)-1] == '\t') {
		v = v[:len(v)-1]
	}
	return v
}

func parseInt64(v string) (int64, error) {
	var out int64
	if v == "" {
		return 0, errors.New("empty")
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return 0, errors.New("not a number")
		}
		out = out*10 + int64(r-'0')
		if out < 0 {
			return 0, errors.New("overflow")
		}
	}
	return out, nil
}

// state is what one partial upload persists. The byte offset is not stored: it
// is the data file's size, so a crashed PATCH cannot desynchronise it.
type state struct {
	ID             string            `json:"id"`
	Size           int64             `json:"size"`
	SizeIsDeferred bool              `json:"sizeIsDeferred,omitempty"`
	MetaData       map[string]string `json:"metaData,omitempty"`
	Owner          string            `json:"owner"`
	Params         Params            `json:"params"`
	CreatedUnix    int64             `json:"createdUnix"`
	UpdatedUnix    int64             `json:"updatedUnix"`
	Completed      bool              `json:"completed,omitempty"`
	Result         *Result           `json:"result,omitempty"`
}

// NewUpload implements handler.DataStore.
func (s *Store) NewUpload(ctx context.Context, info handler.FileInfo) (handler.Upload, error) {
	owner := OwnerFrom(ctx)
	if owner == "" {
		return nil, handler.NewError("ERR_UNAUTHORIZED", "authentication required", http.StatusUnauthorized)
	}
	params, err := paramsFromStorage(info.Storage)
	if err != nil {
		return nil, handler.NewError("ERR_INVALID_METADATA", err.Error(), http.StatusBadRequest)
	}

	id, dir, err := s.createDir()
	if err != nil {
		return nil, storageFullError(err)
	}
	if err := s.reserveOwnerSlot(owner, id); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	now := clock.Now().Unix()
	st := state{
		ID:             id,
		Size:           info.Size,
		SizeIsDeferred: info.SizeIsDeferred,
		MetaData:       info.MetaData,
		Owner:          owner,
		Params:         params,
		CreatedUnix:    now,
		UpdatedUnix:    now,
	}

	dataPath := filepath.Join(dir, dataFile)
	f, err := os.OpenFile(dataPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		_ = os.RemoveAll(dir)
		s.releaseOwnerSlot(owner, id)
		return nil, storageFullError(fmt.Errorf("tusupload: create upload data file: %w", err))
	}
	if err := f.Close(); err != nil {
		_ = os.RemoveAll(dir)
		s.releaseOwnerSlot(owner, id)
		return nil, storageFullError(fmt.Errorf("tusupload: close upload data file: %w", err))
	}
	if err := writeState(dir, &st); err != nil {
		_ = os.RemoveAll(dir)
		s.releaseOwnerSlot(owner, id)
		return nil, err
	}
	s.nudge()
	return &upload{store: s, id: id, dir: dir, state: st}, nil
}

// createDir allocates a fresh random upload directory. IDs are 128-bit
// crypto/rand values, so an upload cannot be guessed from another one.
func (s *Store) createDir() (id, dir string, err error) {
	for attempt := 0; attempt < 3; attempt++ {
		var b [16]byte
		if _, randErr := rand.Read(b[:]); randErr != nil {
			return "", "", fmt.Errorf("tusupload: generate upload id: %w", randErr)
		}
		id = hex.EncodeToString(b[:])
		dir = filepath.Join(s.root, id)
		// Mkdir, not MkdirAll: an existing directory means the ID collided.
		if mkErr := os.Mkdir(dir, 0o700); mkErr == nil {
			return id, dir, nil
		} else if !errors.Is(mkErr, fs.ErrExist) {
			return "", "", fmt.Errorf("tusupload: create upload directory: %w", mkErr)
		}
	}
	return "", "", errors.New("tusupload: could not allocate an upload id")
}

// GetUpload implements handler.DataStore. An upload that belongs to a
// different principal is reported as missing, so an upload ID neither reveals
// nor serves another user's partial data.
func (s *Store) GetUpload(ctx context.Context, id string) (handler.Upload, error) {
	owner := OwnerFrom(ctx)
	if owner == "" || !validID(id) {
		return nil, handler.ErrNotFound
	}
	dir := filepath.Join(s.root, id)
	st, err := readState(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, handler.ErrNotFound
		}
		return nil, err
	}
	if st.Owner != owner {
		return nil, handler.ErrNotFound
	}
	// A partial upload whose staging file vanished (a crash between ingest
	// and cleanup, or an operator deleting it) cannot be resumed.
	if !st.Completed {
		if _, statErr := os.Stat(filepath.Join(dir, dataFile)); statErr != nil {
			return nil, handler.ErrNotFound
		}
	}
	return &upload{store: s, id: id, dir: dir, state: *st}, nil
}

// AsTerminatableUpload implements handler.TerminaterDataStore.
func (s *Store) AsTerminatableUpload(u handler.Upload) handler.TerminatableUpload {
	return u.(*upload)
}

// Completion returns the ingest result recorded for a finished upload, if any.
func (s *Store) Completion(id string) *Result {
	if !validID(id) {
		return nil
	}
	st, err := readState(filepath.Join(s.root, id))
	if err != nil {
		return nil
	}
	return st.Result
}

// upload is one in-flight partial upload.
type upload struct {
	store *Store
	id    string
	dir   string
	state state
}

func (u *upload) dataPath() string { return filepath.Join(u.dir, dataFile) }

// GetInfo implements handler.Upload. The offset is the staging file's size.
//
// A staging file that already holds every byte but whose ingest did not run
// (the final PATCH's ingest failed, or the process died between the last byte
// and the commit) is ingested here before the offset is reported. tusd answers
// a PATCH whose offset equals the upload length with 204 and never calls
// FinishUpload for it, so a client would otherwise be told the upload is
// finished while no node exists -- and the expiry sweep would delete the
// bytes. HEAD and PATCH both reach GetInfo, so a resume recovers the upload;
// DELETE does not, so abandoning it never commits.
func (u *upload) GetInfo(ctx context.Context) (handler.FileInfo, error) {
	offset := u.state.Size
	if !u.state.Completed {
		st, err := os.Stat(u.dataPath())
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return handler.FileInfo{}, handler.ErrNotFound
			}
			return handler.FileInfo{}, err
		}
		offset = st.Size()
		if !u.state.SizeIsDeferred && offset == u.state.Size {
			if err := u.finish(ctx); err != nil {
				return handler.FileInfo{}, err
			}
			offset = u.state.Size
		}
	}
	return handler.FileInfo{
		ID:             u.id,
		Size:           u.state.Size,
		SizeIsDeferred: u.state.SizeIsDeferred,
		Offset:         offset,
		MetaData:       u.state.MetaData,
		Storage: map[string]string{
			"Type": "branchdam-tus",
			"Path": u.dataPath(),
		},
	}, nil
}

// WriteChunk implements handler.Upload. tusd validates the offset and bounds
// the body, so this appends at the requested offset and records activity for
// the expiry sweep.
func (u *upload) WriteChunk(_ context.Context, offset int64, src io.Reader) (int64, error) {
	if u.state.Completed {
		return 0, ErrUploadComplete
	}
	u.store.beginActive(u.id)
	defer u.store.endActive(u.id)

	f, err := os.OpenFile(u.dataPath(), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return 0, storageFullError(err)
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		_ = f.Close()
		return 0, err
	}
	var dst io.Writer = f
	if u.store.wrapChunkWriter != nil {
		dst = u.store.wrapChunkWriter(dst)
	}
	n, copyErr := io.Copy(dst, &notifyReader{r: src, nudge: u.store.nudge})
	closeErr := f.Close()
	if copyErr != nil {
		return n, storageFullError(copyErr)
	}
	if closeErr != nil {
		return n, storageFullError(closeErr)
	}

	u.state.UpdatedUnix = clock.Now().Unix()
	if err := writeState(u.dir, &u.state); err != nil {
		return n, storageFullError(err)
	}
	u.store.nudge()
	return n, nil
}

type notifyReader struct {
	r     io.Reader
	nudge func()
}

func (nr *notifyReader) Read(p []byte) (int, error) {
	n, err := nr.r.Read(p)
	if n > 0 {
		nr.nudge()
	}
	return n, err
}

// GetReader implements handler.Upload. Downloads are disabled on the route;
// this exists for the interface and for tests.
func (u *upload) GetReader(_ context.Context) (io.ReadCloser, error) {
	return os.Open(u.dataPath())
}

// FinishUpload implements handler.Upload: it hands the completed bytes to the
// shared ingest and then drops the staging copy. A failure leaves the bytes in
// place and the upload marked incomplete, so GetInfo re-runs the ingest on the
// next HEAD or PATCH instead of advertising an upload that was never committed
// (and, failing that, the expiry sweep reclaims it rather than losing it
// silently).
func (u *upload) FinishUpload(ctx context.Context) error {
	return u.finish(ctx)
}

// finish runs the ingest once and records its result. It is idempotent: a
// second call on a completed upload does nothing, and the successful call
// removes the staging copy.
func (u *upload) finish(ctx context.Context) error {
	if u.state.Completed {
		return nil
	}
	complete := u.store.completer()
	if complete == nil {
		return errors.New("tusupload: no ingest function configured")
	}
	// A completion reads the staged bytes; keep the expiry sweep off them.
	u.store.beginActive(u.id)
	defer u.store.endActive(u.id)

	result, err := complete(ctx, u.state.Params, u.dataPath())
	if err != nil {
		// All the bytes are staged, but nothing was committed. Keep them and
		// stay incomplete: GetInfo retries the ingest before it reports the
		// upload as finished, so a client neither sees a false 204 nor loses
		// a multi-gigabyte file.
		//
		// Record the attempt as activity. The client is still retrying (it
		// got a retryable 503, or it is probing with HEAD), and the expiry
		// sweep must not reclaim a file the operator is about to make
		// ingestible again -- for example by fixing a read-only target or
		// configuring a writable location.
		u.state.UpdatedUnix = clock.Now().Unix()
		if stateErr := writeState(u.dir, &u.state); stateErr != nil {
			u.store.log.Warn("tusupload: record failed ingest attempt", "id", u.id, "err", stateErr)
		}
		u.store.log.Warn("tusupload: ingest failed, upload left incomplete", "id", u.id, "err", err)
		return err
	}
	u.state.Completed = true
	u.state.Result = result
	u.state.UpdatedUnix = clock.Now().Unix()
	if err := writeState(u.dir, &u.state); err != nil {
		return err
	}
	// The upload no longer occupies a staging slot: its bytes are committed
	// (or deduplicated) and the partial data is about to go.
	u.store.releaseOwnerSlot(u.state.Owner, u.id)
	// The bytes now live in their storage location (or were deduplicated);
	// the staging copy is dead weight.
	if err := os.Remove(u.dataPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		u.store.log.Warn("tusupload: remove staging data after ingest", "id", u.id, "err", err)
	}
	u.store.nudge()
	return nil
}

// Terminate implements handler.TerminatableUpload.
func (u *upload) Terminate(_ context.Context) error {
	if err := os.RemoveAll(u.dir); err != nil {
		return err
	}
	// Free the in-flight slot with the bytes. A completed upload already
	// released it when it was ingested, and releaseOwnerSlot is keyed by
	// upload ID, so this cannot free a newer upload's slot.
	u.store.releaseOwnerSlot(u.state.Owner, u.id)
	u.store.nudge()
	return nil
}

// reserveOwnerSlot adds id to owner's in-flight budget, or returns
// ErrTooManyUploads when the owner is already at the bound.
func (s *Store) reserveOwnerSlot(owner, id string) error {
	s.ownerMu.Lock()
	defer s.ownerMu.Unlock()
	if s.maxUploadsPerOwner > 0 && len(s.ownerSlots[owner]) >= s.maxUploadsPerOwner {
		return ErrTooManyUploads
	}
	if s.ownerSlots[owner] == nil {
		s.ownerSlots[owner] = make(map[string]struct{})
	}
	s.ownerSlots[owner][id] = struct{}{}
	return nil
}

// releaseOwnerSlot frees id's budget slot. It is idempotent: releasing an ID
// that no longer holds a slot (a DELETE after the expiry sweep already
// reclaimed it) is a no-op, not a decrement of a newer upload's slot.
func (s *Store) releaseOwnerSlot(owner, id string) {
	if owner == "" {
		return
	}
	s.ownerMu.Lock()
	defer s.ownerMu.Unlock()
	slots := s.ownerSlots[owner]
	if slots == nil {
		return
	}
	delete(slots, id)
	if len(slots) == 0 {
		delete(s.ownerSlots, owner)
	}
}

// seedOwnerSlots accounts for partial uploads left by a previous process. An
// upload whose state cannot be read is skipped: its owner is unknown, and the
// expiry sweep reclaims it by directory mtime.
func (s *Store) seedOwnerSlots() {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !validID(entry.Name()) {
			continue
		}
		st, err := readState(filepath.Join(s.root, entry.Name()))
		if err != nil || st.Completed || st.Owner == "" {
			continue
		}
		_ = s.reserveOwnerSlot(st.Owner, entry.Name())
	}
}

func (s *Store) beginActive(id string) {
	s.activeMu.Lock()
	s.active[id]++
	s.activeMu.Unlock()
}

func (s *Store) endActive(id string) {
	s.activeMu.Lock()
	if n := s.active[id] - 1; n > 0 {
		s.active[id] = n
	} else {
		delete(s.active, id)
	}
	s.activeMu.Unlock()
}

func (s *Store) isActive(id string) bool {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	return s.active[id] > 0
}

func validID(id string) bool { return completeUploadID.MatchString(id) }

func readState(dir string) (*state, error) {
	data, err := os.ReadFile(filepath.Join(dir, stateFile))
	if err != nil {
		return nil, err
	}
	var st state
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("tusupload: read upload state: %w", err)
	}
	return &st, nil
}

// writeState replaces the state file atomically (write, then rename within the
// same directory), so a crash mid-write cannot leave a half-parsed record.
func writeState(dir string, st *state) error {
	data, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("tusupload: encode upload state: %w", err)
	}
	tmp := filepath.Join(dir, stateFile+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		_ = os.Remove(tmp)
		return storageFullError(fmt.Errorf("tusupload: write upload state: %w", err))
	}
	if err := os.Rename(tmp, filepath.Join(dir, stateFile)); err != nil {
		return storageFullError(fmt.Errorf("tusupload: commit upload state: %w", err))
	}
	return nil
}

func paramsFromStorage(storage map[string]string) (Params, error) {
	raw := storage[StorageKeyParams]
	if raw == "" {
		return Params{}, errors.New("upload parameters missing")
	}
	var p Params
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return Params{}, fmt.Errorf("upload parameters invalid: %w", err)
	}
	if p.Filename == "" {
		return Params{}, errors.New("filename missing")
	}
	return p, nil
}

// CleanupExpired removes abandoned partial uploads whose last activity is
// older than the configured TTL and returns how many it reclaimed. Uploads
// with a chunk in flight are never touched.
func (s *Store) CleanupExpired(now time.Time) (int, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	cutoff := now.Add(-s.partialTTL)
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() || !validID(entry.Name()) || s.isActive(entry.Name()) {
			continue
		}
		dir := filepath.Join(s.root, entry.Name())
		st, stale, staleErr := dirStale(dir, cutoff)
		if staleErr != nil {
			s.log.Warn("tusupload: inspect partial upload", "id", entry.Name(), "err", staleErr)
			continue
		}
		if !stale {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			s.log.Warn("tusupload: remove expired partial upload", "id", entry.Name(), "err", err)
			continue
		}
		// Free the owner's in-flight slot with the bytes; otherwise an
		// abandoned upload keeps blocking new ones past its TTL.
		if st != nil && !st.Completed {
			s.releaseOwnerSlot(st.Owner, entry.Name())
		}
		removed++
	}
	if removed > 0 {
		s.log.Info("tusupload: reclaimed expired partial uploads", "count", removed)
	}
	return removed, nil
}

// dirStale reports whether dir was last touched before cutoff, falling back to
// the directory's own mtime when its state file is unreadable. It also returns
// the parsed state when there is one, so the caller can release its owner's
// in-flight slot.
func dirStale(dir string, cutoff time.Time) (*state, bool, error) {
	st, err := readState(dir)
	if err == nil && st.UpdatedUnix > 0 {
		return st, time.Unix(st.UpdatedUnix, 0).Before(cutoff), nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, false, err
	}
	info, statErr := os.Stat(dir)
	if statErr != nil {
		return nil, false, statErr
	}
	return st, info.ModTime().Before(cutoff), nil
}

// Start runs the expiry sweep in the background until ctx is cancelled. The
// first pass runs immediately, so a restart reclaims what the previous process
// left behind. Wait joins the loop before the process exits.
func (s *Store) Start(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = s.cleanupInterval
	}
	s.startOnce.Do(func() {
		s.wg.Add(1)
		go func() {
			defer func() {
				s.stopNotifyTimer()
				s.wg.Done()
			}()
			timer := time.NewTimer(0)
			defer timer.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-timer.C:
					if ctx.Err() != nil {
						return
					}
					if _, err := s.CleanupExpired(clock.Now()); err != nil && ctx.Err() == nil {
						s.log.Warn("tusupload: expiry sweep failed", "err", err)
					}
					timer.Reset(interval)
				}
			}
		}()
	})
}

// Wait blocks until the loop started by Start has returned.
func (s *Store) Wait() { s.wg.Wait() }

// ErrStorageFull is the tus error a write answers when the staging volume is
// out of space or quota: 507 with the same stable STORAGE_FULL code the other
// agent routes use.
var ErrStorageFull = handler.NewError(apierr.CodeStorageFull, "the server is out of storage space", http.StatusInsufficientStorage)

// storageFullError turns ENOSPC/EDQUOT into ErrStorageFull and passes every
// other error through, so tusd answers a full disk with 507 instead of a
// retryable 500 that carries the path.
func storageFullError(err error) error {
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return ErrStorageFull
	}
	return err
}
