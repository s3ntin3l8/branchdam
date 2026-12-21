package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/clock"
)

const (
	maxImportsPerAgent   = 8
	importTerminalTTL    = 1 * time.Hour
	importPausedTTL      = 6 * time.Hour
	importMaxTTL         = 24 * time.Hour
	importStallThreshold = 2 * time.Minute
	importNudgeInterval  = 2 * time.Second

	maxImportSourceLen = 1024
	maxImportFileLen   = 1024
	maxImportPhaseLen  = 32
	maxImportRunIDLen  = 64
)

var errTooManyImports = errors.New("too many running imports for agent")

// ImportSnapshot is the full state snapshot reported by an agent for one
// import run via PUT /api/v1/agent/imports/{runId}.
type ImportSnapshot struct {
	Source            string    `json:"source" doc:"Agent-side source folder or card path"`
	State             string    `json:"state" doc:"Import state: running, paused, finished, cancelled, or failed"`
	StartedAt         time.Time `json:"startedAt" doc:"RFC 3339 timestamp when the import started"`
	FilesDone         int64     `json:"filesDone" doc:"Number of files completed"`
	FilesTotal        int64     `json:"filesTotal" doc:"Total number of files in the import"`
	FilesFailed       int64     `json:"filesFailed" doc:"Number of files that failed"`
	FilesQueued       int64     `json:"filesQueued" doc:"Number of files queued"`
	BytesDone         int64     `json:"bytesDone" doc:"Bytes transferred so far"`
	BytesTotal        int64     `json:"bytesTotal" doc:"Total bytes in the import"`
	CurrentFile       string    `json:"currentFile,omitempty" doc:"Filename currently being processed"`
	CurrentPhase      string    `json:"currentPhase,omitempty" doc:"Current processing phase (e.g. hashing, checking, uploading)"`
	CurrentBytesDone  *int64    `json:"currentBytesDone,omitempty" doc:"Bytes transferred for the current file"`
	CurrentBytesTotal *int64    `json:"currentBytesTotal,omitempty" doc:"Total bytes for the current file"`
}

type importRunKey struct {
	agentID string
	runID   string
}

type importRunEntry struct {
	agentID   string
	runID     string
	snapshot  ImportSnapshot
	updatedAt time.Time
}

// ImportRunView is the read-side view returned by importRegistry.List.
type ImportRunView struct {
	RunID     string
	AgentID   string
	Snapshot  ImportSnapshot
	UpdatedAt time.Time
	Stalled   bool
}

// importRegistry stores the latest snapshot for each active or recently
// finished agent import run in memory.
type importRegistry struct {
	mu        sync.Mutex
	runs      map[importRunKey]*importRunEntry
	lastNudge map[importRunKey]time.Time
	now       func() time.Time
	realNow   func() time.Time
}

func newImportRegistry(nowFn, realNowFn func() time.Time) *importRegistry {
	if nowFn == nil {
		nowFn = clock.Now
	}
	if realNowFn == nil {
		realNowFn = clock.Real
	}
	return &importRegistry{
		runs:      make(map[importRunKey]*importRunEntry),
		lastNudge: make(map[importRunKey]time.Time),
		now:       nowFn,
		realNow:   realNowFn,
	}
}

func isValidImportState(state string) bool {
	switch state {
	case "running", "paused", "finished", "cancelled", "failed":
		return true
	default:
		return false
	}
}

func isTerminalImportState(state string) bool {
	switch state {
	case "finished", "cancelled", "failed":
		return true
	default:
		return false
	}
}

