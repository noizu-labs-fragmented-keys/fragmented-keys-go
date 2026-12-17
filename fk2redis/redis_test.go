package fk2redis_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/noizu-labs-fragmented-keys/fragmented-keys-go/fk2"
	"github.com/noizu-labs-fragmented-keys/fragmented-keys-go/fk2redis"
)

// These tests need a real server: set FK_REDIS_ADDR (for example
// 127.0.0.1:6401). They FLUSH the database FK_REDIS_DB (default 14).
func handler(t *testing.T) *fk2redis.Handler {
	t.Helper()
	addr := os.Getenv("FK_REDIS_ADDR")
	if addr == "" {
		t.Skip("FK_REDIS_ADDR not set")
	}
	c := redis.NewClient(&redis.Options{Addr: addr, DB: 14})
	t.Cleanup(func() { c.Close() })
	if err := c.FlushDB(context.Background()).Err(); err != nil {
		t.Skipf("redis unavailable: %v", err)
	}
	return fk2redis.New(c, "redis-test")
}

func TestHandlerContract(t *testing.T) {
	ctx := context.Background()
	h := handler(t)
	if ok, _ := h.SetNX(ctx, "k", "v", fk2.KeepTTL); !ok {
		t.Fatal("first SetNX must write")
	}
	if ok, _ := h.SetNX(ctx, "k", "other", fk2.KeepTTL); ok {
		t.Fatal("second SetNX must not write")
	}
	got, _ := h.GetMulti(ctx, []string{"k", "nope"})
	if len(got) != 1 || got["k"] != "v" {
		t.Fatalf("get_multi %v", got)
	}
	// incr: missing = 1; TTL argument semantics.
	if v, err := h.Incr(ctx, "c", fk2.TTLSeconds(100)); err != nil || v != 1 {
		t.Fatalf("%d %v", v, err)
	}
	if d, ok, _ := h.RawTTL(ctx, "c"); !ok || d > 100*time.Second || d < 99*time.Second {
		t.Fatalf("ttl %v", d)
	}
	_, _ = h.Incr(ctx, "c", fk2.KeepTTL)
	if _, ok, _ := h.RawTTL(ctx, "c"); !ok {
		t.Fatal("KeepTTL must leave the TTL")
	}
	_, _ = h.Incr(ctx, "c", fk2.NoTTL)
	if _, ok, _ := h.RawTTL(ctx, "c"); ok {
		t.Fatal("NoTTL must remove the TTL")
	}
}

func TestIncrFailureLeavesTTLAlone(t *testing.T) {
	ctx := context.Background()
	h := handler(t)
	for _, bad := range []string{"abc", "007", "1.5", "9223372036854775807"} {
		_ = h.Set(ctx, "b", bad, fk2.TTLSeconds(500))
		if _, err := h.Incr(ctx, "b", fk2.TTLSeconds(5)); !errors.Is(err, fk2.ErrNotInteger) {
			t.Fatalf("Incr on %q: %v", bad, err)
		}
		if d, ok, _ := h.RawTTL(ctx, "b"); !ok || d < 400*time.Second {
			t.Fatalf("failed incr changed the TTL (%q): %v", bad, d)
		}
		if v, _, _ := h.Get(ctx, "b"); v != bad {
			t.Fatalf("failed incr changed the value: %q", v)
		}
	}
}

func TestAtomicIncrementAcrossWorkers(t *testing.T) {
	ctx := context.Background()
	h := handler(t)
	tag, _ := fk2.NewStandardTag("user", "1", fk2.WithHandler(h), fk2.WithConfig(fk2.NewConfig()))
	done := make(chan struct{})
	for w := 0; w < 8; w++ {
		go func() {
			for i := 0; i < 50; i++ {
				if _, err := tag.Increment(ctx); err != nil {
					t.Error(err)
				}
			}
			done <- struct{}{}
		}()
	}
	for w := 0; w < 8; w++ {
		<-done
	}
	raw, _, _ := h.Get(ctx, tag.VersionKey())
	v, _ := fk2.ParseVersion(raw)
	first, _ := tag.Version(ctx)
	if first != v {
		t.Fatal("version read mismatch")
	}
	seed := fk2.SeedAt(time.Now())
	if v < seed-60000*10 || v > seed+60000*10+400 { // seeded within a minute of now, plus 400 bumps
		t.Fatalf("version %d implausible vs seed %d", v, seed)
	}
}
