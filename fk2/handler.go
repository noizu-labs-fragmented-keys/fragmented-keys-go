package fk2

import (
	"context"
	"sync"
	"time"
)

// Handler is the FK/2 storage contract (spec 13.1). Keys and values are
// strings; every operation must be atomic on its own.
//
// It is a new interface, not an extension of fragkeys.CacheHandler: adding
// methods to that interface would break every external implementer, and FK/1
// handlers cannot offer the atomic SetNX/Incr that FK/2 requires.
type Handler interface {
	// GroupName identifies the handler group; tags whose handlers share a
	// group name are resolved with one GetMulti.
	GroupName() string
	// Get returns the value and whether it exists.
	Get(ctx context.Context, key string) (string, bool, error)
	// Set writes unconditionally and replaces any TTL (Keep/NoTTL: no expiry).
	Set(ctx context.Context, key, value string, ttl TTL) error
	// GetMulti returns the keys that exist, in one round trip.
	GetMulti(ctx context.Context, keys []string) (map[string]string, error)
	// SetNX writes only if the key is absent and reports whether it wrote.
	SetNX(ctx context.Context, key, value string, ttl TTL) (bool, error)
	// Incr atomically adds 1 to the canonical int64 at key (absent = 0) and
	// returns the result. A value that is not a canonical int64, or an
	// increment past int64 max, fails with ErrNotInteger. ttl: Keep leaves the
	// TTL, a finite TTL replaces it atomically, NoTTL removes it.
	Incr(ctx context.Context, key string, ttl TTL) (int64, error)
	// SetMulti writes several entries in one round trip (Metadata level).
	SetMulti(ctx context.Context, entries []Entry) error
}

// Entry is one SetMulti write.
type Entry struct {
	Key   string
	Value string
	TTL   TTL
}

// Inspector is implemented by the built-in handlers for tests and the
// conformance shim: it reads and writes values without going through any fault
// or statistics layer.
type Inspector interface {
	RawGet(ctx context.Context, key string) (string, bool, error)
	// RawSet plants a value with no TTL.
	RawSet(ctx context.Context, key, value string) error
	// RawTTL returns the remaining TTL, false if the key is absent or has none.
	RawTTL(ctx context.Context, key string) (time.Duration, bool, error)
}

// MemoryHandler is an in-process Handler. It honours TTLs against an
// injectable clock and is safe for concurrent use.
type MemoryHandler struct {
	name  string
	clock func() time.Time

	mu      sync.Mutex
	entries map[string]memEntry
}

type memEntry struct {
	value string
	exp   int64 // Unix ms; 0 = none
}

// MemoryOption configures a MemoryHandler.
type MemoryOption func(*MemoryHandler)

// WithClock injects the clock used for TTL expiry (default time.Now).
func WithClock(c func() time.Time) MemoryOption {
	return func(h *MemoryHandler) { h.clock = c }
}

// NewMemoryHandler returns an empty memory handler with the given group name.
func NewMemoryHandler(name string, opts ...MemoryOption) *MemoryHandler {
	if name == "" {
		name = "default"
	}
	h := &MemoryHandler{name: name, clock: time.Now, entries: map[string]memEntry{}}
	for _, o := range opts {
		o(h)
	}
	return h
}

// GroupName implements Handler.
func (h *MemoryHandler) GroupName() string { return h.name }

func (h *MemoryHandler) nowMS() int64 { return h.clock().UnixMilli() }

// live returns the entry if present and unexpired. Callers hold h.mu.
func (h *MemoryHandler) live(key string) (memEntry, bool) {
	e, ok := h.entries[key]
	if ok && e.exp != 0 && h.nowMS() >= e.exp {
		delete(h.entries, key)
		return memEntry{}, false
	}
	return e, ok
}

func (h *MemoryHandler) expiry(t TTL) int64 {
	if d, ok := t.Duration(); ok {
		ms := d.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		return h.nowMS() + ms
	}
	return 0
}

// Get implements Handler.
func (h *MemoryHandler) Get(_ context.Context, key string) (string, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.live(key)
	return e.value, ok, nil
}

// Set implements Handler.
func (h *MemoryHandler) Set(_ context.Context, key, value string, ttl TTL) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.entries[key] = memEntry{value, h.expiry(ttl)}
	return nil
}

// GetMulti implements Handler.
func (h *MemoryHandler) GetMulti(_ context.Context, keys []string) (map[string]string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if e, ok := h.live(k); ok {
			out[k] = e.value
		}
	}
	return out, nil
}

// SetNX implements Handler.
func (h *MemoryHandler) SetNX(_ context.Context, key, value string, ttl TTL) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.live(key); ok {
		return false, nil
	}
	h.entries[key] = memEntry{value, h.expiry(ttl)}
	return true, nil
}

// Incr implements Handler.
func (h *MemoryHandler) Incr(_ context.Context, key string, ttl TTL) (int64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.live(key)
	var cur int64
	if ok {
		v, valid := parseVersion(e.value)
		if !valid || v == 1<<63-1 {
			return 0, newErr(CodeNotInteger, "value at %q is not an incrementable int64", key)
		}
		cur = v
	}
	cur++
	e.value = FormatVersion(cur)
	switch {
	case ttl.IsNone():
		e.exp = 0
	case !ttl.IsKeep():
		e.exp = h.expiry(ttl)
	}
	h.entries[key] = e
	return cur, nil
}

// SetMulti implements Handler.
func (h *MemoryHandler) SetMulti(_ context.Context, entries []Entry) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, en := range entries {
		h.entries[en.Key] = memEntry{en.Value, h.expiry(en.TTL)}
	}
	return nil
}

// RawGet implements Inspector.
func (h *MemoryHandler) RawGet(ctx context.Context, key string) (string, bool, error) {
	return h.Get(ctx, key)
}

// RawSet implements Inspector.
func (h *MemoryHandler) RawSet(ctx context.Context, key, value string) error {
	return h.Set(ctx, key, value, KeepTTL)
}

// RawTTL implements Inspector.
func (h *MemoryHandler) RawTTL(_ context.Context, key string) (time.Duration, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.live(key)
	if !ok || e.exp == 0 {
		return 0, false, nil
	}
	return time.Duration(e.exp-h.nowMS()) * time.Millisecond, true, nil
}

// Reset drops every entry. Intended for test teardown.
func (h *MemoryHandler) Reset() {
	h.mu.Lock()
	h.entries = map[string]memEntry{}
	h.mu.Unlock()
}

var (
	_ Handler   = (*MemoryHandler)(nil)
	_ Inspector = (*MemoryHandler)(nil)
)
