package settings

import (
	"context"
	"errors"
	"fmt"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

const publishEnabledKey = "publish.enabled"

// ErrAlreadyPublishing is returned by ActivatePublishing when publishing is on.
var ErrAlreadyPublishing = errors.New("settings: publishing is already on")

// ActivatePublishing runs prepare and stores publish.enabled in one writer
// transaction, then makes it effective. It is the only writer of that key
// (docs/curation.md 9). When it fails nothing was changed.
func (s *Store) ActivatePublishing(ctx context.Context, actor string, prepare func(*sqlcgen.Queries) error) error {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	if s.Effective().Publish.Enabled {
		return ErrAlreadyPublishing
	}
	err := s.db.InTx(ctx, func(q *sqlcgen.Queries) error {
		if err := prepare(q); err != nil {
			return err
		}
		if _, err := q.UpsertAppSetting(ctx, sqlcgen.UpsertAppSettingParams{
			Key: publishEnabledKey, Value: "true", UpdatedBy: actor,
		}); err != nil {
			return fmt.Errorf("upsert %q: %w", publishEnabledKey, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Committed: the running process must not keep the old behaviour, even
	// if reading the settings back fails.
	if err := s.reloadAndNotify(context.WithoutCancel(ctx)); err != nil {
		next := *s.Effective()
		next.Publish.Enabled = true
		s.effective.Store(&next)
		s.log.Warn("settings: reload after activating publishing", "err", err)
	}
	return nil
}
