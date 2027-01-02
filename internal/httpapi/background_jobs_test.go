package httpapi

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/db"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	emailpkg "github.com/s3ntin3l8/branchdam/internal/email"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// holdWriter occupies the single writer connection until the returned
// function is called, so a background write stays in flight.
func holdWriter(t *testing.T, database *db.DB) (release func()) {
	t.Helper()
	held, done := make(chan struct{}), make(chan struct{})
	errc := make(chan error, 1)
	go func() {
		errc <- database.InTx(context.Background(), func(*sqlcgen.Queries) error {
			close(held)
			<-done
			return nil
		})
	}()
	<-held
	return func() {
		close(done)
		require.NoError(t, <-errc)
	}
}

// startWait runs WaitBackgroundJobs and returns a channel closed when it ends.
func startWait(srv *Server) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.WaitBackgroundJobs()
	}()
	return done
}

func requireStillWaiting(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
		t.Fatal("WaitBackgroundJobs returned while a background write was still in flight")
	case <-time.After(150 * time.Millisecond):
	}
}

func requireWaitEnds(t *testing.T, done <-chan struct{}, within time.Duration) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(testutil.Timeout(t, within)):
		t.Fatal("WaitBackgroundJobs did not return")
	}
}

func TestWaitBackgroundJobs_JoinsPasswordResetWrite(t *testing.T) {
	t.Parallel()
	srv, userEmail := passwordResetEmailTestServer(t, "log", "", &recordingNotifier{})
	release := holdWriter(t, srv.db)

	require.Equal(t, http.StatusOK, requestPasswordReset(t, srv, "", userEmail).Code)
	done := startWait(srv)
	requireStillWaiting(t, done)
	release()
	requireWaitEnds(t, done, 10*time.Second)

	pending := func() int {
		rows, err := srv.localAuth.reset.ListPending(context.Background(), 10, 0)
		require.NoError(t, err)
		return len(rows)
	}
	assert.Equal(t, 1, pending(), "the accepted request's token must be written, not cancelled")

	// A request still finishing after the drain starts no new job.
	require.Equal(t, http.StatusOK, requestPasswordReset(t, srv, "", userEmail).Code)
	srv.waitPasswordResetJobs()
	assert.Equal(t, 1, pending(), "no job may start once the drain began")
	require.NoError(t, srv.db.Close())
}

func TestWaitBackgroundJobs_AbortsStalledSMTPSend(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	stalled := make(chan net.Conn, 1)
	go func() {
		c, err := listener.Accept()
		if err != nil {
			return
		}
		// Greet, read the EHLO and never answer it: the client is then past
		// the dial, which honours ctx on its own.
		_, _ = c.Write([]byte("220 stalled\r\n"))
		_, _ = c.Read(make([]byte, 64))
		stalled <- c
	}()
	notifier := emailpkg.New(emailpkg.Config{
		Provider: "smtp", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port,
		From: "noreply@example.com", TLS: "none",
	}, slog.New(slog.DiscardHandler))
	srv, userEmail := passwordResetEmailTestServer(t, "smtp", "https://branchdam.example.com", notifier)

	require.Equal(t, http.StatusOK, requestPasswordReset(t, srv, "", userEmail).Code)
	select {
	case c := <-stalled:
		defer func() { _ = c.Close() }()
	case <-time.After(testutil.Timeout(t, 10*time.Second)):
		t.Fatal("the reset job never reached the mail server")
	}
	// Far below emailpkg.SendTimeout (30s) and the 10s shutdown join.
	requireWaitEnds(t, startWait(srv), 5*time.Second)
	require.NoError(t, srv.db.Close())
}

func TestWaitBackgroundJobs_JoinsPATTouch(t *testing.T) {
	t.Parallel()
	srv, database, patSvc, userID := newPATTestServer(t)
	ctx := context.Background()
	first, firstRow, err := patSvc.Mint(ctx, userID, "first", []string{"*"}, 0)
	require.NoError(t, err)
	second, secondRow, err := patSvc.Mint(ctx, userID, "second", []string{"*"}, 0)
	require.NoError(t, err)

	handler := srv.Handler()
	get := func(token string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/users/me/pats", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr.Code
	}

	release := holdWriter(t, database)
	require.Equal(t, http.StatusOK, get(first))
	done := startWait(srv)
	requireStillWaiting(t, done)
	release()
	requireWaitEnds(t, done, 10*time.Second)

	// The second token was never throttled, so only the drain stops its touch.
	require.Equal(t, http.StatusOK, get(second))
	patSvc.Wait()
	rows, err := database.Reader.ListUserPATs(ctx, sqlcgen.ListUserPATsParams{UserID: userID, Limit: 10})
	require.NoError(t, err)
	used := map[int64]bool{}
	for _, r := range rows {
		used[r.ID] = r.LastUsedAt.Valid
	}
	assert.Equal(t, map[int64]bool{firstRow.ID: true, secondRow.ID: false}, used)
	require.NoError(t, database.Close())
}
