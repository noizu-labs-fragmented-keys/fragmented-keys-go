// Command fk-shim is the conformance shim for fragmented-keys-go: a small
// test-only program that wraps the library so the language-neutral FK TCK
// runner (spec/tck, protocol fk-tck/1) can drive it over stdio. It is not a
// database driver. FK/2 goes through the fk2 package; FK/1 (core level only,
// with explicit version text) goes through fragkeys.
//
// Usage: fk-shim [--redis host:port]
//
// store.use {"kind":"redis"} dials the given addr (or --redis when addr is
// omitted) and FLUSHES the chosen db unless "flush" is false.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/noizu-labs-fragmented-keys/fragmented-keys-go/fk2"
	"github.com/noizu-labs-fragmented-keys/fragmented-keys-go/fk2redis"
	"github.com/noizu-labs-fragmented-keys/fragmented-keys-go/fragkeys"
)

type shimKey struct {
	fk1 *fragkeys.Key
	fk2 *fk2.Key
}

type server struct {
	clock        atomic.Int64 // Unix ms; negative means the system clock
	profile      string
	cfg          *fk2.Config
	redisDefault string

	mu     sync.Mutex
	stores map[string]*store
	tags2  map[string]*fk2.Tag
	tags1  map[string]fragkeys.Tag
	keys   map[string]*shimKey
	rings  map[string]*fk2.Ring
}

func newServer(redisDefault string) *server {
	s := &server{cfg: fk2.NewConfig(), redisDefault: redisDefault}
	s.reset()
	return s
}

func (s *server) nowTime() time.Time {
	if c := s.clock.Load(); c >= 0 {
		return time.UnixMilli(c)
	}
	return time.Now()
}

func (s *server) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clock.Store(-1)
	s.profile = "fk2"
	s.cfg.Reset()
	s.cfg.SetClock(s.nowTime)
	s.cfg.SetDefaultHandler(handlerRef{s, "default"})
	fragkeys.Config.Reset()
	fragkeys.Config.SetGlobalPrefix("")
	s.stores = map[string]*store{"default": newStore("default", fk2.NewMemoryHandler("default", fk2.WithClock(s.nowTime)))}
	s.tags2, s.tags1 = map[string]*fk2.Tag{}, map[string]fragkeys.Tag{}
	s.keys, s.rings = map[string]*shimKey{}, map[string]*fk2.Ring{}
}