func isValidImportRunID(runID string) bool {
	if len(runID) == 0 || len(runID) > maxImportRunIDLen {
		return false
	}
	for i := 0; i < len(runID); i++ {
		c := runID[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func int64PtrEqual(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func importSnapshotsEqual(a, b ImportSnapshot) bool {
	return a.Source == b.Source &&
		a.State == b.State &&
		a.StartedAt.Equal(b.StartedAt) &&
		a.FilesDone == b.FilesDone &&
		a.FilesTotal == b.FilesTotal &&
		a.FilesFailed == b.FilesFailed &&
		a.FilesQueued == b.FilesQueued &&
		a.BytesDone == b.BytesDone &&
		a.BytesTotal == b.BytesTotal &&
		a.CurrentFile == b.CurrentFile &&
		a.CurrentPhase == b.CurrentPhase &&
		int64PtrEqual(a.CurrentBytesDone, b.CurrentBytesDone) &&
		int64PtrEqual(a.CurrentBytesTotal, b.CurrentBytesTotal)
}

func cloneInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneImportSnapshot(s ImportSnapshot) ImportSnapshot {
	s.CurrentBytesDone = cloneInt64Ptr(s.CurrentBytesDone)
	s.CurrentBytesTotal = cloneInt64Ptr(s.CurrentBytesTotal)
	return s
}

func (r *importRegistry) pruneLocked(now time.Time) {
	for k, e := range r.runs {
		ttl := importMaxTTL
		switch {
		case e.snapshot.State == "paused":
			ttl = importPausedTTL
		case isTerminalImportState(e.snapshot.State):
			ttl = importTerminalTTL
		}
		if now.Sub(e.updatedAt) >= ttl {
			r.deleteLocked(k)
		}
	}
}

func (r *importRegistry) deleteLocked(key importRunKey) {
	delete(r.runs, key)
	delete(r.lastNudge, key)
}

func (r *importRegistry) Delete(agentID, runID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.pruneLocked(r.now())
	key := importRunKey{agentID: agentID, runID: runID}
	if _, ok := r.runs[key]; !ok {
		return false
	}
	r.deleteLocked(key)
	return true
}

// Upsert stores or replaces the snapshot for (agentID, runID). It returns
// whether the caller should publish an SSE nudge (throttled per run).
func (r *importRegistry) Upsert(agentID, runID string, snap ImportSnapshot) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	r.pruneLocked(now)

	key := importRunKey{agentID: agentID, runID: runID}
	snap = cloneImportSnapshot(snap)

	var changed bool
	if existing, ok := r.runs[key]; ok {
		changed = !importSnapshotsEqual(existing.snapshot, snap)
		existing.snapshot = snap
		existing.updatedAt = now
	} else {
		var agentCount int
		var oldestNonRunning *importRunEntry
		for k, e := range r.runs {
			if e.agentID != agentID {
				continue
			}
			if e.snapshot.Source == snap.Source && !isTerminalImportState(e.snapshot.State) {
				r.deleteLocked(k)
				continue
			}
			agentCount++
			if e.snapshot.State == "running" {
				continue
			}
			if oldestNonRunning == nil ||
				e.updatedAt.Before(oldestNonRunning.updatedAt) ||
				(e.updatedAt.Equal(oldestNonRunning.updatedAt) && (e.snapshot.StartedAt.Before(oldestNonRunning.snapshot.StartedAt) ||
					(e.snapshot.StartedAt.Equal(oldestNonRunning.snapshot.StartedAt) && e.runID < oldestNonRunning.runID))) {
				oldestNonRunning = e
			}
		}
		if agentCount >= maxImportsPerAgent {
			if oldestNonRunning == nil {
				return false, errTooManyImports
			}
			evictKey := importRunKey{agentID: oldestNonRunning.agentID, runID: oldestNonRunning.runID}
			r.deleteLocked(evictKey)
		}
		r.runs[key] = &importRunEntry{
			agentID:   agentID,
			runID:     runID,
			snapshot:  snap,
			updatedAt: now,
		}
		changed = true
	}

	if !changed {
		return false, nil
	}

	realNow := r.realNow()
	if last, ok := r.lastNudge[key]; ok && realNow.Sub(last) < importNudgeInterval {
		return false, nil
	}
	r.lastNudge[key] = realNow
	return true, nil
}

// List returns all non-expired import runs ordered newest-first by updatedAt.
func (r *importRegistry) List() []ImportRunView {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	r.pruneLocked(now)

	out := make([]ImportRunView, 0, len(r.runs))
	for _, e := range r.runs {
		stalled := (e.snapshot.State == "running" || e.snapshot.State == "paused") &&
			now.Sub(e.updatedAt) >= importStallThreshold
		out = append(out, ImportRunView{
			RunID:     e.runID,
			AgentID:   e.agentID,
			Snapshot:  cloneImportSnapshot(e.snapshot),
			UpdatedAt: e.updatedAt,
			Stalled:   stalled,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		if !out[i].Snapshot.StartedAt.Equal(out[j].Snapshot.StartedAt) {
			return out[i].Snapshot.StartedAt.After(out[j].Snapshot.StartedAt)
		}
		if out[i].AgentID != out[j].AgentID {
			return out[i].AgentID < out[j].AgentID
		}
		return out[i].RunID < out[j].RunID
	})

	return out
}

// AgentImportPutInput is the request for PUT /api/v1/agent/imports/{runId}.
type AgentImportPutInput struct {
	RunID string `path:"runId" doc:"Agent-generated import run identifier (1-64 chars, [A-Za-z0-9_-])"`
	Body  ImportSnapshot
}

func validateAgentImportInput(in *AgentImportPutInput) *apierr.Problem {
	if !isValidImportRunID(in.RunID) {
		return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "runId must be 1-64 characters matching [A-Za-z0-9_-]")
	}
	b := in.Body
	if b.Source == "" || utf8.RuneCountInString(b.Source) > maxImportSourceLen {
		return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "source must be 1-1024 characters")
	}
	if !isValidImportState(b.State) {
		return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "state must be one of running, paused, finished, cancelled, failed")
	}
	if b.StartedAt.IsZero() {
		return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "startedAt is required")
	}
	if b.FilesDone < 0 || b.FilesTotal < 0 || b.FilesFailed < 0 || b.FilesQueued < 0 {
		return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "file counts must not be negative")
	}
	if b.BytesDone < 0 || b.BytesTotal < 0 {
		return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "byte counts must not be negative")
	}
	if utf8.RuneCountInString(b.CurrentFile) > maxImportFileLen {
		return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "currentFile must be at most 1024 characters")
	}
	if utf8.RuneCountInString(b.CurrentPhase) > maxImportPhaseLen {
		return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "currentPhase must be at most 32 characters")
	}
	if b.CurrentBytesDone != nil && *b.CurrentBytesDone < 0 {
		return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "currentBytesDone must not be negative")
	}
	if b.CurrentBytesTotal != nil && *b.CurrentBytesTotal < 0 {
		return apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed, "currentBytesTotal must not be negative")
	}
	return nil
}

