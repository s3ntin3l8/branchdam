package main

import (
	"context"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/cameranames"
	"github.com/s3ntin3l8/branchdam/internal/captureclock"
	"github.com/s3ntin3l8/branchdam/internal/captureoffset"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/faces"
	"github.com/s3ntin3l8/branchdam/internal/geotag"
	"github.com/s3ntin3l8/branchdam/internal/hashbackfill"
	"github.com/s3ntin3l8/branchdam/internal/inbox"
	"github.com/s3ntin3l8/branchdam/internal/ocr"
	"github.com/s3ntin3l8/branchdam/internal/pipeline"
	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/prune"
	"github.com/s3ntin3l8/branchdam/internal/publish"
	"github.com/s3ntin3l8/branchdam/internal/rehash"
	"github.com/s3ntin3l8/branchdam/internal/reprobe"
	"github.com/s3ntin3l8/branchdam/internal/smartsearch"
	"github.com/s3ntin3l8/branchdam/internal/summarize"
	"github.com/s3ntin3l8/branchdam/internal/sync"
	"github.com/s3ntin3l8/branchdam/internal/thumbs"
	"github.com/s3ntin3l8/branchdam/internal/transcribe"
	"github.com/s3ntin3l8/branchdam/internal/tusupload"
	"github.com/s3ntin3l8/branchdam/internal/tzbackfill"
	"github.com/s3ntin3l8/branchdam/internal/workers"
)

// joinRecorder stands in for any component the shutdown sequence joins.
type joinRecorder struct{ record func() }

func (r joinRecorder) Wait()  { r.record() }
func (r joinRecorder) Drain() { r.record() }
func (r joinRecorder) Close() { r.record() }

// assertNoZeroField fails for every field of the struct v left unset.
func assertNoZeroField(t *testing.T, v any) {
	t.Helper()
	rv := reflect.ValueOf(v)
	for i := range rv.NumField() {
		if rv.Field(i).IsZero() {
			t.Errorf("%s.%s is not set", rv.Type().Name(), rv.Type().Field(i).Name)
		}
	}
}

func TestRunAndCloseJoinsEveryComponentBeforeClosingTheDatabase(t *testing.T) {
	database := mainTestOpenDB(t)
	dbOpen := func() error {
		return database.InTx(context.Background(), func(*sqlcgen.Queries) error { return nil })
	}

	var joined []string
	fake := func(name string) joinRecorder {
		return joinRecorder{record: func() {
			if err := dbOpen(); err != nil {
				t.Errorf("%s joined after the database closed: %v", name, err)
			}
			joined = append(joined, name)
		}}
	}
	svc := services{
		supervisor: fake("supervisor"), sweeper: fake("sweeper"), scanTracker: fake("scanTracker"),
		immichSupervisor: fake("immichSupervisor"), publishWorker: fake("publishWorker"), drainer: fake("drainer"),
		inboxPoller: fake("inboxPoller"), trashWorker: fake("trashWorker"),
		thumbWorker: fake("thumbWorker"), clipWorker: fake("clipWorker"),
		rehashWorker: fake("rehashWorker"), hashBackfillWorker: fake("hashBackfillWorker"),
		reprobeWorker: fake("reprobeWorker"), geotagWorker: fake("geotagWorker"),
		faceWorker: fake("faceWorker"), smartWorker: fake("smartWorker"),
		transcribeWorker: fake("transcribeWorker"), summaryWorker: fake("summaryWorker"),
		ocrWorker: fake("ocrWorker"), tzBackfillWorker: fake("tzBackfillWorker"),
		captureClockWorker: fake("captureClockWorker"), captureOffsetWorker: fake("captureOffsetWorker"),
		cameraNamesWorker: fake("cameraNamesWorker"), waitSidecars: fake("waitSidecars").record,
		waitRequestJobs: fake("waitRequestJobs").record,
		tusStore:        fake("tusStore"), hashPool: fake("hashPool"), probePool: fake("probePool"),
		prober: fake("prober"),
	}
	assertNoZeroField(t, svc)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	log := slog.New(slog.DiscardHandler)
	if err := runAndClose(ctx, cancel, log, &http.Server{Addr: "127.0.0.1:0"}, svc, database); err != nil {
		t.Fatalf("runAndClose: %v", err)
	}

	want := []string{
		"waitRequestJobs", "supervisor", "sweeper", "scanTracker", "immichSupervisor", "publishWorker", "drainer", "inboxPoller",
		"trashWorker", "thumbWorker", "clipWorker", "rehashWorker", "hashBackfillWorker",
		"reprobeWorker", "geotagWorker", "faceWorker", "smartWorker", "transcribeWorker",
		"summaryWorker", "ocrWorker", "tzBackfillWorker", "captureClockWorker",
		"captureOffsetWorker", "cameraNamesWorker", "waitSidecars", "tusStore", "hashPool",
		"probePool", "prober",
	}
	// A services field that run() never joins would otherwise go unnoticed.
	if n := reflect.TypeOf(svc).NumField(); len(want) != n {
		t.Errorf("expected %d joins for %d services fields", len(want), n)
	}
	if !slices.Equal(joined, want) {
		t.Errorf("join order = %v, want %v", joined, want)
	}
	if err := dbOpen(); err == nil {
		t.Error("database still open after runAndClose")
	}
}