func (s *server) storeByName(n string) (*store, error) {
	if n == "" {
		n = "default"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.stores[n]
	if !ok {
		return nil, &fk2.Error{Code: fk2.CodeUnknownRef, Message: fmt.Sprintf("no handler %q", n)}
	}
	return st, nil
}

// ---- parameters (panic with *fk2.Error, recovered in handle) ----

type params map[string]any

func fail(code fk2.Code, f string, a ...any) {
	panic(&fk2.Error{Code: code, Message: fmt.Sprintf(f, a...)})
}

func (p params) has(k string) bool { v, ok := p[k]; return ok && v != nil }

func (p params) str(k string) string {
	s, ok := p[k].(string)
	if !ok {
		fail(fk2.CodeBadRequest, "%q must be a string", k)
	}
	return s
}

func (p params) strOr(k, d string) string {
	if !p.has(k) {
		return d
	}
	return p.str(k)
}

func (p params) optStr(k string) *string {
	if !p.has(k) {
		return nil
	}
	s := p.str(k)
	return &s
}

func (p params) integer(k string) int64 {
	n, ok := p[k].(json.Number)
	if !ok {
		fail(fk2.CodeBadRequest, "%q must be an integer", k)
	}
	v, err := strconv.ParseInt(string(n), 10, 64)
	if err != nil {
		fail(fk2.CodeBadRequest, "%q must be an integer", k)
	}
	return v
}

func (p params) strs(k string) []string {
	l, ok := p[k].([]any)
	if !ok {
		fail(fk2.CodeBadRequest, "%q must be an array", k)
	}
	out := make([]string, len(l))
	for i, x := range l {
		if out[i], ok = x.(string); !ok {
			fail(fk2.CodeBadRequest, "%q must hold strings", k)
		}
	}
	return out
}

// version accepts a JSON integer or a canonical string; anything else is
// invalid_input (PROTOCOL section 1).
func (p params) version(k string) *int64 {
	if !p.has(k) {
		return nil
	}
	var text string
	switch x := p[k].(type) {
	case json.Number:
		text = string(x)
	case string:
		text = x
	default:
		fail(fk2.CodeInvalidInput, "%q is not a version", k)
	}
	v, err := fk2.ParseVersion(text)
	if err != nil {
		panic(err)
	}
	return &v
}

func parseTTL(v any) fk2.TTL {
	switch x := v.(type) {
	case json.Number:
		if n, err := strconv.ParseInt(string(x), 10, 64); err == nil && n >= 0 {
			return fk2.TTLSeconds(n)
		}
	case string:
		if x == "none" {
			return fk2.NoTTL
		}
	}
	fail(fk2.CodeBadRequest, "ttl must be a non-negative integer or \"none\"")
	return fk2.KeepTTL
}

func (p params) ttl(k string) fk2.TTL {
	if !p.has(k) {
		return fk2.KeepTTL
	}
	return parseTTL(p[k])
}

func (s *server) tag2(p params, k string) *fk2.Tag {
	t, ok := s.tags2[p.str(k)]
	if !ok {
		fail(fk2.CodeUnknownRef, "no tag %q", p.str(k))
	}
	return t
}

func (s *server) key(p params, k string) *shimKey {
	key, ok := s.keys[p.str(k)]
	if !ok {
		fail(fk2.CodeUnknownRef, "no key %q", p.str(k))
	}
	return key
}

func (s *server) store(p params) *store {
	st, err := s.storeByName(p.strOr("handler", "default"))
	if err != nil {
		panic(err)
	}
	return st
}

func (s *server) handlerOf(name *string) fk2.Handler {
	if name == nil {
		return nil
	}
	return handlerRef{s, *name}
}

// ---- operations ----

var ctx = context.Background()

func vs(v int64, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return fk2.FormatVersion(v), nil
}

func (s *server) newTag(p params, constant bool) (any, error) {
	if s.profile == "fk1" {
		return s.newTagFK1(p, constant)
	}
	opts := []fk2.TagOption{fk2.WithConfig(s.cfg)}
	if v := p.optStr("prefix"); v != nil {
		opts = append(opts, fk2.WithPrefix(*v))
	}
	if h := s.handlerOf(p.optStr("handler")); h != nil {
		opts = append(opts, fk2.WithHandler(h))
	}
	if v := p.version("version"); v != nil && constant {
		opts = append(opts, fk2.WithVersion(*v))
	}
	var t *fk2.Tag
	var err error
	if constant {
		t, err = fk2.NewConstantTag(p.str("name"), p.strOr("instance", ""), opts...)
	} else {
		t, err = fk2.NewStandardTag(p.str("name"), p.strOr("instance", ""), opts...)
	}
	if err != nil {
		return nil, err
	}
	s.tags2[p.str("ref")] = t
	return map[string]any{"rendered": t.Rendered()}, nil
}

func (s *server) newTagFK1(p params, _ bool) (any, error) {
	if !p.has("version_text") {
		return nil, &fk2.Error{Code: fk2.CodeUnsupported, Message: "FK/1 tags need version_text"}
	}
	opts := []fragkeys.TagOption{}
	if pf := p.optStr("prefix"); pf != nil {
		opts = append(opts, fragkeys.WithPrefix(*pf))
	}
	t := fragkeys.NewTextTag(p.str("name"), p.strOr("instance", ""), p.str("version_text"), opts...)
	s.tags1[p.str("ref")] = t
	return map[string]any{"rendered": t.Name()}, nil
}

func (s *server) parallel(n int64, f func() error) error {
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := int64(0); i < n; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- f() }()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

func (s *server) handle(op string, p params) (res any, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok {
				if _, isFK := e.(*fk2.Error); isFK {
					res, err = nil, e
					return
				}
			}
			panic(r)
		}
	}()
	if s.profile == "fk1" {
		switch op {
		case "tag.version", "tag.increment", "tag.reset", "tag.seed", "tag.increment_parallel",
			"tag.version_parallel", "tag.epoch", "key.vtags", "ring.define", "ring.key", "meta.put", "meta.get":
			return nil, &fk2.Error{Code: fk2.CodeUnsupported, Message: op + " is not available under FK/1"}
		}
	}
	switch op {
	case "hello":
		return map[string]any{
			"implementation": "fragmented-keys-go", "version": "0.2.0-fk2", "protocol": "fk-tck/1",
			"profiles": map[string]any{"fk1": []string{"core"}, "fk2": []string{"core", "storage", "metadata"}},
			"stores":   []string{"memory", "redis"},
		}, nil
	case "reset":
		s.reset()
		return nil, nil
	case "bye":
		return nil, nil
	case "profile.set":
		switch pr := p.str("profile"); pr {
		case "fk1", "fk2":
			s.profile = pr
		default:
			return nil, &fk2.Error{Code: fk2.CodeUnsupported, Message: "profile " + pr}
		}
		return nil, nil
	case "clock.set":
		if p.has("ms") {
			s.clock.Store(p.integer("ms"))
		} else {
			t, e := time.Parse(time.RFC3339Nano, p.str("iso"))
			if e != nil {
				return nil, &fk2.Error{Code: fk2.CodeBadRequest, Message: e.Error()}
			}
			s.clock.Store(t.UnixMilli())
		}
		return nil, nil
	case "config.set":
		if v := p.optStr("prefix"); v != nil {
			s.cfg.SetPrefix(*v)
			fragkeys.Config.SetGlobalPrefix(*v)
		}
		if p.has("epoch") {
			s.cfg.SetEpoch(p.integer("epoch"))
		}
		if p.has("version_ttl_default") {
			s.cfg.SetVersionTTL(parseTTL(p["version_ttl_default"]))
		}
		if kinds, ok := p["version_ttl_kinds"].(map[string]any); ok {
			table := map[string]fk2.TTL{}
			for name, v := range kinds {
				table[name] = parseTTL(v)
			}
			s.cfg.SetKindTTLs(table)
		}
		return nil, nil

	case "store.use":
		return nil, s.storeUse(p)
	case "store.set":
		return nil, s.store(p).Set(ctx, p.str("key"), p.str("value"), p.ttl("ttl_s"))
	case "store.get":
		v, ok, e := s.store(p).Get(ctx, p.str("key"))
		if e != nil || !ok {
			return nil, e
		}
		return v, nil
	case "store.get_multi":
		return s.store(p).GetMulti(ctx, p.strs("keys"))
	case "store.set_nx":
		return s.store(p).SetNX(ctx, p.str("key"), p.str("value"), p.ttl("ttl_s"))
	case "store.incr":
		return vs(s.store(p).Incr(ctx, p.str("key"), p.ttl("ttl_s")))
	case "store.raw_get":
		v, ok, e := s.store(p).RawGet(ctx, p.str("key"))
		if e != nil || !ok {
			return nil, e
		}
		return v, nil
	case "store.raw_set":
		return nil, s.store(p).RawSet(ctx, p.str("key"), p.str("value"))
	case "store.raw_ttl":
		ms, ok, e := s.store(p).RawTTL(ctx, p.str("key"))
		if e != nil || !ok {
			return nil, e
		}
		return ms, nil
	case "store.stats":
		st := s.store(p)
		st.mu.Lock()
		defer st.mu.Unlock()
		out := map[string]any{}
		for _, k := range []string{"get", "set", "set_nx", "incr", "get_multi", "set_multi"} {
			out[k] = st.stats[k]
		}
		return out, nil
	case "store.stats_reset":
		var sts []*store
		if p.has("handler") {
			sts = append(sts, s.store(p))
		} else {
			s.mu.Lock()
			for _, st := range s.stores {
				sts = append(sts, st)
			}
			s.mu.Unlock()
		}
		for _, st := range sts {
			st.mu.Lock()
			st.stats = map[string]int{}
			st.mu.Unlock()
		}
		return nil, nil
	case "store.fault":
		st := s.store(p)
		st.mu.Lock()
		st.down, _ = p["down"].(bool)
		st.mu.Unlock()
		return nil, nil

	case "tag.standard":
		return s.newTag(p, false)
	case "tag.constant":
		return s.newTag(p, true)
	case "tag.epoch":
		p["name"], p["instance"] = "epoch", "global"
		if !p.has("version") {
			p["version"] = json.Number(strconv.FormatInt(s.cfg.Epoch(), 10))
		}
		return s.newTag(p, true)
	case "tag.version":
		return vs(s.tag2(p, "tag").Version(ctx))
	case "tag.increment":
		return vs(s.tag2(p, "tag").Increment(ctx, s.writeOpts(p)...))
	case "tag.reset":
		return vs(s.tag2(p, "tag").Reset(ctx, s.writeOpts(p)...))
	case "tag.seed":
		return vs(s.tag2(p, "tag").Seed(ctx, p.strOr("plant", "")))
	case "tag.increment_parallel":
		t, times := s.tag2(p, "tag"), p.integer("times")
		return nil, s.parallel(p.integer("workers"), func() error {
			for i := int64(0); i < times; i++ {
				if _, e := t.Increment(ctx); e != nil {
					return e
				}
			}
			return nil
		})
	case "tag.version_parallel":
		t := s.tag2(p, "tag")
		var mu sync.Mutex
		seen := map[int64]bool{}
		e := s.parallel(p.integer("workers"), func() error {
			v, e := t.Version(ctx)
			mu.Lock()
			seen[v] = true
			mu.Unlock()
			return e
		})
		return map[string]any{"distinct": len(seen)}, e

	case "key.new":
		return s.keyNew(p)
	case "key.raw", "key.digest", "key.vtags":
		return s.keyRead(op, p)
	case "ring.define":
		return s.ringDefine(p)
	case "ring.key":
		return s.ringKey(p)
	case "meta.put":
		return s.metaPut(p)
	case "meta.get":
		return s.metaGet(p)
	}
	return nil, &fk2.Error{Code: fk2.CodeUnsupported, Message: fmt.Sprintf("unknown op %q", op)}
}

