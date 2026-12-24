package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	auditPkg "github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/db"
)

type PostBackupOutput struct {
	Body struct {
		Name      string `json:"name" doc:"File name under backups/, next to the database"`
		SizeBytes int64  `json:"sizeBytes"`
	}
}

// Resolve clears the server's write deadline: copying a large database takes
// longer than http.writeTimeoutSecs, and the response follows the copy.
func (*postBackupInput) Resolve(hctx huma.Context) []error {
	if rw, ok := hctx.BodyWriter().(http.ResponseWriter); ok {
		_ = http.NewResponseController(rw).SetWriteDeadline(time.Time{})
	}
	return nil
}

type postBackupInput struct{}

// handlePostBackup writes a copy of the live database (db.DB.Backup) while
// the server keeps running. Admin only; writes wait until the copy is done.
func (s *Server) handlePostBackup(ctx context.Context, _ *postBackupInput) (*PostBackupOutput, error) {
	if err := s.requireSettingsAdmin(ctx); err != nil {
		return nil, err
	}

	file, err := s.db.Backup(ctx)
	if errors.Is(err, db.ErrBackupInProgress) {
		return nil, huma.Error409Conflict("a backup is already running")
	}
	if err != nil {
		s.log.Error("database backup", "err", err)
		return nil, huma.Error500InternalServerError("database backup failed; see the server log")
	}
	s.log.Info("database backup written", "file", file.Name, "sizeBytes", file.SizeBytes, "actor", principalName(ctx))

	if s.audit != nil {
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), auditPkg.EventBackup, "system", "",
			map[string]any{"name": file.Name, "sizeBytes": file.SizeBytes}); err != nil {
			s.log.Warn("audit: backup write failed", "err", err)
		}
	}

	out := &PostBackupOutput{}
	out.Body.Name = file.Name
	out.Body.SizeBytes = file.SizeBytes
	return out, nil
}
