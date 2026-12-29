package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/tus/tusd/v2/pkg/handler"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/hashing"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/storage"
	"github.com/s3ntin3l8/branchdam/internal/tusupload"
)

const (
	// tusBrowserBasePath is where a browser (or a native client acting as
	// one) creates a resumable upload. It sits beside the single-request
	// multipart route (POST /api/v1/upload), which stays the small-file path.
	tusBrowserBasePath = "/api/v1/uploads/tus"

	// tusAgentBasePath is its /api/v1/agent mirror. auth.Route hands every
	// /api/v1/agent request to AgentChain, so this mount is authenticated by
	// the paired-device key like the other agent routes.
	tusAgentBasePath = "/api/v1/agent/uploads/tus"

	// tusGracefulTimeout is how long tusd keeps a request's context alive
	// after the client went away. The final PATCH ingests the upload
	// (probe + commit) synchronously, so a client that drops its connection
	// right after the last byte must not abort that work.
	tusGracefulTimeout = 2 * time.Minute
)

// tusUploadBasePaths lists both mounts, for the middleware that needs to
// recognise a tus request by path.
var tusUploadBasePaths = []string{tusBrowserBasePath, tusAgentBasePath}

// isTUSUploadPath reports whether path is one of the resumable-upload mounts
// (its collection endpoint or one upload resource below it).
func isTUSUploadPath(path string) bool {
	for _, base := range tusUploadBasePaths {
		if path == base || strings.HasPrefix(path, base+"/") {
			return true
		}
	}
	return false
}

// registerTUSRoutes mounts tusd's handler on both endpoints. The bare path is
// the upload-collection endpoint (POST creates an upload); the subtree is one
// upload resource (HEAD reports its offset, PATCH appends, DELETE terminates).
// Both are wrapped in tusAuthGuard, so no tus method reaches the handler
// unauthenticated. Without a store (or when a misconfiguration disabled it) the
// mounts answer 503, so a client sees "resumable uploads unavailable" instead
// of the SPA shell.
func (s *Server) registerTUSRoutes(mux *http.ServeMux) {
	for _, base := range tusUploadBasePaths {
		var guarded http.Handler = http.HandlerFunc(s.handleTUSUnavailable)
		if s.tus != nil {
			h, err := s.newTUSHandler(base)
			if err != nil {
				s.log.Error("tus: build handler failed, resumable uploads unavailable", "basePath", base, "err", err)
			} else {
				guarded = s.tusAuthGuard(h)
			}
		}
		// Method-specific patterns, not a bare subtree: Go's mux refuses a
		// method-less pattern alongside the SPA's "GET /" (neither is more
		// specific). Every tus method is listed, including OPTIONS, which
		// tusd answers for protocol discovery.
		for _, method := range []string{http.MethodPost, http.MethodHead, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
			mux.Handle(method+" "+base, guarded)
			mux.Handle(method+" "+base+"/", guarded)
		}
	}
}

// handleTUSUnavailable answers the mounts when the store could not be built
// (or a misconfiguration disabled it), instead of falling through to the SPA.
func (s *Server) handleTUSUnavailable(w http.ResponseWriter, _ *http.Request) {
	writeTUSError(w, http.StatusServiceUnavailable, "ERR_TUS_UNAVAILABLE", "resumable uploads are not configured")
}

// newTUSHandler builds a tusd handler for one mount point. tusd routes by the
// request path itself, so the mount prefix is stripped before its router sees
// the upload id.
func (s *Server) newTUSHandler(basePath string) (http.Handler, error) {
	maxSize := s.tus.MaxSize()
	if maxSize <= 0 {
		maxSize = DefaultMaxUploadSizeBytes
	}
	composer := handler.NewStoreComposer()
	s.tus.UseIn(composer)
	h, err := handler.NewHandler(handler.Config{
		BasePath:      basePath + "/",
		MaxSize:       maxSize,
		StoreComposer: composer,
		// GET of a partial upload's bytes is explicitly not part of tus and
		// would serve an unvetted file; DELETE terminates (tus extension).
		DisableDownload:                  true,
		Cors:                             &handler.CorsConfig{Disable: true},
		Logger:                           tusupload.ExpLogger(s.log),
		PreUploadCreateCallback:          s.tusPreCreate,
		PreFinishResponseCallback:        s.tusPreFinish,
		GracefulRequestCompletionTimeout: tusGracefulTimeout,
		// NotifyTerminatedUploads and PreUploadTerminateCallback stay off:
		// either makes tusd call GetInfo before a DELETE terminates an
		// upload, and GetInfo re-runs a pending ingest -- so enabling one
		// would turn "abandon this upload" into "commit it first".
	})
	if err != nil {
		return nil, err
	}
	return relativeTUSLocation(http.StripPrefix(basePath, h)), nil
}

