package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/db"
)

// waiter is a background component the shutdown sequence joins.
type waiter interface{ Wait() }

// poolDrainer is a worker pool the shutdown sequence drains.
type poolDrainer interface{ Drain() }

// proberCloser releases the ExifTool processes once the pools are drained.
type proberCloser interface{ Close() }

// services holds what run stops and joins before the database closes. A nil
// field is a component that was not started; scanTracker, drainer, hashPool,
// probePool and prober are always set. Fill the optional ones through joinable,
// so that a nil pointer stays a nil interface.
type services struct {
	supervisor, sweeper, scanTracker, immichSupervisor, publishWorker, drainer waiter

	inboxPoller, trashWorker, thumbWorker, clipWorker, rehashWorker waiter
	hashBackfillWorker, reprobeWorker, geotagWorker, faceWorker     waiter
	smartWorker, transcribeWorker, summaryWorker, ocrWorker         waiter
	tzBackfillWorker, captureClockWorker, captureOffsetWorker       waiter
	cameraNamesWorker                                               waiter
	waitSidecars, waitRequestJobs                                   func()
	tusStore                                                        waiter
	hashPool, probePool                                             poolDrainer
	prober                                                          proberCloser
}

// joinable converts a possibly nil pointer to a waiter.
func joinable[T any, P interface {
	*T
	Wait()
}](p P) waiter {
	if p == nil {
		return nil
	}
	return p
}

// newServices collects everything the startup stages started. waitSidecars
// joins the HTTP server's own background writes, waitRequestJobs the writes
// that outlive the request that started them.
func newServices(st *storageDeps, in *ingestDeps, bg *backgroundWorkers, waitSidecars, waitRequestJobs func()) services {
	return services{
		supervisor:          joinable(in.supervisor),
		sweeper:             joinable(in.sweeper),
		scanTracker:         joinable(in.scanTracker),
		immichSupervisor:    joinable(in.immichSupervisor),
		publishWorker:       joinable(in.publishWorker),
		drainer:             joinable(in.drainer),
		inboxPoller:         joinable(bg.inboxPoller),
		trashWorker:         joinable(bg.trashWorker),
		thumbWorker:         joinable(bg.thumbWorker),
		clipWorker:          joinable(bg.clipWorker),
		rehashWorker:        joinable(bg.rehashWorker),
		hashBackfillWorker:  joinable(bg.hashBackfillWorker),
		reprobeWorker:       joinable(bg.reprobeWorker),
		geotagWorker:        joinable(bg.geotagWorker),
		faceWorker:          joinable(bg.faceWorker),
		smartWorker:         joinable(bg.smartWorker),
		transcribeWorker:    joinable(bg.transcribeWorker),
		summaryWorker:       joinable(bg.summaryWorker),
		ocrWorker:           joinable(bg.ocrWorker),
		tzBackfillWorker:    joinable(bg.tzBackfillWorker),
		captureClockWorker:  joinable(bg.captureClockWorker),
		captureOffsetWorker: joinable(bg.captureOffsetWorker),
		cameraNamesWorker:   joinable(bg.cameraNamesWorker),
		waitSidecars:        waitSidecars,
		waitRequestJobs:     waitRequestJobs,
		tusStore:            joinable(st.tusStore),
		hashPool:            in.hashPool,
		probePool:           in.probePool,
		prober:              in.prober,
	}
}

// runAndClose runs the server until shutdown, joins every component in svc and
// then closes the database.
func runAndClose(ctx context.Context, stop context.CancelFunc, log *slog.Logger, httpServer *http.Server,
	svc services, database *db.DB,
) error {
	// dbUnsafeToClose is set by run() if a shutdown wait times out -- a
	// background goroutine may still hold the writer connection, and
	// closing out from under it is worse than leaving it for process exit
	// to reclaim (SQLite's WAL recovery is designed for exactly that;
	// sql.DB.Close() racing an in-flight write is not).
	//
	// Deliberately not a defer: run() already joins every background
	// goroutine before it returns, so by the time it has it's safe -- and
	// necessary -- to close explicitly on both the success and the error
	// path, rather than skip it via the caller's os.Exit(1) (a deferred
	// closeDatabase would never run once os.Exit is called). The os.Exit(1)
	// calls in the startup stages come before this and rely on process exit
	// for cleanup.
	var dbUnsafeToClose bool
	err := run(ctx, stop, log, httpServer, svc, &dbUnsafeToClose)
	closeDatabase(log, database, dbUnsafeToClose)
	return err
}