func (s *server) writeOpts(p params) []fk2.WriteOption {
	if !p.has("ttl") {
		return nil
	}
	return []fk2.WriteOption{fk2.OverrideTTL(parseTTL(p["ttl"]))}
}

func (s *server) storeUse(p params) error {
	name := p.strOr("name", "default")
	var h fk2.Handler
	switch kind := p.str("kind"); kind {
	case "memory":
		h = fk2.NewMemoryHandler(name, fk2.WithClock(s.nowTime))
	case "redis":
		addr := p.strOr("addr", s.redisDefault)
		if addr == "" {
			return &fk2.Error{Code: fk2.CodeBadRequest, Message: "redis addr required"}
		}
		db := 0
		if p.has("db") {
			db = int(p.integer("db"))
		}
		client := redis.NewClient(&redis.Options{Addr: addr, DB: db})
		flush := true
		if p.has("flush") {
			f, ok := p["flush"].(bool)
			if !ok {
				return &fk2.Error{Code: fk2.CodeBadRequest, Message: "flush must be a boolean"}
			}
			flush = f
		}
		if flush {
			if err := client.FlushDB(ctx).Err(); err != nil {
				return &fk2.Error{Code: fk2.CodeBackendUnavailable, Err: err}
			}
		} else if err := client.Ping(ctx).Err(); err != nil {
			return &fk2.Error{Code: fk2.CodeBackendUnavailable, Err: err}
		}
		h = fk2redis.New(client, name)
	default:
		return &fk2.Error{Code: fk2.CodeUnsupported, Message: "store kind " + kind}
	}
	s.mu.Lock()
	s.stores[name] = newStore(name, h)
	s.mu.Unlock()
	return nil
}