// relativeTUSLocation makes the Location tusd sends on create host-relative.
// With a path-only BasePath, tusd builds an absolute URL from r.TLS and r.Host,
// so behind a TLS-terminating proxy it would hand out http://<host>/...; a
// client that refuses upload URLs outside its configured origin (the agent and
// mobile clients do, so the API key never leaves it) then cannot resume. A
// path-only Location is valid under tus 1.0.0 and resolves against whatever
// origin the client actually used, without trusting forwarded headers.
func relativeTUSLocation(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&relativeLocationWriter{ResponseWriter: w}, r)
	})
}

// relativeLocationWriter strips the scheme and host from an absolute Location
// header just before the headers go out, on every status (a 1xx would also be
// rewritten, should tusd's experimental IETF-draft protocol ever be enabled)
// and on a flush, so no path sends the absolute form.
type relativeLocationWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *relativeLocationWriter) WriteHeader(code int) {
	w.relativize()
	if code >= 200 {
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *relativeLocationWriter) Write(b []byte) (int, error) {
	w.beforeImplicitHeader()
	return w.ResponseWriter.Write(b)
}

// FlushError is what http.ResponseController.Flush calls; without it the flush
// would reach the inner writer through Unwrap and send unrewritten headers.
func (w *relativeLocationWriter) FlushError() error {
	w.beforeImplicitHeader()
	return http.NewResponseController(w.ResponseWriter).Flush()
}

// Flush keeps the http.Flusher contract for callers that type-assert it.
func (w *relativeLocationWriter) Flush() { _ = w.FlushError() }

func (w *relativeLocationWriter) beforeImplicitHeader() {
	if !w.wroteHeader {
		w.relativize()
		w.wroteHeader = true
	}
}

// Unwrap lets tusd's http.ResponseController reach the real writer for read
// and write deadlines.
func (w *relativeLocationWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *relativeLocationWriter) relativize() {
	h := w.Header()
	loc := h.Get("Location")
	if loc == "" {
		return
	}
	u, err := url.Parse(loc)
	if err != nil || !u.IsAbs() {
		return
	}
	h.Set("Location", u.RequestURI())
}

// tusAuthGuard authenticates and authorises every tus method. It runs instead
// of auth.RequireAdmin (openAPIMiddleware skips these paths) so an
// unauthenticated client gets 401 -- the status a tus client retries on --
// rather than the generic 403, and so the mutating methods can be gated without
// also gating the HEAD a resuming client needs.
func (s *Server) tusAuthGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := auth.From(r.Context())
		if !ok || (!p.Authenticated && p.Kind != auth.KindMachine) {
			writeTUSError(w, http.StatusUnauthorized, "ERR_UNAUTHORIZED", "authentication required")
			return
		}
		if p.Kind != auth.KindMachine {
			switch r.Method {
			case http.MethodPost, http.MethodPatch, http.MethodDelete:
				var allowedGroups []string
				if cfg := s.cfg(); cfg != nil {
					allowedGroups = cfg.Authz.Groups
				}
				localView, _ := auth.FromUser(r.Context())
				if !auth.IsAdmin(p, allowedGroups, localView) {
					writeTUSError(w, http.StatusForbidden, "ERR_FORBIDDEN", "admin authorization required")
					return
				}
			}
		}
		owner := tusOwner(p)
		if owner == "" {
			writeTUSError(w, http.StatusUnauthorized, "ERR_UNAUTHORIZED", "authentication required")
			return
		}
		// The final PATCH ingests the upload (staging copy, BLAKE3, probe,
		// commit) before it responds, which a large file can take far longer
		// than a whole-request deadline allows. Same policy as the
		// single-request upload: bound each body read by the idle timeout,
		// and restore an ordinary deadline before the response.
		w, finish := s.uploadTimeouts(w, r)
		defer finish()
		// The requests that carry bytes (and ingest the finished file) hold
		// background analysis; HEAD polls and DELETE do not.
		if r.Method == http.MethodPost || r.Method == http.MethodPatch {
			defer s.uploadHold.Begin()()
		}
		next.ServeHTTP(w, r.WithContext(tusupload.WithOwner(r.Context(), owner)))
	})
}

