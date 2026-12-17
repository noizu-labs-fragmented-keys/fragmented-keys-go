package fk2

import (
	"context"
	"math"
)

// Tag is an FK/2 tag: the triple (name, instance, prefix) plus a kind and, for
// a constant tag, a version (spec 4). Build with NewStandardTag or
// NewConstantTag; a Tag is immutable after construction and safe for
// concurrent use.
type Tag struct {
	cfg      *Config
	name     string
	instance string
	prefix   string
	constant bool
	version  int64 // constant tags only
	handler  Handler
}

// TagOption customises tag construction.
type TagOption func(*tagOpts)

type tagOpts struct {
	cfg     *Config
	prefix  *string
	handler Handler
	version *int64
}

// WithHandler gives the tag its own handler instead of the config default.
func WithHandler(h Handler) TagOption { return func(o *tagOpts) { o.handler = h } }

// WithPrefix sets an explicit prefix; otherwise the config's prefix is read
// once at construction (spec 4.3).
func WithPrefix(p string) TagOption { return func(o *tagOpts) { o.prefix = &p } }

// WithVersion sets a constant tag's version (default 1). Ignored by standard tags.
func WithVersion(v int64) TagOption { return func(o *tagOpts) { o.version = &v } }

// WithConfig builds the tag against cfg instead of Default.
func WithConfig(c *Config) TagOption { return func(o *tagOpts) { o.cfg = c } }

func buildTag(constant bool, name, instance string, opts []TagOption) (*Tag, error) {
	o := &tagOpts{}
	for _, f := range opts {
		f(o)
	}
	return buildTagWith(constant, name, instance, o)
}

func buildTagWith(constant bool, name, instance string, o *tagOpts) (*Tag, error) {
	if o.cfg == nil {
		o.cfg = Default
	}
	if name == "" {
		return nil, newErr(CodeInvalidInput, "tag name must not be empty")
	}
	prefix := o.cfg.Prefix()
	if o.prefix != nil {
		prefix = *o.prefix
	}
	if err := checkText(name, instance, prefix); err != nil {
		return nil, err
	}
	t := &Tag{cfg: o.cfg, name: name, instance: instance, prefix: prefix, constant: constant, handler: o.handler}
	if constant {
		t.version = 1
		if o.version != nil {
			t.version = *o.version
		}
	}
	return t, nil
}

// NewStandardTag builds a tag whose version lives in a handler.
func NewStandardTag(name, instance string, opts ...TagOption) (*Tag, error) {
	return buildTag(false, name, instance, opts)
}

// NewConstantTag builds a tag with a fixed version that never touches storage.
func NewConstantTag(name, instance string, opts ...TagOption) (*Tag, error) {
	return buildTag(true, name, instance, opts)
}

// Name returns the raw tag name (the "kind" of the TTL table).
func (t *Tag) Name() string { return t.name }

// Instance returns the raw instance.
func (t *Tag) Instance() string { return t.instance }

// Prefix returns the prefix resolved at construction.
func (t *Tag) Prefix() string { return t.prefix }

// IsConstant reports whether the tag is a constant tag.
func (t *Tag) IsConstant() bool { return t.constant }

// Rendered returns enc(name) "_" enc(instance) "_" enc(prefix) (spec 4.4).
func (t *Tag) Rendered() string { return RenderedTagName(t.name, t.instance, t.prefix) }

// VersionKey returns the storage key of a standard tag's version (spec 13.2).
func (t *Tag) VersionKey() string { return "fk2:v:" + t.Rendered() }

// SurrogateKey is "name:instance", raw (spec 10.2).
func (t *Tag) SurrogateKey() string { return t.name + ":" + t.instance }

func (t *Tag) isEpoch() bool { return t.name == EpochTagName && t.instance == EpochTagInstance }

func (t *Tag) handlerOrDefault() (Handler, error) {
	if t.handler != nil {
		return t.handler, nil
	}
	if h := t.cfg.DefaultHandler(); h != nil {
		return h, nil
	}
	return nil, newErr(CodeBadRequest, "tag %q has no handler and no default handler is configured", t.name)
}

func (t *Tag) ttl() TTL { return t.cfg.VersionTTL(t.name) }

// Cross-implementation contract (spec 12.1); matches fragkeys.EpochTagName.
const (
	EpochTagName     = "epoch"
	EpochTagInstance = "global"
)

// WriteOption modifies one version write (Increment, Reset).
type WriteOption func(*writeOpts)

type writeOpts struct{ ttl TTL }

// OverrideTTL replaces the policy TTL for this write only (spec 13.8
// on-increment override): TTLSeconds(n) for n seconds, NoTTL to remove the TTL.
func OverrideTTL(t TTL) WriteOption { return func(o *writeOpts) { o.ttl = t } }

func (t *Tag) effectiveTTL(opts []WriteOption) TTL {
	var o writeOpts
	for _, f := range opts {
		f(&o)
	}
	if !o.ttl.IsKeep() {
		return o.ttl
	}
	return t.ttl()
}

