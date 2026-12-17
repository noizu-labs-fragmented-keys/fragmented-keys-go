package main

import (
	"context"
	"sync"

	"github.com/noizu-labs-fragmented-keys/fragmented-keys-go/fk2"
)

// store decorates an fk2.Handler with call counting and fault injection, the
// two things the TCK needs that a production handler must not carry.
type store struct {
	name  string
	inner fk2.Handler
	insp  fk2.Inspector

	mu    sync.Mutex
	down  bool
	stats map[string]int
}

func newStore(name string, h fk2.Handler) *store {
	insp, _ := h.(fk2.Inspector)
	return &store{name: name, inner: h, insp: insp, stats: map[string]int{}}
}

func (s *store) enter(op string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stats[op]++
	if s.down {
		return &fk2.Error{Code: fk2.CodeBackendUnavailable, Message: "handler " + s.name + " is down"}
	}
	return nil
}

func (s *store) GroupName() string { return s.name }

func (s *store) Get(ctx context.Context, k string) (string, bool, error) {
	if err := s.enter("get"); err != nil {
		return "", false, err
	}
	return s.inner.Get(ctx, k)
}

func (s *store) Set(ctx context.Context, k, v string, t fk2.TTL) error {
	if err := s.enter("set"); err != nil {
		return err
	}
	return s.inner.Set(ctx, k, v, t)
}

func (s *store) GetMulti(ctx context.Context, keys []string) (map[string]string, error) {
	if err := s.enter("get_multi"); err != nil {
		return nil, err
	}
	return s.inner.GetMulti(ctx, keys)
}

func (s *store) SetNX(ctx context.Context, k, v string, t fk2.TTL) (bool, error) {
	if err := s.enter("set_nx"); err != nil {
		return false, err
	}
	return s.inner.SetNX(ctx, k, v, t)
}

func (s *store) Incr(ctx context.Context, k string, t fk2.TTL) (int64, error) {
	if err := s.enter("incr"); err != nil {
		return 0, err
	}
	return s.inner.Incr(ctx, k, t)
}

func (s *store) SetMulti(ctx context.Context, es []fk2.Entry) error {
	if err := s.enter("set_multi"); err != nil {
		return err
	}
	return s.inner.SetMulti(ctx, es)
}

// RawGet/RawSet/RawTTL bypass faults and statistics. They implement
// fk2.Inspector so Tag.Seed can plant values.
func (s *store) RawGet(ctx context.Context, k string) (string, bool, error) {
	return s.insp.RawGet(ctx, k)
}

func (s *store) RawSet(ctx context.Context, k, v string) error { return s.insp.RawSet(ctx, k, v) }

func (s *store) RawTTL(ctx context.Context, k string) (ms int64, ok bool, err error) {
	d, ok, err := s.insp.RawTTL(ctx, k)
	return d.Milliseconds(), ok, err
}

// handlerRef resolves a handler by name at call time, so a store.use after a
// tag was built is honoured.
type handlerRef struct {
	srv  *server
	name string
}

func (r handlerRef) target() (*store, error) { return r.srv.storeByName(r.name) }

func (r handlerRef) GroupName() string { return r.name }

func (r handlerRef) Get(ctx context.Context, k string) (string, bool, error) {
	s, err := r.target()
	if err != nil {
		return "", false, err
	}
	return s.Get(ctx, k)
}

func (r handlerRef) Set(ctx context.Context, k, v string, t fk2.TTL) error {
	s, err := r.target()
	if err != nil {
		return err
	}
	return s.Set(ctx, k, v, t)
}

func (r handlerRef) GetMulti(ctx context.Context, keys []string) (map[string]string, error) {
	s, err := r.target()
	if err != nil {
		return nil, err
	}
	return s.GetMulti(ctx, keys)
}

func (r handlerRef) SetNX(ctx context.Context, k, v string, t fk2.TTL) (bool, error) {
	s, err := r.target()
	if err != nil {
		return false, err
	}
	return s.SetNX(ctx, k, v, t)
}

func (r handlerRef) Incr(ctx context.Context, k string, t fk2.TTL) (int64, error) {
	s, err := r.target()
	if err != nil {
		return 0, err
	}
	return s.Incr(ctx, k, t)
}

func (r handlerRef) SetMulti(ctx context.Context, es []fk2.Entry) error {
	s, err := r.target()
	if err != nil {
		return err
	}
	return s.SetMulti(ctx, es)
}

func (r handlerRef) RawSet(ctx context.Context, k, v string) error {
	s, err := r.target()
	if err != nil {
		return err
	}
	return s.RawSet(ctx, k, v)
}
