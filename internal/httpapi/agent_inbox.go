package httpapi

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zeebo/blake3"

	"github.com/s3ntin3l8/branchdam/internal/apierr"
	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
	"github.com/s3ntin3l8/branchdam/internal/mediatype"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// A paired device's side of the inbox (docs/curation.md 7.5). The device is
// always the authenticated principal; no header or body field names it.

// agentInboxHeaders names the request headers POST /api/v1/agent/inbox reads
// (the body is the raw file).
var agentInboxHeaders = struct {
	Filename   string
	FileMtime  string
	Blake3Hash string
}{
	Filename:   "X-Filename",
	FileMtime:  "X-File-Mtime",
	Blake3Hash: "X-Blake3-Hash",
}

const (
	inboxStatusReceived     = "RECEIVED"
	inboxStatusDeduplicated = "DEDUPLICATED"

	// maxInboxNameBytes leaves room under the usual 255-byte name limit for
	// the collision suffix.
	maxInboxNameBytes = 240
)

// AgentInboxUploadResponse answers POST /api/v1/agent/inbox.
type AgentInboxUploadResponse struct {
	// Status is RECEIVED (a new item) or DEDUPLICATED (the server already had
	// these bytes, waiting in the inbox or filed in the library).
	Status string `json:"status"`
	// ItemID is the inbox item. Omitted when the bytes are answered by a node
	// the device has no inbox item for.
	ItemID int64  `json:"itemId,omitempty"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// NodeUUID is the node that holds the content, once filed.
	NodeUUID string `json:"nodeUuid,omitempty"`
	// LifecycleState is that node's state (ACTIVE, HIDDEN or TRASHED) when
	// the answer is the node itself.
	LifecycleState string `json:"lifecycleState,omitempty"`
	Blake3Hash     string `json:"blake3Hash"`
	// BytesWritten is what this request's body carried; 0 when the claimed
	// hash was answered before the body was read.
	BytesWritten int64 `json:"bytesWritten"`
}

// agentInboxItemDTO is one of the calling device's items.
type agentInboxItemDTO struct {
	ItemID     int64  `json:"itemId"`
	FileName   string `json:"fileName"`
	SizeBytes  int64  `json:"sizeBytes"`
	Blake3Hash string `json:"blake3Hash,omitempty"`
	State      string `json:"state" enum:"WAITING,HELD,FILED,DISMISSED,FAILED"`
	Reason     string `json:"reason,omitempty"`
	NodeUUID   string `json:"nodeUuid,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	UpdatedAt  int64  `json:"updatedAt"`
}

type AgentListInboxOutput struct {
	Body struct {
		Items []agentInboxItemDTO `json:"items"`
	}
}

func (s *Server) handleAgentListInbox(ctx context.Context, _ *struct{}) (*AgentListInboxOutput, error) {
	p, ok := auth.From(ctx)
	if !ok || p.Kind != auth.KindMachine {
		return nil, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required")
	}
	rows, err := s.db.Reader.ListInboxItemsByAgent(ctx, sqlcgen.ListInboxItemsByAgentParams{
		AgentID: p.Name, MaxRows: maxInboxItems,
	})
	if err != nil {
		return nil, apierr.New(http.StatusInternalServerError, apierr.CodeInternal, "list inbox", err)
	}
	out := &AgentListInboxOutput{}
	out.Body.Items = make([]agentInboxItemDTO, 0, len(rows))
	for _, r := range rows {
		out.Body.Items = append(out.Body.Items, agentInboxItemDTO{
			ItemID: r.ID, FileName: r.FileName, SizeBytes: r.SizeBytes, Blake3Hash: r.FullHash.String,
			State: r.State, Reason: r.Reason.String, NodeUUID: r.NodeUuid.String,
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		})
	}
	return out, nil
}

// inboxFilename validates the untrusted original name: a base name the upload
// routes would accept, which the poller will also take.
func inboxFilename(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", ErrInvalidFilename
	}
	name, err := cleanUploadFilename(raw)
	if err != nil {
		return "", err
	}
	if inbox.SkipName(name) || len(name) > maxInboxNameBytes || !utf8.ValidString(name) ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", ErrInvalidFilename
	}
	if mediatype.IsHousekeepingFile(name) {
		return "", ErrSkippedFile
	}
	return name, nil
}

