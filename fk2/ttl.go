package fk2

import (
	"sync/atomic"
	"time"
)

type ttlMode uint8

const (
	ttlKeep ttlMode = iota // zero value: unspecified
	ttlNone
	ttlFor
)

// TTL is a time-to-live argument. The zero value, KeepTTL, means "unspecified":
// on Set and SetNX that is no expiry, on Incr it leaves the TTL unchanged, and
// as a per-call override it means "use the policy". NoTTL means never expire
// (on Incr: remove any TTL). TTLSeconds / TTLDuration give a finite TTL.
type TTL struct {
	mode ttlMode
	d    time.Duration
}

// KeepTTL is the zero TTL: unspecified (see TTL).
var KeepTTL = TTL{}

// NoTTL means no expiry; on an increment it removes any existing TTL.
var NoTTL = TTL{mode: ttlNone}

// TTLSeconds returns a TTL of n seconds.
func TTLSeconds(n int64) TTL { return TTL{mode: ttlFor, d: time.Duration(n) * time.Second} }

// TTLDuration returns a TTL of d (rounded to whole milliseconds by handlers).
func TTLDuration(d time.Duration) TTL { return TTL{mode: ttlFor, d: d} }

// IsKeep reports whether the TTL is unspecified.
func (t TTL) IsKeep() bool { return t.mode == ttlKeep }

// IsNone reports whether the TTL is NoTTL.
func (t TTL) IsNone() bool { return t.mode == ttlNone }

// Duration returns the finite TTL and true, or 0 and false for Keep/None.
func (t TTL) Duration() (time.Duration, bool) { return t.d, t.mode == ttlFor }

// Seconds returns the TTL in whole seconds and true if it is finite.
func (t TTL) Seconds() (int64, bool) {
	if t.mode != ttlFor {
		return 0, false
	}
	return int64(t.d / time.Second), true
}

// DefaultVersionTTL is the default version-key TTL: 21 days (spec 13.8).
const DefaultVersionTTL = 21 * 24 * time.Hour

// TTLPolicy is an immutable snapshot of the version-key TTL policy (spec
// 13.8): a default and a per-kind table, where a kind is a raw tag name. It is
// a plain in-process map, so consulting it never touches the cache. Tables can
// be built in code (hard-coded) and installed with Config.SetTTLPolicy.
type TTLPolicy struct {
	Default TTL
	Kinds   map[string]TTL
}

// DefaultTTLPolicy is the 21-day default with no per-kind entries.
func DefaultTTLPolicy() TTLPolicy {
	return TTLPolicy{Default: TTLDuration(DefaultVersionTTL)}
}

// For returns the effective TTL for a kind: the per-kind entry, then the default.
func (p TTLPolicy) For(kind string) TTL {
	if t, ok := p.Kinds[kind]; ok {
		return t
	}
	return p.Default
}

type ttlPolicyHolder struct{ p atomic.Pointer[TTLPolicy] }

func (h *ttlPolicyHolder) load() TTLPolicy { return *h.p.Load() }

func (h *ttlPolicyHolder) store(p TTLPolicy) {
	cp := TTLPolicy{Default: p.Default, Kinds: make(map[string]TTL, len(p.Kinds))}
	for k, v := range p.Kinds {
		cp.Kinds[k] = v
	}
	h.p.Store(&cp)
}
