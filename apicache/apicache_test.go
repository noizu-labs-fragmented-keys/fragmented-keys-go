package apicache

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/noizu-labs-fragmented-keys/fragmented-keys-go/fragkeys"
	apicore "github.com/noizu-labs/api-core/go"
)

func TestGetOrSetMissThenHit(t *testing.T) {
	ctx := context.Background()
	h := fragkeys.NewMemoryHandler("redis")
	fragkeys.Config.SetDefaultCacheHandler(h)
	t.Cleanup(fragkeys.Config.Reset)
	user := fragkeys.NewStandardTag("User", "42", fragkeys.WithVersion(1748000000000))
	k := fragkeys.NewKey("Profile", user, fragkeys.NewConstantTag("Env", "prod"))
	t0 := time.Date(2026, 12, 17, 11, 59, 0, 0, time.UTC)
	calls := 0
	load := func(context.Context) (string, error) { calls++; return `{"name":"Ada"}`, nil }

	v, miss, err := GetOrSet(ctx, h, k, Options{TTL: 10 * time.Minute, Now: func() time.Time { return t0 }}, load)
	if err != nil || v != `{"name":"Ada"}` || calls != 1 {
		t.Fatalf("miss: v=%q calls=%d err=%v", v, calls, err)
	}
	if miss.Status != "miss" || miss.Layer != "redis" || miss.StoredAt != "2026-12-17T11:59:00Z" ||
		*miss.ExpiresAt != "2026-12-17T12:09:00Z" || *miss.TTLS != 600 || miss.OriginRequestID != UnknownOrigin {
		t.Fatalf("miss entry %+v", miss)
	}
	if !reflect.DeepEqual(miss.Invalidation, []string{"ttl", "vtag"}) {
		t.Fatalf("invalidation %v", miss.Invalidation)
	}
	if !reflect.DeepEqual(miss.Vtags, []string{"User:42@v1748000000000.0", "Env:prod@v1.0"}) {
		t.Fatalf("vtags %v", miss.Vtags)
	}

	_, hit, err := GetOrSet(ctx, h, k, Options{TTL: 10 * time.Minute, Now: func() time.Time { return t0.Add(time.Minute) }}, load)
	if err != nil || calls != 1 || hit.Status != "hit" || hit.StoredAt != miss.StoredAt || *hit.ExpiresAt != *miss.ExpiresAt {
		t.Fatalf("hit entry %+v calls=%d err=%v", hit, calls, err)
	}

	agg, err := apicore.AggregateCache([]apicore.CacheEntry{miss, hit}, apicore.CacheOptions{Now: t0.Add(time.Minute), Vtags: true})
	if err != nil || agg.Status != "partial" || agg.AgeS != 60 {
		t.Fatalf("aggregate %+v err=%v", agg, err)
	}

	if err := user.Increment(ctx); err != nil {
		t.Fatal(err)
	}
	_, again, _ := GetOrSet(ctx, h, k, Options{TTL: 10 * time.Minute, Now: func() time.Time { return t0 }}, load)
	if again.Status != "miss" || calls != 2 || again.Vtags[0] != "User:42@v1748000000000.1" {
		t.Fatalf("after Increment %+v calls=%d", again, calls)
	}
}

func TestHitWithoutSidecar(t *testing.T) {
	ctx := context.Background()
	h := fragkeys.NewMemoryHandler("memory")
	fragkeys.Config.SetDefaultCacheHandler(h)
	t.Cleanup(fragkeys.Config.Reset)
	k := fragkeys.NewKey("X", fragkeys.NewStandardTag("Doc", "1", fragkeys.WithVersion(3)))
	key, _ := k.String(ctx)
	_ = h.Set(ctx, key, "v", 0) // written by another service, no sidecar
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	_, e, err := GetOrSet(ctx, h, k, Options{Now: func() time.Time { return now }}, nil)
	if err != nil || e.Status != "hit" || e.OriginRequestID != UnknownOrigin || e.StoredAt != "2026-12-17T12:00:00Z" || e.ExpiresAt != nil {
		t.Fatalf("entry %+v err=%v", e, err)
	}
}