// tusOwner is the scope an upload belongs to: one paired device, or one user
// identity (the PAT owner's token id for a PAT, so a token cannot resume
// another token's -- or the user's browser -- upload). Empty means the request
// has no usable identity, and the guard refuses it.
func tusOwner(p auth.Principal) string {
	if p.Kind == auth.KindMachine {
		if p.Name == "" {
			return ""
		}
		return "agent:" + p.Name
	}
	if !p.Authenticated {
		return ""
	}
	if p.ExternalUID != "" {
		return "user:" + p.AuthProvider + ":" + p.ExternalUID
	}
	if p.UserID != 0 {
		return "user:id:" + strconv.FormatInt(p.UserID, 10)
	}
	return ""
}

// tusPreCreate validates an upload creation before the store writes anything,
// and carries the resolved ingest parameters to it.
func (s *Server) tusPreCreate(hook handler.HookEvent) (handler.HTTPResponse, handler.FileInfoChanges, error) {
	ctx := hook.Context
	p, ok := auth.From(ctx)
	if !ok {
		return handler.HTTPResponse{}, handler.FileInfoChanges{},
			tusError(http.StatusUnauthorized, "ERR_UNAUTHORIZED", "authentication required")
	}

	params, err := tusupload.ParamsFromMetaData(hook.Upload.MetaData)
	if err != nil {
		return handler.HTTPResponse{}, handler.FileInfoChanges{},
			tusError(http.StatusBadRequest, "ERR_INVALID_METADATA", err.Error())
	}
	if p.Kind == auth.KindMachine {
		params.CreatorAgentID = p.Name
		params.UserID = s.resolveAgentUploadUserID(ctx, p.Name)
	} else {
		params.UserID = resolveActorUserID(ctx, s.attribution, s.log)
	}

	// Refuse an unusable target before the client transfers a byte: a
	// read-only or non-Tier-3 location must fail here, not after a multi-GB
	// upload. This is the same resolution the ingest re-runs on completion.
	targetLoc, _, resErr := s.resolveTargetStorageLocation(ctx, params.StorageLocationID)
	if resErr != nil {
		return handler.HTTPResponse{}, handler.FileInfoChanges{}, tusTargetError(resErr)
	}
	cleanFilename, err := cleanUploadFilename(params.Filename)
	if err != nil {
		return handler.HTTPResponse{}, handler.FileInfoChanges{},
			tusError(http.StatusBadRequest, "ERR_INVALID_FILENAME", "invalid filename")
	}
	if mediatype.IsHousekeepingFile(cleanFilename) {
		return handler.HTTPResponse{}, handler.FileInfoChanges{},
			tusError(http.StatusUnprocessableEntity, "ERR_SKIPPED_FILE", "camera preview or index file skipped")
	}
	if _, err := normalizeCameraModel(params.CameraModel); err != nil {
		return handler.HTTPResponse{}, handler.FileInfoChanges{},
			tusError(http.StatusBadRequest, "ERR_INVALID_CAMERA_MODEL", "invalid camera model")
	}
	if !params.ApplyNamingTemplate && params.RelativePath != "" {
		if _, err := resolveUploadRelativePath(params.RelativePath, cleanFilename); err != nil {
			return handler.HTTPResponse{}, handler.FileInfoChanges{},
				tusError(http.StatusBadRequest, "ERR_INVALID_PATH", "invalid relative path")
		}
	}
	if params.ExpectedBlake3 != "" && !hashing.IsValidHex(params.ExpectedBlake3, 64) {
		return handler.HTTPResponse{}, handler.FileInfoChanges{},
			tusError(http.StatusBadRequest, "ERR_INVALID_METADATA", "blake3 must be a 64-character hex digest")
	}

	// Refuse an upload that cannot fit before the client sends a byte. The
	// bytes fill the /data staging volume first and the archive after, so both
	// must have room. A deferred length is unknown here, so it is only caught
	// by the write path. Input errors above keep precedence over this.
	if !hook.Upload.SizeIsDeferred {
		if s.exceedsTUSFreeSpace(hook.Upload.Size, targetLoc.RootPath) {
			return handler.HTTPResponse{}, handler.FileInfoChanges{}, errTUSStorageFull
		}
	}

	encoded, err := json.Marshal(params)
	if err != nil {
		return handler.HTTPResponse{}, handler.FileInfoChanges{},
			tusError(http.StatusInternalServerError, "ERR_INTERNAL_SERVER_ERROR", "failed to record upload parameters")
	}
	return handler.HTTPResponse{}, handler.FileInfoChanges{
		Storage: map[string]string{tusupload.StorageKeyParams: string(encoded)},
	}, nil
}