func TestNewServicesCoversEveryStartedComponent(t *testing.T) {
	// A worker added to a startup struct needs a services field of the same
	// name, or nothing joins it.
	joinMethods := []string{"Wait", "Drain"}
	servicesType := reflect.TypeOf(services{})
	for _, started := range []any{storageDeps{}, ingestDeps{}, backgroundWorkers{}} {
		st := reflect.TypeOf(started)
		for i := range st.NumField() {
			field := st.Field(i)
			for _, m := range joinMethods {
				if _, ok := field.Type.MethodByName(m); !ok {
					continue
				}
				if _, ok := servicesType.FieldByName(field.Name); !ok {
					t.Errorf("%s.%s has %s() but services has no field for it", st.Name(), field.Name, m)
				}
			}
		}
	}

	assertNoZeroField(t, newServices(
		&storageDeps{tusStore: &tusupload.Store{}},
		&ingestDeps{
			supervisor: &pipeline.WatcherSupervisor{}, sweeper: &pipeline.SweeperSupervisor{},
			scanTracker: &pipeline.ScanTracker{}, immichSupervisor: &sync.Supervisor{}, publishWorker: &publish.Worker{},
			drainer: &agent.Drainer{}, prober: &probe.Prober{},
			hashPool: &workers.Pool[string]{}, probePool: &workers.Pool[string]{},
		},
		&backgroundWorkers{
			inboxPoller: &inbox.Poller{}, trashWorker: &prune.TrashWorker{},
			thumbWorker: &thumbs.Worker{}, clipWorker: &thumbs.ClipWorker{},
			rehashWorker: &rehash.Worker{}, hashBackfillWorker: &hashbackfill.Worker{},
			reprobeWorker: &reprobe.Worker{}, geotagWorker: &geotag.Worker{},
			faceWorker: &faces.Worker{}, smartWorker: &smartsearch.Worker{},
			transcribeWorker: &transcribe.Worker{}, summaryWorker: &summarize.Worker{},
			ocrWorker: &ocr.Worker{}, tzBackfillWorker: &tzbackfill.Worker{},
			captureClockWorker: &captureclock.Worker{}, captureOffsetWorker: &captureoffset.Worker{},
			cameraNamesWorker: &cameranames.Worker{},
		},
		func() {}, func() {},
	))
}

func TestNewServicesLeavesUnstartedComponentsNil(t *testing.T) {
	svc := newServices(&storageDeps{}, &ingestDeps{}, &backgroundWorkers{}, nil, nil)
	if svc.supervisor != nil || svc.sweeper != nil || svc.thumbWorker != nil || svc.clipWorker != nil {
		t.Error("a nil pointer became a non-nil waiter; run() would call Wait on it")
	}
}