// handleAgentImportPut records an idempotent import-progress snapshot for the
// authenticated machine agent.
func (s *Server) handleAgentImportPut(ctx context.Context, in *AgentImportPutInput) (*struct{}, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	if prob := validateAgentImportInput(in); prob != nil {
		return nil, prob
	}
	if s.imports == nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "import registry unavailable")
	}

	nudge, err := s.imports.Upsert(p.Name, in.RunID, in.Body)
	if err != nil {
		if errors.Is(err, errTooManyImports) {
			return nil, apierr.New(http.StatusTooManyRequests, apierr.CodeTooManyImports, "agent already has 8 running imports")
		}
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "record import snapshot", err)
	}
	if nudge && s.hub != nil {
		s.hub.Broadcast()
	}
	return nil, nil
}

// AgentImportDTO is one entry in GET /api/v1/imports.
type AgentImportDTO struct {
	RunID             string    `json:"runId"`
	AgentID           string    `json:"agentId"`
	Device            string    `json:"device"`
	Source            string    `json:"source"`
	State             string    `json:"state"`
	StartedAt         time.Time `json:"startedAt"`
	UpdatedAt         time.Time `json:"updatedAt"`
	Stalled           bool      `json:"stalled"`
	FilesDone         int64     `json:"filesDone"`
	FilesTotal        int64     `json:"filesTotal"`
	FilesFailed       int64     `json:"filesFailed"`
	FilesQueued       int64     `json:"filesQueued"`
	BytesDone         int64     `json:"bytesDone"`
	BytesTotal        int64     `json:"bytesTotal"`
	CurrentFile       string    `json:"currentFile,omitempty"`
	CurrentPhase      string    `json:"currentPhase,omitempty"`
	CurrentBytesDone  *int64    `json:"currentBytesDone,omitempty"`
	CurrentBytesTotal *int64    `json:"currentBytesTotal,omitempty"`
}

// ListImportsOutput is the response for GET /api/v1/imports.
type ListImportsOutput struct {
	Body struct {
		Imports []AgentImportDTO `json:"imports"`
	}
}

// DeleteImportInput identifies the run to dismiss from the browser's list.
type DeleteImportInput struct {
	AgentID string `path:"agentId"`
	RunID   string `path:"runId"`
}

func isImportDismissal(r *http.Request) bool {
	ids, ok := strings.CutPrefix(r.URL.Path, "/api/v1/imports/")
	if r.Method != http.MethodDelete || !ok || strings.Count(ids, "/") != 1 {
		return false
	}
	p, ok := auth.From(r.Context())
	return ok && p.Kind == auth.KindUser && p.Authenticated
}

func (s *Server) handleDeleteImport(_ context.Context, in *DeleteImportInput) (*struct{}, error) {
	if s.imports == nil || !s.imports.Delete(in.AgentID, in.RunID) {
		return nil, huma.Error404NotFound("import run not found")
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return nil, nil
}

func (s *Server) handleListImports(ctx context.Context, _ *struct{}) (*ListImportsOutput, error) {
	out := &ListImportsOutput{}
	out.Body.Imports = []AgentImportDTO{}
	if s.imports == nil {
		return out, nil
	}

	views := s.imports.List()
	deviceLabels := make(map[string]string)
	out.Body.Imports = make([]AgentImportDTO, 0, len(views))
	for _, v := range views {
		label, cached := deviceLabels[v.AgentID]
		if !cached {
			if s.db != nil && s.db.Reader != nil {
				if p, err := s.db.Reader.GetDevicePairingByAgentID(ctx, v.AgentID); err == nil {
					label = p.FriendlyLabel
				}
			}
			deviceLabels[v.AgentID] = label
		}
		out.Body.Imports = append(out.Body.Imports, AgentImportDTO{
			RunID:             v.RunID,
			AgentID:           v.AgentID,
			Device:            label,
			Source:            v.Snapshot.Source,
			State:             v.Snapshot.State,
			StartedAt:         v.Snapshot.StartedAt,
			UpdatedAt:         v.UpdatedAt,
			Stalled:           v.Stalled,
			FilesDone:         v.Snapshot.FilesDone,
			FilesTotal:        v.Snapshot.FilesTotal,
			FilesFailed:       v.Snapshot.FilesFailed,
			FilesQueued:       v.Snapshot.FilesQueued,
			BytesDone:         v.Snapshot.BytesDone,
			BytesTotal:        v.Snapshot.BytesTotal,
			CurrentFile:       v.Snapshot.CurrentFile,
			CurrentPhase:      v.Snapshot.CurrentPhase,
			CurrentBytesDone:  v.Snapshot.CurrentBytesDone,
			CurrentBytesTotal: v.Snapshot.CurrentBytesTotal,
		})
	}
	return out, nil
}