// tusPreFinish reports the ingested node on the final PATCH response. tus
// clients ignore unknown headers, and a client that reads them saves a
// follow-up query.
func (s *Server) tusPreFinish(hook handler.HookEvent) (handler.HTTPResponse, error) {
	if s.tus == nil {
		return handler.HTTPResponse{}, nil
	}
	result := s.tus.Completion(hook.Upload.ID)
	if result == nil {
		return handler.HTTPResponse{}, nil
	}
	header := handler.HTTPHeader{
		"X-Node-Uuid":     result.NodeUUID,
		"X-Upload-Status": result.Status,
		"X-Blake3-Hash":   result.Blake3Hash,
	}
	if rel := escapeRelativePathHeader(result.RelativePath); rel != "" {
		header["X-Relative-Path"] = rel
	}
	if result.LifecycleState != "" {
		header["X-Lifecycle-State"] = result.LifecycleState
	}
	return handler.HTTPResponse{Header: header}, nil
}

// escapeRelativePathHeader encodes a slash-separated relative path for an
// HTTP header: each segment is url.PathEscape'd and the segments are joined
// by "/", so a space or non-ASCII filename survives and a client recovers the
// path by unescaping each segment.
func escapeRelativePathHeader(rel string) string {
	if rel == "" {
		return ""
	}
	segments := strings.Split(rel, "/")
	for i, seg := range segments {
		segments[i] = url.PathEscape(seg)
	}
	return strings.Join(segments, "/")
}

// completeTUSUpload is the store's ingest hook: it streams the finished
// staging file through the same processUploadedStream a single-request upload
// uses, which copies it into the target location through storage.Guard (via a
// .part staging file the indexer ignores), computes BLAKE3 over the bytes,
// commits the media node and links lineage.
func (s *Server) completeTUSUpload(ctx context.Context, params tusupload.Params, stagingPath string) (*tusupload.Result, error) {
	// The staging root is app state on the /data volume, outside every
	// storage location, so it is read with os like the thumbnail cache --
	// not through storage.Guard, which refuses paths outside a location.
	f, err := os.Open(stagingPath)
	if err != nil {
		return nil, fmt.Errorf("open staged upload: %w", err)
	}
	defer func() { _ = f.Close() }()
	// A HEAD can re-run a pending ingest, outside any request marked above.
	defer s.uploadHold.Begin()()

	res, err := s.processUploadedStream(ctx, UploadParams{
		Filename:            params.Filename,
		Body:                f,
		StorageLocationID:   params.StorageLocationID,
		RelativePath:        params.RelativePath,
		ApplyNamingTemplate: params.ApplyNamingTemplate,
		CameraModel:         params.CameraModel,
		CapturedAtUnix:      params.CapturedAtUnix,
		SourceFolder:        params.SourceFolder,
		ExpectedBlake3:      params.ExpectedBlake3,
		SourcePathHash:      params.SourcePathHash,
		UserID:              params.UserID,
		CreatorAgentID:      params.CreatorAgentID,
		// CreatorAgentID is set only for a machine principal (tusCreate).
		AnswerTrashedAsDedup: params.CreatorAgentID != "",
	})
	if err != nil {
		return nil, s.tusIngestError(ctx, err)
	}
	status := "UPLOADED"
	if res.IsDedup {
		status = "DEDUPLICATED"
	}
	return &tusupload.Result{
		NodeUUID:       res.NodeUUID,
		Status:         status,
		Blake3Hash:     res.Blake3Hash,
		BytesWritten:   res.SizeBytes,
		RelativePath:   res.RelativePath,
		LifecycleState: res.LifecycleState,
	}, nil
}