func (s *server) keyNew(p params) (any, error) {
	name, group := p.str("name"), p.strOr("group", "")
	refs := p.strs("tags")
	k := &shimKey{}
	if s.profile == "fk1" {
		var tags []fragkeys.Tag
		for _, r := range refs {
			t, ok := s.tags1[r]
			if !ok {
				return nil, &fk2.Error{Code: fk2.CodeUnknownRef, Message: "no tag " + r}
			}
			tags = append(tags, t)
		}
		k.fk1 = fragkeys.NewKey(name, tags...).WithGroupID(group)
	} else {
		var tags []*fk2.Tag
		for _, r := range refs {
			t, ok := s.tags2[r]
			if !ok {
				return nil, &fk2.Error{Code: fk2.CodeUnknownRef, Message: "no tag " + r}
			}
			tags = append(tags, t)
		}
		k.fk2 = s.cfg.NewKey(name, tags...).WithGroup(group)
	}
	s.keys[p.str("ref")] = k
	return map[string]any{}, nil
}

func (s *server) keyRead(op string, p params) (any, error) {
	k := s.key(p, "key")
	if k.fk1 != nil {
		raw, err := k.fk1.Raw(ctx)
		if err != nil {
			return nil, err
		}
		if op == "key.digest" {
			return fragkeys.HashRaw(raw), nil
		}
		return raw, nil
	}
	r, err := k.fk2.Resolve(ctx)
	if err != nil {
		return nil, err
	}
	switch op {
	case "key.raw":
		return r.Composite, nil
	case "key.digest":
		return r.Digest, nil
	}
	return map[string]any{"vtags": r.Vtags(), "surrogate_keys": r.SurrogateKeys()}, nil
}

