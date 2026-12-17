package fk2

import (
	"sync"
	"time"
)

// Config holds the process-wide FK/2 settings (spec 4.3, 12.2, 13.8): default
// prefix, process epoch, default handler, version TTL policy and the clock used
// for seeding. Default is the package singleton; NewConfig gives an isolated
// one (tests, multi-tenant callers). Every setter is safe for concurrent use.
type Config struct {
	mu      sync.RWMutex
	prefix  string
	epoch   int64
	handler Handler
	clock   func() time.Time
	ttl     ttlPolicyHolder
}

// Default is the process-wide configuration used by the package-level
// constructors.
var Default = NewConfig()

// NewConfig returns a Config with spec defaults: empty prefix, epoch 1, the
// 21-day version TTL, the system clock and no default handler.
func NewConfig() *Config {
	c := &Config{}
	c.Reset()
	return c
}

// Reset restores the defaults.
func (c *Config) Reset() {
	c.mu.Lock()
	c.prefix, c.epoch, c.handler, c.clock = "", 1, nil, time.Now
	c.mu.Unlock()
	c.ttl.store(DefaultTTLPolicy())
}

// SetPrefix sets the default prefix. It affects only tags built afterwards
// (spec 4.3) and the implicit epoch tag at its next resolution (spec 12.2).
func (c *Config) SetPrefix(p string) { c.mu.Lock(); c.prefix = p; c.mu.Unlock() }

// Prefix returns the default prefix.
func (c *Config) Prefix() string { c.mu.RLock(); defer c.mu.RUnlock(); return c.prefix }

// SetEpoch sets the process epoch. Every key's next resolution changes.
// It MUST be identical across every runtime sharing a cache (spec 12.4).
func (c *Config) SetEpoch(e int64) { c.mu.Lock(); c.epoch = e; c.mu.Unlock() }

// Epoch returns the process epoch.
func (c *Config) Epoch() int64 { c.mu.RLock(); defer c.mu.RUnlock(); return c.epoch }

// SetDefaultHandler installs the handler used by tags without an explicit one.
func (c *Config) SetDefaultHandler(h Handler) { c.mu.Lock(); c.handler = h; c.mu.Unlock() }

// DefaultHandler returns the default handler or nil.
func (c *Config) DefaultHandler() Handler { c.mu.RLock(); defer c.mu.RUnlock(); return c.handler }

// SetClock sets the wall clock used for seeds and sidecar timestamps. Nil
// restores time.Now.
func (c *Config) SetClock(f func() time.Time) {
	if f == nil {
		f = time.Now
	}
	c.mu.Lock()
	c.clock = f
	c.mu.Unlock()
}

// Now returns the configured clock's current time.
func (c *Config) Now() time.Time { c.mu.RLock(); f := c.clock; c.mu.RUnlock(); return f() }

// SetTTLPolicy installs the whole version-key TTL policy (default plus the
// per-kind table), replacing the previous one.
func (c *Config) SetTTLPolicy(p TTLPolicy) { c.ttl.store(p) }

// TTLPolicy returns a snapshot of the TTL policy.
func (c *Config) TTLPolicy() TTLPolicy { return c.ttl.load() }

// SetVersionTTL sets the default version-key TTL (NoTTL is legal).
func (c *Config) SetVersionTTL(t TTL) {
	p := c.ttl.load()
	p.Default = t
	c.ttl.store(p)
}

// SetKindTTLs replaces the per-kind TTL table (kind = raw tag name).
func (c *Config) SetKindTTLs(kinds map[string]TTL) {
	p := c.ttl.load()
	p.Kinds = kinds
	c.ttl.store(p)
}

// VersionTTL returns the effective TTL for a kind: per-kind entry, then default.
func (c *Config) VersionTTL(kind string) TTL { return c.ttl.load().For(kind) }
