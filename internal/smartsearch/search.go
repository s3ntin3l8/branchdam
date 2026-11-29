package smartsearch

import (
	"container/list"
	"context"
	"strings"
	"sync"
)

// textCacheSize bounds the query-vector cache: paging through one search
// re-encodes nothing.
const textCacheSize = 256

// Searcher turns a text query into a vector (through the service, outside
// any transaction) and scores it against the index. Safe for concurrent use.
type Searcher struct {
	idx     *Index
	cfg     func() Config
	encoder func(Config) Encoder

	mu    sync.Mutex
	order *list.List // front = most recent; values are cacheKey
	cache map[cacheKey]*list.Element
}

type cacheKey struct{ model, text string }

type cacheEntry struct {
	key cacheKey
	vec []float32
}

// NewSearcher returns a searcher over idx. encoder may be nil (production
// CLIP client).
func NewSearcher(idx *Index, cfg func() Config, encoder func(Config) Encoder) *Searcher {
	if encoder == nil {
		encoder = NewEncoder
	}
	return &Searcher{idx: idx, cfg: cfg, encoder: encoder, order: list.New(), cache: map[cacheKey]*list.Element{}}
}

// Config is the current configuration.
func (s *Searcher) Config() Config { return s.cfg() }

// Index is the index the searcher scores against.
func (s *Searcher) Index() *Index { return s.idx }

// Ping reports whether the service for the current config answers.
func (s *Searcher) Ping(ctx context.Context) error { return s.encoder(s.cfg()).Ping(ctx) }

// EncodeText returns the query vector for text under cfg's model, cached
// by (model, text). Errors wrap ErrUnavailable when the service is down.
func (s *Searcher) EncodeText(ctx context.Context, cfg Config, text string) ([]float32, error) {
	key := cacheKey{model: cfg.Model, text: strings.TrimSpace(text)}
	s.mu.Lock()
	if el, ok := s.cache[key]; ok {
		s.order.MoveToFront(el)
		vec := el.Value.(cacheEntry).vec
		s.mu.Unlock()
		return vec, nil
	}
	s.mu.Unlock()
	vec, err := s.encoder(cfg).EncodeText(ctx, key.text)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.cache[key]; !ok {
		s.cache[key] = s.order.PushFront(cacheEntry{key: key, vec: vec})
		for s.order.Len() > textCacheSize {
			last := s.order.Back()
			s.order.Remove(last)
			delete(s.cache, last.Value.(cacheEntry).key)
		}
	}
	return vec, nil
}