func (s *server) ringDefine(p params) (any, error) {
	var defaults fk2.RingDefaults
	if d, ok := p["defaults"].(map[string]any); ok {
		dp := params(d)
		defaults = fk2.RingDefaults{Prefix: dp.optStr("prefix"), Handler: s.handlerOf(dp.optStr("handler"))}
	}
	var specs []fk2.TagSpec
	list, _ := p["tags"].([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		sp := params(m)
		spec := fk2.TagSpec{
			Name: sp.str("name"), Kind: fk2.Kind(sp.strOr("kind", "standard")), Instance: sp.optStr("instance"),
			Version: sp.version("version"), Prefix: sp.optStr("prefix"), Handler: s.handlerOf(sp.optStr("handler")),
		}
		specs = append(specs, spec)
	}
	r, err := s.cfg.NewRing(p.str("name"), defaults, specs...)
	if err != nil {
		return nil, err
	}
	s.rings[p.str("ring")] = r
	return map[string]any{}, nil
}

func (s *server) ringKey(p params) (any, error) {
	r, ok := s.rings[p.str("ring")]
	if !ok {
		return nil, &fk2.Error{Code: fk2.CodeUnknownRef, Message: "no ring " + p.str("ring")}
	}
	inst := map[string]string{}
	if m, ok := p["instances"].(map[string]any); ok {
		for k, v := range m {
			inst[k], _ = v.(string)
		}
	}
	k, err := r.Key(p.strOr("group", ""), inst)
	if err != nil {
		return nil, err
	}
	s.keys[p.str("ref")] = &shimKey{fk2: k}
	return map[string]any{}, nil
}

func (s *server) metaPut(p params) (any, error) {
	ttl := fk2.KeepTTL
	if p.has("ttl_s") {
		ttl = fk2.TTLSeconds(p.integer("ttl_s"))
	}
	d, err := fk2.Put(ctx, s.store(p), s.key(p, "key").fk2, p.str("value"), ttl, p.str("origin_request_id"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"digest": d}, nil
}

func (s *server) metaGet(p params) (any, error) {
	var keys []*fk2.Key
	for _, r := range p.strs("keys") {
		k, ok := s.keys[r]
		if !ok {
			return nil, &fk2.Error{Code: fk2.CodeUnknownRef, Message: "no key " + r}
		}
		keys = append(keys, k.fk2)
	}
	got, err := fk2.Get(ctx, s.store(p), keys...)
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, c := range got {
		if !c.Found {
			out = append(out, map[string]any{"value": nil, "meta": nil})
			continue
		}
		var meta any
		if c.Meta != nil {
			var ttl any
			if c.Meta.TTLSeconds != nil {
				ttl = *c.Meta.TTLSeconds
			}
			meta = map[string]any{
				"stored_at":         c.Meta.StoredAt.Format("2006-01-02T15:04:05Z"),
				"origin_request_id": c.Meta.OriginRequestID,
				"ttl_s":             ttl,
			}
		}
		out = append(out, map[string]any{"value": c.Value, "meta": meta})
	}
	return out, nil
}

func main() {
	redisAddr := flag.String("redis", "", "default redis address for store.use {kind:redis} without addr")
	flag.Parse()
	s := newServer(*redisAddr)
	in := bufio.NewReaderSize(os.Stdin, 1<<20)
	out := bufio.NewWriter(os.Stdout)
	for {
		line, rerr := in.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var req map[string]any
			dec := json.NewDecoder(bytes.NewReader(line))
			dec.UseNumber()
			resp := map[string]any{}
			op := ""
			if e := dec.Decode(&req); e != nil {
				resp["ok"], resp["error"] = false, map[string]any{"code": "bad_request", "message": e.Error()}
			} else {
				resp["id"] = req["id"]
				op, _ = req["op"].(string)
				res, e := s.handle(op, params(req))
				if e != nil {
					code, msg := fk2.CodeOf(e), e.Error()
					resp["ok"], resp["error"] = false, map[string]any{"code": string(code), "message": msg}
				} else {
					resp["ok"], resp["result"] = true, res
				}
			}
			b, _ := json.Marshal(resp)
			out.Write(b)
			out.WriteByte('\n')
			out.Flush()
			if op == "bye" {
				return
			}
		}
		if rerr != nil {
			return
		}
	}
}