// tusError is a tus-shaped error: status plus a stable ERR_* code, which is
// what every tus client keys its retry behaviour on.
func tusError(status int, code, message string) error {
	return handler.NewError(code, message, status)
}

// tusTargetError maps a target-location resolution failure onto a tus error.
// Messages are fixed rather than err.Error(): the guard's read-only error
// carries the target path, which is not the client's business.
func tusTargetError(err error) error {
	var readOnly *StorageLocationReadOnlyError
	var readOnlyTier *storage.ErrReadOnlyTier
	switch {
	case errors.As(err, &readOnly), errors.As(err, &readOnlyTier):
		return tusError(http.StatusForbidden, "ERR_READ_ONLY_TARGET", "storage location is read-only")
	case errors.Is(err, ErrStorageLocationNotFound),
		errors.Is(err, ErrInvalidStorageLocation),
		errors.Is(err, ErrStorageLocationInactive):
		return tusError(http.StatusBadRequest, "ERR_INVALID_STORAGE_LOCATION", "invalid storage location")
	case errors.Is(err, ErrNoWritableLocation), errors.Is(err, ErrDatabaseUnavailable):
		return tusError(http.StatusServiceUnavailable, "ERR_STORAGE_NOT_CONFIGURED", "no writable storage location configured")
	default:
		return tusError(http.StatusInternalServerError, "ERR_INTERNAL_SERVER_ERROR", "failed to resolve the upload target")
	}
}

// tusIngestError maps an ingest failure onto the tus error contract: the
// status and stable ERR_* code a client keys its retry behaviour on. Without
// it tusd wraps a plain error into 500 ERR_INTERNAL_SERVER_ERROR with its text
// in the body, which both leaks server paths (a failed mkdir names the target
// directory) and turns a permanent failure -- a checksum mismatch, an invalid
// path, a read-only target -- into a retryable-looking 5xx.
func (s *Server) tusIngestError(ctx context.Context, err error) error {
	// Every branch below answers with a fixed message, so the original error
	// would otherwise be discarded here and nowhere else on the ingest path
	// logs it. Log it once before the switch: an operator needs the location,
	// tier and target path that the client is deliberately not told.
	if s.log != nil {
		if isUploadCancellation(ctx, err) {
			s.log.Debug("tus: upload ingest cancelled", "err", sanitizeForLog(err.Error()))
		} else {
			s.log.Error("tus: upload ingest failed", "err", sanitizeForLog(err.Error()))
		}
	}
	var readOnly *StorageLocationReadOnlyError
	var readOnlyTier *storage.ErrReadOnlyTier
	switch {
	case errors.Is(err, ErrChecksumMismatch):
		return tusError(http.StatusBadRequest, "ERR_CHECKSUM_MISMATCH", "checksum mismatch")
	case errors.Is(err, ErrInvalidFilename):
		return tusError(http.StatusBadRequest, "ERR_INVALID_FILENAME", "invalid filename")
	case errors.Is(err, ErrSkippedFile):
		return tusError(http.StatusUnprocessableEntity, "ERR_SKIPPED_FILE", "camera preview or index file skipped")
	case errors.Is(err, ErrInvalidCameraModel):
		return tusError(http.StatusBadRequest, "ERR_INVALID_CAMERA_MODEL", "invalid camera model")
	case errors.Is(err, ErrInvalidPath), errors.Is(err, ErrPathEscapes):
		return tusError(http.StatusBadRequest, "ERR_INVALID_PATH", "invalid path")
	case errors.Is(err, ErrStorageLocationNotFound),
		errors.Is(err, ErrInvalidStorageLocation),
		errors.Is(err, ErrStorageLocationInactive):
		return tusError(http.StatusBadRequest, "ERR_INVALID_STORAGE_LOCATION", "invalid storage location")
	case errors.Is(err, ErrFileTooLarge):
		return tusError(http.StatusRequestEntityTooLarge, "ERR_UPLOAD_SIZE_EXCEEDED", "upload exceeds the maximum allowed file size")
	case errors.As(err, &readOnly), errors.As(err, &readOnlyTier),
		errors.Is(err, ErrStorageLocationReadOnly):
		return tusError(http.StatusForbidden, "ERR_READ_ONLY_TARGET", "storage location is read-only")
	case errors.Is(err, ErrNoWritableLocation), errors.Is(err, ErrDatabaseUnavailable):
		return tusError(http.StatusServiceUnavailable, "ERR_STORAGE_NOT_CONFIGURED", "no writable storage location configured")
	case isStorageFull(err):
		return errTUSStorageFull
	default:
		// An error tusd raised itself (a cancelled body read, a shutdown)
		// already carries its own status and code; keep it.
		var tusErr handler.Error
		if errors.As(err, &tusErr) {
			return err
		}
		return tusError(http.StatusInternalServerError, "ERR_INTERNAL_SERVER_ERROR", "upload processing failed")
	}
}

