package db

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"
)

// DataVersion identifies one state of the database. Two equal values mean
// nothing was committed between them, so anything derived from the database
// still holds. It only compares for equality.
type DataVersion struct {
	// conn counts the watching connections: SQLite's counter means nothing
	// across two of them.
	conn    uint64
	version int64
}

// versionReadTimeout bounds one DataVersion read. Every caller queues behind
// it, so a wedged read has to give up.
const versionReadTimeout = 2 * time.Second

// versionWatch holds the one connection DataVersion reads through.
type versionWatch struct {
	mu   sync.Mutex
	pool *sql.DB
	conn *sql.Conn
	gen  uint64
}

// DataVersion reads SQLite's PRAGMA data_version on a connection that never
// writes, so it changes on every commit by any other connection: InTx,
// InTxResult, ExecInTx, and another process on the same file.
func (d *DB) DataVersion(ctx context.Context) (DataVersion, error) {
	w := &d.version
	w.mu.Lock()
	defer w.mu.Unlock()
	// A cancelled request must not interrupt the shared connection.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), versionReadTimeout)
	defer cancel()
	if w.conn == nil {
		conn, err := w.pool.Conn(ctx)
		if err != nil {
			return DataVersion{}, fmt.Errorf("open data version connection: %w", err)
		}
		w.conn = conn
		w.gen++
	}
	out := DataVersion{conn: w.gen}
	if err := w.conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&out.version); err != nil {
		_ = w.conn.Close()
		w.conn = nil
		return DataVersion{}, fmt.Errorf("read data version: %w", err)
	}
	return out, nil
}

func (w *versionWatch) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn != nil {
		_ = w.conn.Close()
		w.conn = nil
	}
	_ = w.pool.Close()
}
