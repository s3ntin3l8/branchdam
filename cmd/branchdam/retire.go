package main

import (
	"context"
	"log/slog"
	"strconv"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/retire"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// syncReviewList runs one review list pass under the current settings and
// audits what it trashed by itself.
func syncReviewList(ctx context.Context, database *db.DB, guard *storage.Guard, log *slog.Logger,
	auditSvc *audit.Service, cfg *config.Config,
) (bool, error) {
	res, err := retire.Sync(ctx, database, retire.Config{
		OnReject:          cfg.Retire.OnReject,
		OnUsedInFinal:     cfg.Retire.OnUsedInFinal,
		RemoveFromDevices: cfg.Trash.RemoveFromDevicesDefault,
		Guard:             guard,
		Log:               log,
	})
	// The trash has committed, so audit it even if shutdown has begun.
	auditCtx := context.WithoutCancel(ctx)
	for _, id := range res.Trashed {
		details := map[string]any{"assetId": id, "removeFromDevices": cfg.Trash.RemoveFromDevicesDefault, "reviewList": true, "automatic": true}
		if err := auditSvc.WriteActorAudit(auditCtx, audit.SystemActor, audit.EventAssetTrashed, "asset", strconv.FormatInt(id, 10), details); err != nil {
			log.Warn("retire: failed to write actor audit for asset trash", "err", err)
		}
	}
	return res.Changed, err
}
