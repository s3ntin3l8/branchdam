package main

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"syscall"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/auth"
	"github.com/s3ntin3l8/branchdam/internal/config"
	"github.com/s3ntin3l8/branchdam/internal/httpapi"
)

// newHTTPServer builds the API/SPA server from what the startup stages started.
func newHTTPServer(ctx context.Context, log *slog.Logger, cfg *config.Config, st *storageDeps, in *ingestDeps,
	bg *backgroundWorkers, au *authDeps, spa fs.FS, requestRestart func(),
) (*httpapi.Server, *http.Server) {
	database, guard, settingsStore := st.database, st.guard, st.settingsStore
	patPepper, tusStore := st.patPepper, st.tusStore
	pairingService, localAuthDeps := au.pairing, au.localAuth

	thumbWorkerRunning := bg.thumbWorker != nil
	srv := httpapi.New(httpapi.Deps{
		Config: cfg, Settings: settingsStore, Log: log, DB: database, Guard: guard, Prober: in.prober,
		Pool: in.hashPool, ProbePool: in.probePool, Dedup: in.ingestDedup, ReadLimiter: in.readLimiter,
		Engine: in.engine, Hub: in.hub, SPA: spa, Version: version,
		Tracker: in.scanTracker, Shutdown: ctx.Done(), ThumbCache: bg.thumbCache,
		HashBackfillPolicy: cfg.Workers.FullHashPolicy,
		ThumbWorkerRunning: &thumbWorkerRunning,
		Inbox:              bg.inboxPoller,
		RequestRestart:     requestRestart,
		Pairing:            pairingService,
		PAT:                auth.NewPATService(database, patPepper).WithAdminConfirmMaxAge(time.Duration(cfg.Authz.AdminConfirmMaxAge)),
		LocalAuth:          localAuthDeps,
		Attribution:        in.attributionSvc,
		Audit:              in.auditSvc,
		Watcher:            in.supervisor,
		Geotag:             bg.geotagWorker,
		Faces:              bg.faceWorker,
		SmartSearch:        bg.smartSearcher,
		TagRules:           bg.smartWorker,
		TagSuggestions:     bg.smartWorker,
		CaptureTZBackfill:  bg.tzBackfillWorker,
		Summaries:          bg.summaryWorker,
		Transcriber:        bg.transcribeWorker,
		OCR:                bg.ocrWorker,
		ClipWorker:         bg.smartWorker,
		FaceCrops:          bg.faceCrops,
		UploadHold:         bg.uploadHold,
		ImmichPeople:       in.immichSupervisor,
		TUS:                tusStore,
	})
	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       time.Duration(cfg.HTTP.ReadTimeoutSecs) * time.Second,
		WriteTimeout:      time.Duration(cfg.HTTP.WriteTimeoutSecs) * time.Second,
	}
	return srv, httpServer
}

// reexec serves a restart request (POST /api/v1/restart). It is reached via the
// same shutdown path as SIGTERM -- run() has already returned cleanly
// and the database is closed. Re-exec in place rather than falling off
// the end of main: unlike relying on a supervisor to restart an exited
// process (compose.yaml's restart: unless-stopped), this works
// identically under Docker, systemd, and a bare `go run`/`make dev-api`
// with no supervisor at all. execve replaces the whole process image
// (all threads, not just this goroutine), so a goroutine leaked by a
// timed-out waitBounded join inside run() cannot survive into the new
// process -- strictly safer than the plain-exit path, which merely
// races the OS reaping the same leak. os.Executable(), not os.Args[0],
// which can be a relative path that a changed working directory would
// resolve wrong. Inherits the current environment: config.yaml IS
// re-read from disk, but .env is NOT (Compose injects it only at
// container start) -- see docs/operations.md.
func reexec(log *slog.Logger) {
	log.Info("restarting")
	exe, err := os.Executable()
	if err == nil {
		err = syscall.Exec(exe, os.Args, os.Environ())
		// syscall.Exec only returns on failure -- success replaces this
		// process entirely and nothing below ever runs.
	}
	log.Error("restart: exec failed, exiting for a supervisor to restart instead", "err", err)
	os.Exit(1)
}
