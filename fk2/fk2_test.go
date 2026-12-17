package fk2_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/noizu-labs-fragmented-keys/fragmented-keys-go/fk2"
)

var ctx = context.Background()

// env is an isolated config with a controllable clock and a memory handler.
type env struct {
	cfg *fk2.Config
	h   *fk2.MemoryHandler
	now time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{cfg: fk2.NewConfig(), now: time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return e.now }
	e.h = fk2.NewMemoryHandler("default", fk2.WithClock(clock))
	e.cfg.SetClock(clock)
	e.cfg.SetDefaultHandler(e.h)
	return e
}

func (e *env) std(t *testing.T, name, inst string, opts ...fk2.TagOption) *fk2.Tag {
	t.Helper()
	tag, err := fk2.NewStandardTag(name, inst, append([]fk2.TagOption{fk2.WithConfig(e.cfg)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return tag
}

func (e *env) konst(t *testing.T, name, inst string, opts ...fk2.TagOption) *fk2.Tag {
	t.Helper()
	tag, err := fk2.NewConstantTag(name, inst, append([]fk2.TagOption{fk2.WithConfig(e.cfg)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return tag
}

const seed1217 = 302400000000 // (1797465600000 - 1767225600000) * 10

func TestSeedAndVersionRendering(t *testing.T) {
	if got := fk2.Seed(1797465600000); got != seed1217 {
		t.Fatalf("seed = %d", got)
	}
	if fk2.Seed(fk2.FKEpochMS-1) != -10 {
		t.Fatal("pre-epoch seed must be negative")
	}
	for _, bad := range []string{"", "007", "+5", "-0", "1.0", "1e3", "9223372036854775808", "-9223372036854775809", " 1"} {
		if _, err := fk2.ParseVersion(bad); !errors.Is(err, fk2.ErrInvalidInput) {
			t.Errorf("ParseVersion(%q) = %v", bad, err)
		}
	}
	for _, ok := range []string{"0", "1", "-1", "9223372036854775807", "-9223372036854775808"} {
		v, err := fk2.ParseVersion(ok)
		if err != nil || fk2.FormatVersion(v) != ok {
			t.Errorf("ParseVersion(%q) = %d, %v", ok, v, err)
		}
	}
}

func TestEncode(t *testing.T) {
	cases := map[string]string{"plain": "plain", "a_b": "a%5Fb", "c:d": "c%3Ad", "%5F": "%255F", "é_": "é%5F"}
	for in, want := range cases {
		if got := fk2.Encode(in); got != want {
			t.Errorf("Encode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSpecAppendixCDigests(t *testing.T) {
	e := newEnv(t)
	k := e.cfg.NewKey("profile", e.konst(t, "env", "prod"), e.std(t, "user", "42"))
	r, err := k.Resolve(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := "fk2:profile_:tenv_prod_:v1:tepoch_global_:v1:tuser_42_:v302400000000"; r.Composite != want {
		t.Fatalf("composite = %q", r.Composite)
	}
	if r.Digest != "25538f7461ea5b51602de97ce5d219ca" {
		t.Fatalf("digest = %s", r.Digest)
	}
	bare, _ := e.cfg.NewKey("bare").Digest(ctx)
	if bare != "560fbf7e3a936953720ed82f01edcac1" {
		t.Fatalf("bare digest = %s", bare)
	}
	wantV := []string{"env:prod@v1", "epoch:global@v1", "user:42@v302400000000"}
	if got := strings.Join(r.Vtags(), ","); got != strings.Join(wantV, ",") {
		t.Fatalf("vtags = %v", r.Vtags())
	}
}

func TestOrderAndDedupe(t *testing.T) {
	e := newEnv(t)
	a, b := e.konst(t, "a", "1"), e.konst(t, "b", "1")
	d1, _ := e.cfg.NewKey("k", a, b, a).Digest(ctx)
	d2, _ := e.cfg.NewKey("k", b, a).Digest(ctx)
	if d1 != d2 {
		t.Fatal("order or duplicates changed the digest")
	}
	_, err := e.cfg.NewKey("k", a, e.konst(t, "a", "1", fk2.WithVersion(2))).Digest(ctx)
	if !errors.Is(err, fk2.ErrConflict) {
		t.Fatalf("want conflict, got %v", err)
	}
	_, err = e.cfg.NewKey("k", a, e.std(t, "a", "1")).Digest(ctx)
	if !errors.Is(err, fk2.ErrConflict) {
		t.Fatalf("kind mismatch: want conflict, got %v", err)
	}
	if _, err := e.cfg.NewKey("").Digest(ctx); !errors.Is(err, fk2.ErrInvalidInput) {
		t.Fatalf("empty key name: %v", err)
	}
}

func TestEpochIsReadAtResolution(t *testing.T) {
	e := newEnv(t)
	k := e.cfg.NewKey("k")
	r1, _ := k.Raw(ctx)
	e.cfg.SetEpoch(2)
	e.cfg.SetPrefix("P")
	r2, _ := k.Raw(ctx)
	if r1 != "fk2:k_:tepoch_global_:v1" || r2 != "fk2:k_:tepoch_global_P:v2" {
		t.Fatalf("%q / %q", r1, r2)
	}
	// An explicit epoch tag replaces the implicit one and keeps its version.
	pinned := e.konst(t, "epoch", "global", fk2.WithVersion(7), fk2.WithPrefix(""))
	if r, _ := e.cfg.NewKey("k", pinned).Raw(ctx); r != "fk2:k_:tepoch_global_:v7" {
		t.Fatalf("pinned epoch: %q", r)
	}
}

func TestPrefixFixedAtConstruction(t *testing.T) {
	e := newEnv(t)
	e.cfg.SetPrefix("A")
	tag := e.konst(t, "t", "i")
	e.cfg.SetPrefix("B")
	if tag.Prefix() != "A" || tag.Rendered() != "t_i_A" {
		t.Fatalf("prefix renamed: %s", tag.Rendered())
	}
}

func TestVersionSeedIncrementReset(t *testing.T) {
	e := newEnv(t)
	u := e.std(t, "user", "42")
	if v, err := u.Version(ctx); err != nil || v != seed1217 {
		t.Fatalf("version %d %v", v, err)
	}
	if v, _ := u.Increment(ctx); v != seed1217+1 {
		t.Fatalf("increment %d", v)
	}
	if v, _ := u.Reset(ctx); v != seed1217+2 { // seed(now) <= current: bump instead of lowering
		t.Fatalf("reset must never lower: %d", v)
	}
	e.now = e.now.Add(time.Hour)
	v, _ := u.Reset(ctx)
	if v != fk2.SeedAt(e.now) {
		t.Fatalf("reset to fresh seed: %d", v)
	}
	// Unseeded increment seeds first, never yields 1.
	w := e.std(t, "w", "1")
	if v, _ := w.Increment(ctx); v != fk2.SeedAt(e.now)+1 {
		t.Fatalf("unseeded increment: %d", v)
	}
}

func TestConstantTagNeverTouchesStorage(t *testing.T) {
	e := newEnv(t)
	c := e.konst(t, "env", "prod", fk2.WithVersion(5))
	if v, _ := c.Increment(ctx); v != 5 {
		t.Fatal(v)
	}
	if v, _ := c.Reset(ctx); v != 5 {
		t.Fatal(v)
	}
	if _, ok, _ := e.h.Get(ctx, "fk2:v:env_prod_"); ok {
		t.Fatal("constant tag wrote to storage")
	}
}

func TestLegacyReaderAndOverflow(t *testing.T) {
	e := newEnv(t)
	u := e.std(t, "user", "42")
	for _, legacy := range []string{"1748000000000.2002", "007", "", "9223372036854775808"} {
		_ = e.h.Set(ctx, u.VersionKey(), legacy, fk2.KeepTTL)
		if v, err := u.Version(ctx); err != nil || v != seed1217 {
			t.Fatalf("legacy %q: %d %v", legacy, v, err)
		}
	}
	_ = e.h.Set(ctx, u.VersionKey(), "1.5", fk2.KeepTTL)
	if v, err := u.Increment(ctx); err != nil || v != seed1217+1 {
		t.Fatalf("increment over legacy value: %d %v", v, err)
	}
	_ = e.h.Set(ctx, u.VersionKey(), "9223372036854775807", fk2.KeepTTL)
	if _, err := u.Increment(ctx); !errors.Is(err, fk2.ErrOverflow) {
		t.Fatalf("want overflow, got %v", err)
	}
	if raw, _, _ := e.h.Get(ctx, u.VersionKey()); raw != "9223372036854775807" {
		t.Fatalf("overflow changed the stored value: %s", raw)
	}
}

func TestTTLPolicyAndOverride(t *testing.T) {
	e := newEnv(t)
	e.cfg.SetKindTTLs(map[string]fk2.TTL{"user": fk2.TTLSeconds(600), "zebra": fk2.NoTTL})
	u, z, o := e.std(t, "user", "1"), e.std(t, "zebra", "1"), e.std(t, "other", "1")
	for _, tag := range []*fk2.Tag{u, z, o} {
		if _, err := tag.Version(ctx); err != nil {
			t.Fatal(err)
		}
	}
	ttl := func(tag *fk2.Tag) (time.Duration, bool) {
		d, ok, _ := e.h.RawTTL(ctx, tag.VersionKey())
		return d, ok
	}
	if d, _ := ttl(u); d != 600*time.Second {
		t.Fatalf("kind ttl %v", d)
	}
	if _, ok := ttl(z); ok {
		t.Fatal("zebra must have no TTL")
	}
	if d, _ := ttl(o); d != fk2.DefaultVersionTTL {
		t.Fatalf("default ttl %v", d)
	}
	if _, err := u.Increment(ctx, fk2.OverrideTTL(fk2.TTLSeconds(30))); err != nil {
		t.Fatal(err)
	}
	if d, _ := ttl(u); d != 30*time.Second {
		t.Fatalf("override %v", d)
	}
	if _, err := u.Reset(ctx, fk2.OverrideTTL(fk2.NoTTL)); err != nil {
		t.Fatal(err)
	}
	if _, ok := ttl(u); ok {
		t.Fatal("NoTTL override must remove the TTL")
	}
	if _, err := u.Increment(ctx); err != nil {
		t.Fatal(err)
	}
	if d, _ := ttl(u); d != 600*time.Second {
		t.Fatalf("policy ttl after plain increment %v", d)
	}
}

func TestExpiryReseedIsLarger(t *testing.T) {
	e := newEnv(t)
	e.cfg.SetKindTTLs(map[string]fk2.TTL{"hot": fk2.TTLSeconds(3600)})
	h := e.std(t, "hot", "1")
	_, _ = h.Version(ctx)
	var last int64
	for i := 0; i < 100; i++ {
		last, _ = h.Increment(ctx)
	}
	e.now = e.now.Add(time.Hour + time.Second)
	v, _ := h.Version(ctx)
	if v <= last {
		t.Fatalf("reseed %d not above %d", v, last)
	}
}

func TestConcurrentIncrementAndSeed(t *testing.T) {
	e := newEnv(t)
	u := e.std(t, "user", "1")
	var wg sync.WaitGroup
	seen := make(chan int64, 400)
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				v, err := u.Increment(ctx)
				if err != nil {
					t.Error(err)
				}
				seen <- v
			}
		}()
	}
	wg.Wait()
	close(seen)
	uniq := map[int64]bool{}
	for v := range seen {
		uniq[v] = true
	}
	if len(uniq) != 400 {
		t.Fatalf("%d distinct versions, want 400", len(uniq))
	}
	if v, _ := u.Version(ctx); v != seed1217+400 {
		t.Fatalf("version %d", v)
	}
}

func TestBulkFetchOneGetMultiPerGroup(t *testing.T) {
	e := newEnv(t)
	cnt := &countingHandler{Handler: e.h}
	e.cfg.SetDefaultHandler(cnt)
	a, b := e.std(t, "a", "1"), e.std(t, "b", "2")
	k := e.cfg.NewKey("k", a, b, e.konst(t, "c", "1"))
	_, _ = k.Digest(ctx) // seeds
	cnt.getMulti, cnt.get = 0, 0
	if _, err := k.Digest(ctx); err != nil {
		t.Fatal(err)
	}
	if cnt.getMulti != 1 || cnt.get != 0 {
		t.Fatalf("get_multi=%d get=%d", cnt.getMulti, cnt.get)
	}
}

type countingHandler struct {
	fk2.Handler
	getMulti, get int
}

func (c *countingHandler) GetMulti(ctx context.Context, keys []string) (map[string]string, error) {
	c.getMulti++
	return c.Handler.GetMulti(ctx, keys)
}

func (c *countingHandler) Get(ctx context.Context, k string) (string, bool, error) {
	c.get++
	return c.Handler.Get(ctx, k)
}

type downHandler struct{ fk2.Handler }

func (d downHandler) GetMulti(context.Context, []string) (map[string]string, error) {
	return nil, errors.New("connection refused")
}

func (d downHandler) Get(context.Context, string) (string, bool, error) {
	return "", false, errors.New("connection refused")
}

func (d downHandler) SetNX(context.Context, string, string, fk2.TTL) (bool, error) {
	return false, errors.New("connection refused")
}

func TestBackendUnavailable(t *testing.T) {
	e := newEnv(t)
	e.cfg.SetDefaultHandler(downHandler{e.h})
	u := e.std(t, "user", "1")
	if _, err := e.cfg.NewKey("k", u).Digest(ctx); !errors.Is(err, fk2.ErrBackendUnavailable) {
		t.Fatalf("key: %v", err)
	}
	if _, err := u.Increment(ctx); !errors.Is(err, fk2.ErrBackendUnavailable) {
		t.Fatalf("increment must surface the error: %v", err)
	}
	// A key of constants needs no backend.
	if _, err := e.cfg.NewKey("k", e.konst(t, "c", "1")).Digest(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRingMergeOrderAndErrors(t *testing.T) {
	e := newEnv(t)
	ringPfx, specPfx := "R", "S"
	one := "x"
	ring, err := e.cfg.NewRing("r", fk2.RingDefaults{Prefix: &ringPfx},
		fk2.TagSpec{Name: "a"}, fk2.TagSpec{Name: "b", Prefix: &specPfx}, fk2.TagSpec{Name: "c", Kind: fk2.Constant, Instance: &one})
	if err != nil {
		t.Fatal(err)
	}
	k, err := ring.Key("g", map[string]string{"a": "1", "b": "2"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := k.Raw(ctx)
	want := "fk2:r_g:ta_1_R:v302400000000:tb_2_S:v302400000000:tc_x_R:v1:tepoch_global_R:v1"
	if raw != want {
		t.Fatalf("\n got %s\nwant %s", raw, want)
	}
	if _, err := ring.Key("", map[string]string{"a": "1"}); !errors.Is(err, fk2.ErrBadRequest) {
		t.Fatalf("missing instance: %v", err)
	}
	if _, err := e.cfg.NewRing("r", fk2.RingDefaults{}, fk2.TagSpec{Name: "a"}, fk2.TagSpec{Name: "a"}); !errors.Is(err, fk2.ErrInvalidInput) {
		t.Fatalf("duplicate names: %v", err)
	}
	// 11.7: ring-built equals ad hoc.
	adhoc := e.cfg.NewKey("r", e.std(t, "a", "1", fk2.WithPrefix("R")),
		e.konst(t, "epoch", "global", fk2.WithPrefix("R"))).WithGroup("g")
	ring2, _ := e.cfg.NewRing("r", fk2.RingDefaults{Prefix: &ringPfx}, fk2.TagSpec{Name: "a"})
	rk, _ := ring2.Key("g", map[string]string{"a": "1"})
	d1, _ := adhoc.Digest(ctx)
	d2, _ := rk.Digest(ctx)
	if d1 != d2 {
		t.Fatal("ring key differs from the equivalent ad hoc key")
	}
}

func TestInvalidUTF8Rejected(t *testing.T) {
	if _, err := fk2.NewConstantTag("a\xff", "x"); !errors.Is(err, fk2.ErrInvalidInput) {
		t.Fatalf("%v", err)
	}
	if _, err := fk2.NewStandardTag("", "x"); !errors.Is(err, fk2.ErrInvalidInput) {
		t.Fatalf("%v", err)
	}
}

func TestMemoryIncrSemantics(t *testing.T) {
	h := fk2.NewMemoryHandler("m")
	if v, _ := h.Incr(ctx, "n", fk2.KeepTTL); v != 1 {
		t.Fatal(v)
	}
	for _, bad := range []string{"abc", "007", "1.5", "9223372036854775807"} {
		_ = h.Set(ctx, "b", bad, fk2.KeepTTL)
		if _, err := h.Incr(ctx, "b", fk2.KeepTTL); !errors.Is(err, fk2.ErrNotInteger) {
			t.Errorf("Incr on %q: %v", bad, err)
		}
	}
	_ = h.Set(ctx, "m", "-1", fk2.KeepTTL)
	if v, _ := h.Incr(ctx, "m", fk2.KeepTTL); v != 0 {
		t.Fatal(v)
	}
	_ = h.Set(ctx, "x", "9223372036854775806", fk2.KeepTTL)
	if v, _ := h.Incr(ctx, "x", fk2.KeepTTL); v != math.MaxInt64 {
		t.Fatal(v)
	}
}

func TestMetaRoundTrip(t *testing.T) {
	e := newEnv(t)
	k := e.cfg.NewKey("v1", e.konst(t, "v1", "1"))
	d, err := fk2.Put(ctx, e.h, k, "payload", fk2.TTLSeconds(60), "req \"1\"\n")
	if err != nil || d != "3345d1a5a517af92cafff501bf70e745" {
		t.Fatalf("put: %s %v", d, err)
	}
	raw, _, _ := e.h.Get(ctx, d+":meta")
	want := `{"stored_at":"2026-12-17T00:00:00Z","origin_request_id":"req \"1\"\u000a","ttl_s":60}`
	if raw != want {
		t.Fatalf("sidecar\n got %s\nwant %s", raw, want)
	}
	got, err := fk2.Get(ctx, e.h, k, e.cfg.NewKey("absent"))
	if err != nil || !got[0].Found || got[0].Value != "payload" || got[0].Meta == nil ||
		got[0].Meta.OriginRequestID != "req \"1\"\n" || *got[0].Meta.TTLSeconds != 60 || got[1].Found {
		t.Fatalf("get: %+v %v", got, err)
	}
	// Tolerance: bad sidecar means metadata absent, not an error.
	_ = e.h.Set(ctx, d+":meta", "not json", fk2.KeepTTL)
	got, _ = fk2.Get(ctx, e.h, k)
	if !got[0].Found || got[0].Meta != nil {
		t.Fatalf("tolerance: %+v", got)
	}
	// Null TTL.
	k2 := e.cfg.NewKey("v2")
	_, _ = fk2.Put(ctx, e.h, k2, "x", fk2.KeepTTL, "r")
	d2, _ := k2.Digest(ctx)
	if raw, _, _ := e.h.Get(ctx, d2+":meta"); !strings.HasSuffix(raw, `"ttl_s":null}`) {
		t.Fatal(raw)
	}
}
