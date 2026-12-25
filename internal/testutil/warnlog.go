package testutil

import (
	"context"
	"log/slog"
	"strings"
	"sync"
)

// WarnLog is a slog.Handler that keeps the Warn records logged through it.
type WarnLog struct {
	mu      sync.Mutex
	records []slog.Record
}

func (w *WarnLog) Enabled(_ context.Context, level slog.Level) bool { return level == slog.LevelWarn }

func (w *WarnLog) Handle(_ context.Context, r slog.Record) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.records = append(w.records, r.Clone())
	return nil
}

func (w *WarnLog) WithAttrs([]slog.Attr) slog.Handler { return w }

func (w *WarnLog) WithGroup(string) slog.Handler { return w }

// Nodes returns the "node" attribute of each Warn whose message contains
// message, in the order logged.
func (w *WarnLog) Nodes(message string) []int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	var nodes []int64
	for _, r := range w.records {
		if !strings.Contains(r.Message, message) {
			continue
		}
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "node" {
				nodes = append(nodes, a.Value.Int64())
			}
			return true
		})
	}
	return nodes
}