// run starts httpServer, blocks until ctx is cancelled (SIGTERM/SIGINT, or a
// serve-time error below calling stop()), then runs the bounded shutdown
// sequence: httpServer.Shutdown followed by joining every background
// goroutine that might still hold the writer DB connection. It returns a
// non-nil error when ListenAndServe fails for a reason other than a normal
// Shutdown-triggered close (e.g. the configured listenAddr is already in
// use) -- previously such a failure logged an error and fell through this
// exact same shutdown path with a nil result, so the process exited 0 even
// though it never successfully started serving (#123).
func run(ctx context.Context, stop context.CancelFunc, log *slog.Logger, httpServer *http.Server,
	svc services, dbUnsafeToClose *bool,
) error {
	// Buffered so the goroutine never blocks sending its result, whether or
	// not run() is still around to receive it by the time it does.
	serveErr := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", httpServer.Addr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server", "err", err)
			serveErr <- err
			stop()
			return
		}
		serveErr <- nil
	}()

	<-ctx.Done()
	log.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		// Deliberately NOT returning here: a scan or watcher goroutine
		// started before shutdown began may still be running and holding
		// the writer connection (pipeline.ScanTracker / WatcherSupervisor),
		// and returning early would skip joining them below -- tearing the
		// process down mid-write exactly like an unclean crash, the thing
		// this whole sequence exists to avoid. httpServer.Shutdown has two
		// distinct failure modes, not one: an early listener-Close error
		// (returned while shutdownCtx still has most of its budget left),
		// or -- the realistic case -- shutdownCtx's own deadline firing,
		// which means requests/connections were still active when the
		// timeout hit. Either way, joining the background work below is
		// exactly what should happen next, not a reason to skip past it.
		log.Error("shutdown error, continuing to join background work before exit", "err", err)
	}

	// The joins below get their OWN fresh deadline, deliberately NOT
	// shutdownCtx: in the realistic failure case above, shutdownCtx is
	// already expired by the time Shutdown returns its error, so reusing it
	// here would give every waitBounded call effectively zero real time
	// before giving up -- silently defeating the whole point of falling
	// through instead of exiting immediately, while still logging
	// "timed out" as if each component had gotten a real drain window.
	joinCtx, joinCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer joinCancel()
	if svc.waitRequestJobs != nil {
		// Password-reset jobs and token last_used_at updates were started by
		// requests and use the writer DB after the response. Joined first,
		// right after the HTTP server; this also aborts reset emails that are
		// still being sent.
		if !waitBounded(joinCtx, log, "request background jobs", svc.waitRequestJobs) {
			*dbUnsafeToClose = true
		}
	}
	if svc.supervisor != nil {
		// Watchers already stopped on ctx.Done; Wait() joins each location's
		// consumer goroutine, which holds the writer DB and calls Commit
		// directly (never Pool.Submit), so it must finish before db.Close.
		if !waitBounded(joinCtx, log, "supervisor.Wait()", svc.supervisor.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.sweeper != nil {
		// Sweepers already stopped scheduling new passes on ctx.Done; Wait()
		// joins each location's in-flight pass (runOneSweep), which holds
		// the writer DB, so it must finish before db.Close.
		if !waitBounded(joinCtx, log, "sweeper.Wait()", svc.sweeper.Wait) {
			*dbUnsafeToClose = true
		}
	}
	// scanTracker.Wait() joins every in-flight RunScan goroutine (started
	// via POST /api/v1/scan) before the database closes.
	if !waitBounded(joinCtx, log, "scanTracker.Wait()", svc.scanTracker.Wait) {
		*dbUnsafeToClose = true
	}
	if svc.immichSupervisor != nil {
		// The worker immichSupervisor currently owns, if any, is ctx-bound
		// (Start's derived context is cancelled by ctx.Done()); Wait joins
		// it before the database closes, matching the supervisor/scan
		// paths. Wait() itself is also a safe no-op when Immich was never
		// configured or Reload last left it stopped.
		if !waitBounded(joinCtx, log, "immichSupervisor.Wait()", svc.immichSupervisor.Wait) {
			*dbUnsafeToClose = true
		}
	}
	// publishWorker's loop stops on ctx.Done; Wait joins its current pass,
	// which writes through short transactions, before db.Close.
	if svc.publishWorker != nil {
		if !waitBounded(joinCtx, log, "publishWorker.Wait()", svc.publishWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	// drainer.Start's loop already stopped scheduling new passes on
	// ctx.Done; Wait() joins its current pass (each event its own
	// transaction against the writer DB) before the database closes.
	if !waitBounded(joinCtx, log, "drainer.Wait()", svc.drainer.Wait) {
		*dbUnsafeToClose = true
	}
	// The trash worker's reconcile pass records purges on the writer DB
	// (one short transaction per node); join it before the database closes.
	if svc.inboxPoller != nil {
		if !waitBounded(joinCtx, log, "inboxPoller.Wait()", svc.inboxPoller.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.trashWorker != nil {
		if !waitBounded(joinCtx, log, "trashWorker.Wait()", svc.trashWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.thumbWorker != nil {
		// Same reasoning as drainer.Wait() above: thumbWorker's own pass
		// holds the writer DB connection (each node's SetThumbState is its
		// own transaction) and must finish before db.Close.
		if !waitBounded(joinCtx, log, "thumbWorker.Wait()", svc.thumbWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.clipWorker != nil {
		// An in-flight ffmpeg is killed on ctx.Done without recording
		// anything; Wait joins the loop and drains the pool before db.Close.
		if !waitBounded(joinCtx, log, "clipWorker.Wait()", svc.clipWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.rehashWorker != nil {
		// The in-flight file hash aborts on ctx.Done without recording
		// anything; Wait joins the loop (each outcome its own short
		// writer transaction) before db.Close.
		if !waitBounded(joinCtx, log, "rehashWorker.Wait()", svc.rehashWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.hashBackfillWorker != nil {
		// Same shape as rehashWorker: an in-flight read aborts on ctx.Done
		// without recording anything; Wait joins the loop and drains the
		// pool (each outcome its own short writer transaction) before
		// db.Close.
		if !waitBounded(joinCtx, log, "hashBackfillWorker.Wait()", svc.hashBackfillWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.reprobeWorker != nil {
		// The in-flight file's commit is one short writer transaction; the
		// loop stops on ctx.Done and Wait joins it before db.Close.
		if !waitBounded(joinCtx, log, "reprobeWorker.Wait()", svc.reprobeWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.geotagWorker != nil {
		// Its loop stops on ctx.Done; Wait joins the current pass (which
		// may include an in-flight InheritMetadata call) before db.Close.
		if !waitBounded(joinCtx, log, "geotagWorker.Wait()", svc.geotagWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.faceWorker != nil {
		// The pass loop stops on ctx.Done; Wait joins it and drains the
		// pool, whose in-flight scans end with one short writer transaction.
		if !waitBounded(joinCtx, log, "faceWorker.Wait()", svc.faceWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.smartWorker != nil {
		// Same shape as the face worker: each in-flight embed ends with one
		// short writer transaction.
		if !waitBounded(joinCtx, log, "smartWorker.Wait()", svc.smartWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.transcribeWorker != nil {
		// Same shape as the smart-search worker: each in-flight
		// transcription ends with one short writer transaction, and the
		// temporary audio file is removed outside it.
		if !waitBounded(joinCtx, log, "transcribeWorker.Wait()", svc.transcribeWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.summaryWorker != nil {
		// Each summary ends with one short writer transaction; the LLM
		// call itself runs outside it.
		if !waitBounded(joinCtx, log, "summaryWorker.Wait()", svc.summaryWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.ocrWorker != nil {
		// Same shape as the transcription worker: each in-flight scan ends
		// with one short writer transaction.
		if !waitBounded(joinCtx, log, "ocrWorker.Wait()", svc.ocrWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.tzBackfillWorker != nil {
		// Each page of the capture-time backfill ends with one short writer
		// transaction; Wait also refuses new jobs.
		if !waitBounded(joinCtx, log, "tzBackfillWorker.Wait()", svc.tzBackfillWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.captureClockWorker != nil {
		if !waitBounded(joinCtx, log, "captureClockWorker.Wait()", svc.captureClockWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.captureOffsetWorker != nil {
		if !waitBounded(joinCtx, log, "captureOffsetWorker.Wait()", svc.captureOffsetWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.cameraNamesWorker != nil {
		if !waitBounded(joinCtx, log, "cameraNamesWorker.Wait()", svc.cameraNamesWorker.Wait) {
			*dbUnsafeToClose = true
		}
	}
	if svc.waitSidecars != nil {
		// The sidecar write-back's debounce timer and an in-flight flush
		// (file writes, then one actor_audit write each) end before db.Close.
		if !waitBounded(joinCtx, log, "sidecar write-back", svc.waitSidecars) {
			*dbUnsafeToClose = true
		}
	}
	if svc.tusStore != nil {
		// The expiry sweep stops on ctx.Done; Wait joins it before the
		// process exits. It touches only the staging directory, never the
		// database, so a slow pass cannot block the writer.
		if !waitBounded(joinCtx, log, "tusStore.Wait()", svc.tusStore.Wait) {
			*dbUnsafeToClose = true
		}
	}

	// Drain waits for worker goroutines to finish their current job before the
	// database closes. The hash pool goes first: a hash job may be blocked
	// handing its result to the probe pool, and that SubmitWait returns false
	// immediately once the (already cancelled) probe pool's context is done.
	if !waitBounded(joinCtx, log, "hashPool.Drain()", svc.hashPool.Drain) {
		*dbUnsafeToClose = true
	}
	if !waitBounded(joinCtx, log, "probePool.Drain()", svc.probePool.Drain) {
		*dbUnsafeToClose = true
	}
	// Close the shared read pool after both scan and thumbnail work joins.
	svc.prober.Close()
	log.Info("server stopped")

	// By this point httpServer.Shutdown has returned, which per net/http's
	// own contract means ListenAndServe has already (or is about to have)
	// returned too -- so serveErr is either already populated or about to
	// be, well within this bound. A genuine serve-time error (e.g. a bind
	// failure) takes priority over a nil/clean result: it's the reason ctx
	// was cancelled in the first place, and the caller needs to know
	// startup never actually succeeded.
	select {
	case err := <-serveErr:
		return err
	case <-time.After(100 * time.Millisecond):
		return nil
	}
}

// waitBounded blocks on waitFunc until it returns or ctx is done, whichever
// comes first, returning whether waitFunc completed within ctx's deadline.
// The goroutine running waitFunc is leaked if ctx's deadline wins (it may
// still be blocked on real work) -- acceptable here since this only runs
// once, immediately before process exit.
func waitBounded(ctx context.Context, log *slog.Logger, name string, waitFunc func()) bool {
	done := make(chan struct{})
	go func() {
		waitFunc()
		close(done)
	}()

	select {
	case <-done:
		return true
	case <-ctx.Done():
		log.Warn("shutdown wait timed out", "component", name, "err", ctx.Err())
		return false
	}
}

// closeDatabase is the single database.Close() call site, skipped when unsafe
// is true (see runAndClose).
func closeDatabase(log *slog.Logger, database *db.DB, unsafe bool) {
	if unsafe {
		log.Error("shutdown: skipping database close -- a background goroutine may still hold the writer connection")
		return
	}
	if err := database.Close(); err != nil {
		log.Error("close database", "err", err)
	}
}
