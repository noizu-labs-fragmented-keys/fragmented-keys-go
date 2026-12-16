// Package apicache connects Fragmented Keys to api-core's response cache
// metadata (SPEC section 13). It reads and writes values through a
// fragkeys.CacheHandler and describes each lookup as an apicore.CacheEntry,
// ready for apicore.AggregateCache, ItemCache and the Surrogate-Key header.
//
// The value itself is stored unchanged, so django-redis byte compatibility is
// kept. The metadata api-core needs (stored_at, origin_request_id, ttl) lives
// in a sidecar key "<compositeKey>:meta" written by the same Set and read in
// the same GetMulti round trip.
package apicache

import (
	"context"
	"encoding/json"
	"time"

	"github.com/noizu-labs-fragmented-keys/fragmented-keys-go/fragkeys"
	apicore "github.com/noizu-labs/api-core/go"
)

// MetaSuffix is appended to the composite key to form the sidecar key.
const MetaSuffix = ":meta"

// UnknownOrigin is reported as origin_request_id for a hit whose value has
// no sidecar, e.g. one written by another service.
const UnknownOrigin = "unknown"

// Meta is the sidecar stored next to each value.
type Meta struct {
	StoredAt        string `json:"stored_at"`
	OriginRequestID string `json:"origin_request_id"`
	TTLS            *int   `json:"ttl_s,omitempty"`
}

// Options tunes GetOrSet.
type Options struct {
	// TTL for the value and its sidecar. Zero uses the backend default and
	// reports ttl_s/expires_at as null.
	TTL time.Duration
	// Now overrides the clock (tests).
	Now func() time.Time
	// NoSidecar skips writing the sidecar on a miss.
	NoSidecar bool
}

// GetOrSet looks up k through h. On a hit it returns the stored value; on a
// miss it calls compute, stores the result (and its sidecar) and returns it.
// The entry describes what happened. The request ID comes from the api-core
// identity in ctx (apicore.RequestIDMiddleware).
func GetOrSet(ctx context.Context, h fragkeys.CacheHandler, k *fragkeys.Key, opts Options,
	compute func(context.Context) (string, error)) (string, apicore.CacheEntry, error) {
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	key, err := k.String(ctx)
	if err != nil {
		return "", apicore.CacheEntry{}, err
	}
	vtags, err := k.Vtags(ctx)
	if err != nil {
		return "", apicore.CacheEntry{}, err
	}
	got, err := h.GetMulti(ctx, []string{key, key + MetaSuffix})
	if err != nil {
		return "", apicore.CacheEntry{}, err
	}
	base := apicore.CacheEntry{Layer: h.GroupName(), Vtags: vtags, Invalidation: invalidation(k, opts.TTL)}

	if val, ok := got[key]; ok {
		e := base
		e.Status = "hit"
		var m Meta
		if raw, ok := got[key+MetaSuffix]; ok && json.Unmarshal([]byte(raw), &m) == nil && m.StoredAt != "" {
			e.StoredAt, e.OriginRequestID, e.TTLS = m.StoredAt, m.OriginRequestID, m.TTLS
			e.ExpiresAt = expiresAt(m.StoredAt, m.TTLS)
		} else {
			// No sidecar: the age is unknown. Report it as fresh rather than
			// invent one; origin is unknown.
			e.StoredAt, e.OriginRequestID = rfc3339(now()), UnknownOrigin
		}
		return val, e, nil
	}

	val, err := compute(ctx)
	if err != nil {
		return "", apicore.CacheEntry{}, err
	}
	if err := h.Set(ctx, key, val, opts.TTL); err != nil {
		return "", apicore.CacheEntry{}, err
	}
	e := base
	e.Status = "miss"
	e.StoredAt = rfc3339(now())
	e.OriginRequestID = requestID(ctx)
	if opts.TTL > 0 {
		s := int(opts.TTL / time.Second)
		e.TTLS = &s
		e.ExpiresAt = expiresAt(e.StoredAt, e.TTLS)
	}
	if !opts.NoSidecar {
		b, _ := json.Marshal(Meta{StoredAt: e.StoredAt, OriginRequestID: e.OriginRequestID, TTLS: e.TTLS})
		if err := h.Set(ctx, key+MetaSuffix, string(b), opts.TTL); err != nil {
			return "", apicore.CacheEntry{}, err
		}
	}
	return val, e, nil
}

// Bypass describes a lookup skipped because of Cache-Control: no-cache
// (apicore.CacheDiagnostics(r).Bypass): status "bypass", stored now.
func Bypass(ctx context.Context, h fragkeys.CacheHandler, k *fragkeys.Key, now time.Time) (apicore.CacheEntry, error) {
	vtags, err := k.Vtags(ctx)
	if err != nil {
		return apicore.CacheEntry{}, err
	}
	return apicore.CacheEntry{Status: "bypass", Layer: h.GroupName(), StoredAt: rfc3339(now),
		Invalidation: invalidation(k, 0), OriginRequestID: requestID(ctx), Vtags: vtags}, nil
}

func invalidation(k *fragkeys.Key, ttl time.Duration) []string {
	var out []string
	if ttl > 0 {
		out = append(out, "ttl")
	}
	for _, t := range k.Tags() {
		if _, constant := t.(*fragkeys.ConstantTag); !constant {
			out = append(out, "vtag")
			break
		}
	}
	return out
}

func requestID(ctx context.Context) string {
	if id, ok := apicore.FromContext(ctx); ok && id.ID != "" {
		return id.ID
	}
	return UnknownOrigin
}

func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func expiresAt(storedAt string, ttlS *int) *string {
	if ttlS == nil {
		return nil
	}
	t, err := time.Parse(time.RFC3339, storedAt)
	if err != nil {
		return nil
	}
	s := rfc3339(t.Add(time.Duration(*ttlS) * time.Second))
	return &s
}