// splitInboxName splits name where a collision suffix goes. A manifest keeps
// ".dam.json" (and its render's extension before it) behind the suffix.
func splitInboxName(name string) (stem, ext string) {
	const manifest = ".dam.json"
	if strings.HasSuffix(strings.ToLower(name), manifest) {
		base := name[:len(name)-len(manifest)]
		if inner := filepath.Ext(base); mediatype.IsVideo(inner) || mediatype.IsImage(inner) {
			base = strings.TrimSuffix(base, inner)
		}
		return base, name[len(base):]
	}
	ext = filepath.Ext(name)
	return strings.TrimSuffix(name, ext), ext
}

func (s *Server) handleAgentInboxUpload(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok || p.Kind != auth.KindMachine {
		writeUploadProblem(w, apierr.New(http.StatusForbidden, apierr.CodeAuthForbidden, "agent machine principal required"))
		return
	}
	box, ok := inbox.Location(s.guard)
	if ok {
		// A folder that went away since the location was loaded.
		info, err := os.Stat(box.RootPath)
		ok = err == nil && info.IsDir()
	}
	if !ok {
		writeUploadProblem(w, apierr.New(http.StatusConflict, apierr.CodeInboxNotConfigured, "no inbox is configured"))
		return
	}
	name, err := inboxFilename(r.Header.Get(agentInboxHeaders.Filename))
	if err != nil {
		s.writeUploadError(r.Context(), w, err)
		return
	}
	mtime, err := strconv.ParseInt(r.Header.Get(agentInboxHeaders.FileMtime), 10, 64)
	if err != nil || mtime <= 0 {
		writeUploadProblem(w, apierr.New(http.StatusBadRequest, apierr.CodeValidationFailed,
			agentInboxHeaders.FileMtime+" must be the file's mtime in Unix seconds"))
		return
	}

	w, finishUpload := s.uploadTimeouts(w, r)
	defer finishUpload()
	defer s.uploadHold.Begin()()

	res, err := s.receiveInboxFile(r.Context(), box, inboxUpload{
		agentID: p.Name, name: name, mtime: time.Unix(mtime, 0),
		expected: strings.ToLower(strings.TrimSpace(r.Header.Get(agentInboxHeaders.Blake3Hash))),
		length:   r.ContentLength, body: r.Body,
	})
	if err != nil {
		s.writeUploadError(r.Context(), w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	status := http.StatusCreated
	if res.Status == inboxStatusDeduplicated {
		w.Header().Set("X-Dedup", "true")
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(res)
}

type inboxUpload struct {
	agentID, name, expected string
	mtime                   time.Time
	length                  int64 // declared Content-Length, -1 if unknown
	body                    io.Reader
}

// receiveInboxFile stages the body under a ".upload-*.part" name the poller
// ignores, verifies it, then moves it into the inbox without replacing
// anything.
func (s *Server) receiveInboxFile(ctx context.Context, box storage.Location, u inboxUpload) (*AgentInboxUploadResponse, error) {
	// As on the agent upload, a claimed hash the server already holds is
	// answered before the body is read.
	if u.expected != "" {
		res, err := s.inboxDuplicate(ctx, u.agentID, u.expected, nil)
		if err != nil || res != nil {
			return res, err
		}
	}
	if u.length > DefaultMaxUploadSizeBytes {
		return nil, ErrFileTooLarge
	}
	if s.exceedsFreeSpace(u.length, box.RootPath) {
		return nil, fmt.Errorf("inbox upload: %w", syscall.ENOSPC)
	}

	out, part, err := s.createStagingPart(box.RootPath)
	if err != nil {
		return nil, err
	}
	// The part is gone once renamed into place; this removes it otherwise.
	defer func() {
		_ = out.Close()
		if err := s.removeFile(part); err != nil {
			s.log.Warn("inbox upload: remove staged file", "err", sanitizeForLog(err.Error()))
		}
	}()

	var dst io.Writer = out
	if s.wrapUploadWriter != nil {
		dst = s.wrapUploadWriter(dst)
	}
	hasher := blake3.New()
	n, err := io.Copy(io.MultiWriter(dst, hasher), io.LimitReader(u.body, DefaultMaxUploadSizeBytes+1))
	if err != nil {
		return nil, fmt.Errorf("failed to write stream: %w", err)
	}
	if n > DefaultMaxUploadSizeBytes {
		return nil, ErrFileTooLarge
	}
	hash := hex.EncodeToString(hasher.Sum(nil))
	if u.expected != "" && hash != u.expected {
		return nil, &ChecksumMismatchError{Expected: u.expected, Got: hash}
	}
	if err := out.Sync(); err != nil {
		return nil, fmt.Errorf("failed to sync staging file: %w", err)
	}
	if err := out.Close(); err != nil {
		return nil, fmt.Errorf("failed to close staging file: %w", err)
	}
	if err := s.guard.Chtimes(part, u.mtime, u.mtime); err != nil {
		return nil, fmt.Errorf("failed to set file time: %w", err)
	}
	staged, err := os.Lstat(part)
	if err != nil {
		return nil, fmt.Errorf("failed to stat staging file: %w", err)
	}

	// Proving an archived copy reads that file, so it happens before the lock.
	res, err := s.inboxDuplicate(ctx, u.agentID, hash, staged)
	if err != nil {
		return nil, err
	}
	if res != nil {
		res.BytesWritten = n
		return res, nil
	}

	s.inboxPlaceMu.Lock()
	defer s.inboxPlaceMu.Unlock()
	res, err = s.waitingInboxItem(ctx, u.agentID, hash)
	if err != nil {
		return nil, err
	}
	if res != nil {
		res.BytesWritten = n
		return res, nil
	}

	path, err := s.placeInboxFile(box, part, u.name)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("failed to stat inbox file: %w", err)
	}
	var id int64
	// The file is in place, so a client that hangs up now must not leave it
	// without its device.
	err = s.db.InTx(context.WithoutCancel(ctx), func(q *sqlcgen.Queries) error {
		var err error
		id, err = q.UpsertDeviceInboxItem(context.WithoutCancel(ctx), sqlcgen.UpsertDeviceInboxItemParams{
			FileName: u.name, Path: path, AgentID: u.agentID,
			SizeBytes: info.Size(), MtimeNs: info.ModTime().UnixNano(),
			FullHash: sql.NullString{String: hash, Valid: true},
		})
		return err
	})
	if err != nil {
		if rmErr := s.removeFile(path); rmErr != nil {
			s.log.Warn("inbox upload: remove unrecorded file", "err", sanitizeForLog(rmErr.Error()))
		}
		return nil, fmt.Errorf("failed to record inbox item: %w", err)
	}
	if s.hub != nil {
		s.hub.Broadcast()
	}
	return &AgentInboxUploadResponse{
		Status: inboxStatusReceived, ItemID: id, State: inbox.StateWaiting, Blake3Hash: hash, BytesWritten: n,
	}, nil
}

// inboxDuplicate answers content the server already has: an item still in the
// inbox, a library node whose file proves it holds the bytes, or, when no live
// node records them, a trashed node (a device re-offering trashed content must
// not bring it back). Nil means the file is new. staged describes the received
// file, nil before the body is read.
func (s *Server) inboxDuplicate(ctx context.Context, agentID, hash string, staged fs.FileInfo) (*AgentInboxUploadResponse, error) {
	if res, err := s.waitingInboxItem(ctx, agentID, hash); err != nil || res != nil {
		return res, err
	}
	nodes, err := s.db.Reader.ListArchiveNodesByContentHash(ctx, &hash)
	if err != nil {
		return nil, fmt.Errorf("look up archive nodes by content hash: %w", err)
	}
	for _, n := range nodes {
		if _, ok := inbox.ProveArchived(ctx, s.guard, n, hash, staged); ok {
			return s.filedInboxAnswer(ctx, agentID, hash, n.ID, n.NodeUuid, n.LifecycleState)
		}
	}
	// A live node that proved nothing does not stand in for the file.
	_, err = s.db.Reader.GetMediaNodeByContentHash(ctx, &hash)
	if err == nil {
		return nil, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("look up node by content hash: %w", err)
	}
	trashed, err := s.db.Reader.GetTrashedNodeByContentHash(ctx, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up trashed node by content hash: %w", err)
	}
	return s.filedInboxAnswer(ctx, agentID, hash, trashed.ID, trashed.NodeUuid, trashed.LifecycleState)
}

// waitingInboxItem answers from an open item holding these bytes, the caller's
// own first. A row whose file is gone or changed answers nothing.
func (s *Server) waitingInboxItem(ctx context.Context, agentID, hash string) (*AgentInboxUploadResponse, error) {
	items, err := s.db.Reader.ListInboxItemsByHash(ctx, sql.NullString{String: hash, Valid: true})
	if err != nil {
		return nil, fmt.Errorf("look up inbox items by content hash: %w", err)
	}
	var found *sqlcgen.InboxItem
	for i := range items {
		item := &items[i]
		if item.State == inbox.StateFiled {
			continue
		}
		info, err := os.Lstat(item.Path)
		if err != nil || !info.Mode().IsRegular() || info.Size() != item.SizeBytes || info.ModTime().UnixNano() != item.MtimeNs {
			continue
		}
		if found == nil || (item.AgentID.String == agentID && found.AgentID.String != agentID) {
			found = item
		}
	}
	if found == nil {
		return nil, nil
	}
	return &AgentInboxUploadResponse{
		Status: inboxStatusDeduplicated, ItemID: found.ID, State: found.State, Reason: found.Reason.String,
		Blake3Hash: hash,
	}, nil
}

// filedInboxAnswer names the node that holds the content, with the caller's
// own item for it if there is one.
func (s *Server) filedInboxAnswer(ctx context.Context, agentID, hash string, nodeID int64,
	nodeUUID, lifecycle string,
) (*AgentInboxUploadResponse, error) {
	items, err := s.db.Reader.ListInboxItemsByHash(ctx, sql.NullString{String: hash, Valid: true})
	if err != nil {
		return nil, fmt.Errorf("look up inbox items by content hash: %w", err)
	}
	res := &AgentInboxUploadResponse{
		Status: inboxStatusDeduplicated, State: inbox.StateFiled, NodeUUID: nodeUUID,
		LifecycleState: lifecycle, Blake3Hash: hash,
	}
	for _, item := range items {
		if item.State == inbox.StateFiled && item.AgentID.String == agentID && item.FiledNodeID.Int64 == nodeID {
			res.ItemID, res.Reason = item.ID, item.Reason.String
			break
		}
	}
	return res, nil
}

// placeInboxFile moves the staged file to name in the inbox root, or to the
// first free "stem_N" form of it, never replacing a file.
func (s *Server) placeInboxFile(box storage.Location, part, name string) (string, error) {
	stem, ext := splitInboxName(name)
	candidate := name
	for i := 1; ; i++ {
		if !filepath.IsLocal(candidate) || filepath.Base(candidate) != candidate {
			return "", ErrPathEscapes
		}
		path := filepath.Join(box.RootPath, candidate)
		candidate = stem + "_" + strconv.Itoa(i) + ext

		// Lstat, so a symlink at the name counts as taken and is not followed.
		if _, err := os.Lstat(path); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("failed to check inbox path: %w", err)
		}
		err := s.moveNoReplace(part, path)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("failed to place inbox file: %w", err)
		}
		return path, nil
	}
}

// moveNoReplace gives the file at from the name to, failing with fs.ErrExist
// when to exists. Without hardlinks and renameat2 it reserves the name
// exclusively and renames onto it, so a partly written file is never visible.
func (s *Server) moveNoReplace(from, to string) error {
	err := s.linkStagedFile(from, to)
	if err == nil {
		return nil // the caller removes the staged name
	}
	if !isLinkUnsupportedErr(err) {
		return err
	}
	err = s.renameStagedFileNoReplace(from, to)
	if !isRenameNoReplaceUnsupportedErr(err) {
		return err
	}
	reserved, err := s.guard.CreateExcl(to, 0o644)
	if err != nil {
		return err
	}
	if err := reserved.Close(); err != nil {
		return errors.Join(err, s.removeFile(to))
	}
	if err := s.guard.Rename(from, to); err != nil {
		return errors.Join(err, s.removeFile(to))
	}
	return nil
}
