package httpapi

import (
	"context"
	"sync"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/clock"
)

// upstreamCacheTTL is how long the status routes reuse an upstream's answer.
// The SPA refetches them on every SSE nudge; without the cache each open tab
// would call the ML, OCR, transcription and LLM services several times a
// second during background work, and every status request would block for
// the probe timeout while a host is down.
const upstreamCacheTTL = 30 * time.Second

// upstreamCaches holds one cache per upstream call the status routes make.
type upstreamCaches struct {
	smartSearch ttlCache[bool]
	faces       ttlCache[bool]
	ocr         ttlCache[bool]
	transcribe  ttlCache[bool]
	llmPing     ttlCache[bool]
	llmModels   ttlCache[llmModelList]
}

// ttlCache remembers the last answer of one upstream call, keyed by the
// config it was made with (URL, plus model or secret where it matters), so
// a settings change is checked at once. Safe for concurrent use.
type ttlCache[V any] struct {
	mu    sync.Mutex
	key   string
	at    time.Time
	value V
	// now is a test seam; nil means clock.Real.
	now func() time.Time
}

func (c *ttlCache[V]) clockNow() time.Time {
	if c.now != nil {
		return c.now()
	}
	return clock.Real()
}

// get returns the cached value for key, or calls fetch and caches its
// result. The lock is not held across fetch. A fetch whose request context
// was cancelled says nothing about the upstream and is not cached.
func (c *ttlCache[V]) get(ctx context.Context, key string, fetch func(context.Context) V) V {
	c.mu.Lock()
	if c.key == key && !c.at.IsZero() && c.clockNow().Sub(c.at) < upstreamCacheTTL {
		v := c.value
		c.mu.Unlock()
		return v
	}
	c.mu.Unlock()
	v := fetch(ctx)
	if ctx.Err() == nil {
		c.store(key, v)
	}
	return v
}

func (c *ttlCache[V]) store(key string, v V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.key, c.at, c.value = key, c.clockNow(), v
}