// Version resolves the current version (spec 13.3), seeding it if absent.
// Every call consults the handler (spec 13.9).
func (t *Tag) Version(ctx context.Context) (int64, error) {
	if t.constant {
		return t.version, nil
	}
	h, err := t.handlerOrDefault()
	if err != nil {
		return 0, err
	}
	raw, ok, err := h.Get(ctx, t.VersionKey())
	if err != nil {
		return 0, backendErr(err)
	}
	if !ok {
		return t.seedAndRead(ctx, h)
	}
	if v, valid := parseVersion(raw); valid {
		return v, nil
	}
	return t.legacyOverwrite(ctx, h)
}

// Seed runs only the seeding step of spec 13.3: SET-if-absent of the clock
// seed, then read back. If plant is non-empty it is first written to the
// version key, simulating a concurrent seeder that won the race.
func (t *Tag) Seed(ctx context.Context, plant string) (int64, error) {
	if t.constant {
		return t.version, nil
	}
	h, err := t.handlerOrDefault()
	if err != nil {
		return 0, err
	}
	if plant != "" {
		insp, ok := h.(interface {
			RawSet(ctx context.Context, key, value string) error
		})
		if !ok {
			return 0, newErr(CodeUnsupported, "handler cannot plant values")
		}
		if err := insp.RawSet(ctx, t.VersionKey(), plant); err != nil {
			return 0, backendErr(err)
		}
	}
	return t.seedAndRead(ctx, h)
}

func (t *Tag) seedNow() string { return FormatVersion(SeedAt(t.cfg.Now())) }

func (t *Tag) seedAndRead(ctx context.Context, h Handler) (int64, error) {
	if _, err := h.SetNX(ctx, t.VersionKey(), t.seedNow(), t.ttl()); err != nil {
		return 0, backendErr(err)
	}
	raw, ok, err := h.Get(ctx, t.VersionKey())
	if err != nil {
		return 0, backendErr(err)
	}
	if !ok {
		return 0, newErr(CodeInternal, "version key vanished after seeding")
	}
	if v, valid := parseVersion(raw); valid {
		return v, nil
	}
	return t.legacyOverwrite(ctx, h)
}

// legacyOverwrite implements the legacy reader rule (spec 13.5): the stored
// value is not a valid version, so replace it with a fresh seed (plain Set)
// and read back.
func (t *Tag) legacyOverwrite(ctx context.Context, h Handler) (int64, error) {
	if err := h.Set(ctx, t.VersionKey(), t.seedNow(), t.ttl()); err != nil {
		return 0, backendErr(err)
	}
	raw, ok, err := h.Get(ctx, t.VersionKey())
	if err != nil {
		return 0, backendErr(err)
	}
	if v, valid := parseVersion(raw); ok && valid {
		return v, nil
	}
	return 0, newErr(CodeInternal, "version unreadable after legacy overwrite")
}

// Increment bumps the version atomically (spec 13.4) and returns the new
// value. Pass OverrideTTL to replace the policy TTL for this write. On a
// constant tag it changes nothing and returns the constant version.
func (t *Tag) Increment(ctx context.Context, opts ...WriteOption) (int64, error) {
	if t.constant {
		return t.version, nil
	}
	h, err := t.handlerOrDefault()
	if err != nil {
		return 0, err
	}
	ttl := t.effectiveTTL(opts)
	vk := t.VersionKey()
	// 1. ensure seeded; a bare INCR on a missing key would yield 1 (forbidden).
	if _, err := h.SetNX(ctx, vk, t.seedNow(), ttl); err != nil {
		return 0, backendErr(err)
	}
	for attempt := 0; ; attempt++ {
		v, err := h.Incr(ctx, vk, ttl)
		if err == nil {
			return v, nil
		}
		if CodeOf(err) != CodeNotInteger || attempt > 0 {
			return 0, backendErr(err)
		}
		raw, _, gerr := h.Get(ctx, vk)
		if gerr != nil {
			return 0, backendErr(gerr)
		}
		if _, valid := parseVersion(raw); valid {
			return 0, newErr(CodeOverflow, "version of %q is at the int64 maximum", t.name)
		}
		if err := h.Set(ctx, vk, t.seedNow(), ttl); err != nil { // legacy value: reseed, then retry once
			return 0, backendErr(err)
		}
	}
}

// Reset moves the version strictly forward (spec 13.7): to a fresh seed if
// that is larger than the current version, else by one increment. It never
// lowers a version. OverrideTTL applies as for Increment. A constant tag is
// unchanged.
func (t *Tag) Reset(ctx context.Context, opts ...WriteOption) (int64, error) {
	if t.constant {
		return t.version, nil
	}
	cur, err := t.Version(ctx)
	if err != nil {
		return 0, err
	}
	h, err := t.handlerOrDefault()
	if err != nil {
		return 0, err
	}
	ttl := t.effectiveTTL(opts)
	s := SeedAt(t.cfg.Now())
	if s > cur {
		if err := h.Set(ctx, t.VersionKey(), FormatVersion(s), ttl); err != nil {
			return 0, backendErr(err)
		}
		return s, nil
	}
	if cur == math.MaxInt64 {
		return 0, newErr(CodeOverflow, "version of %q is at the int64 maximum", t.name)
	}
	v, err := h.Incr(ctx, t.VersionKey(), ttl)
	if err != nil {
		if CodeOf(err) == CodeNotInteger {
			return 0, newErr(CodeOverflow, "version of %q cannot be incremented", t.name)
		}
		return 0, backendErr(err)
	}
	return v, nil
}