// writeTUSError writes a tus error body for the cases the handler itself
// answers (authentication, a disabled mount). tusd's own errors use the same
// ERR_* code shape; tus routes do not go through Huma, whose error model is
// JSON-only.
func writeTUSError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Tus-Resumable", "1.0.0")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(code + ": " + message + "\n"))
}

// InFlightUploadDTO is one incomplete resumable upload returned by GET /api/v1/uploads.
type InFlightUploadDTO struct {
	ID        string `json:"id"`
	Filename  string `json:"filename"`
	Source    string `json:"source"`
	Device    string `json:"device"`
	Offset    int64  `json:"offset"`
	Size      int64  `json:"size"`
	UpdatedAt int64  `json:"updatedAt"`
	Active    bool   `json:"active"`
}

// ListUploadsOutput is the response body for GET /api/v1/uploads.
type ListUploadsOutput struct {
	Body struct {
		Uploads          []InFlightUploadDTO `json:"uploads"`
		Total            int                 `json:"total"`
		TotalOffsetBytes int64               `json:"totalOffsetBytes"`
		TotalSizeBytes   int64               `json:"totalSizeBytes"`
	}
}

func (s *Server) handleListUploads(ctx context.Context, _ *struct{}) (*ListUploadsOutput, error) {
	out := &ListUploadsOutput{}
	out.Body.Uploads = []InFlightUploadDTO{}
	if s.tus == nil {
		return out, nil
	}
	items, err := s.tus.List()
	if err != nil {
		return nil, huma.Error500InternalServerError("list in-flight uploads", err)
	}
	deviceLabels := make(map[string]string)
	out.Body.Uploads = make([]InFlightUploadDTO, 0, len(items))
	for _, it := range items {
		source := "browser"
		device := ""
		if strings.HasPrefix(it.Owner, "agent:") {
			source = "agent"
			agentID := strings.TrimPrefix(it.Owner, "agent:")
			if agentID != "" {
				label, cached := deviceLabels[agentID]
				if !cached {
					if s.db != nil && s.db.Reader != nil {
						if p, err := s.db.Reader.GetDevicePairingByAgentID(ctx, agentID); err == nil {
							label = p.FriendlyLabel
						}
					}
					deviceLabels[agentID] = label
				}
				device = label
			}
		}
		out.Body.Uploads = append(out.Body.Uploads, InFlightUploadDTO{
			ID:        it.ID,
			Filename:  it.Filename,
			Source:    source,
			Device:    device,
			Offset:    it.Offset,
			Size:      it.Size,
			UpdatedAt: it.UpdatedUnix,
			Active:    it.Active,
		})
		out.Body.TotalOffsetBytes += it.Offset
		out.Body.TotalSizeBytes += it.Size
	}
	out.Body.Total = len(out.Body.Uploads)
	return out, nil
}
