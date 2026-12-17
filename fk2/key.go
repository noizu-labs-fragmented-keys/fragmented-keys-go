package fk2

import (
	"context"
	"crypto/md5" //nolint:gosec // Key derivation, not a security primitive (spec 9.2).
	"encoding/hex"
	"sort"
	"strings"
)

// Key is a key name, a group id and a set of tags (spec 2). Tag order of
// supply is irrelevant: resolution sorts and de-duplicates (spec 6).
type Key struct {
	cfg        *Config
	name       string
	group      string
	tags       []*Tag
	ringPrefix *string // set for ring-built keys (spec 11.6)
}

// NewKey builds a key against the Default config. Validation (non-empty name,
// UTF-8, conflicting tags) happens at resolution time.
func NewKey(name string, tags ...*Tag) *Key { return Default.NewKey(name, tags...) }

// NewKey builds a key against this config.
func (c *Config) NewKey(name string, tags ...*Tag) *Key {
	return &Key{cfg: c, name: name, tags: append([]*Tag(nil), tags...)}
}

// WithGroup returns a copy with the group id set.
func (k *Key) WithGroup(group string) *Key {
	out := *k
	out.group = group
	out.tags = append([]*Tag(nil), k.tags...)
	return &out
}

// AddTag adds a tag. Order of supply does not affect the result.
func (k *Key) AddTag(t *Tag) { k.tags = append(k.tags, t) }

// Name returns the key name; Group the group id.
func (k *Key) Name() string  { return k.name }
func (k *Key) Group() string { return k.group }

// Tags returns the supplied tags (without the implicit epoch tag).
func (k *Key) Tags() []*Tag { return append([]*Tag(nil), k.tags...) }

// ResolvedTag is a tag with its resolved version.
type ResolvedTag struct {
	Tag     *Tag
	Version int64
}

// Resolved is the result of resolving a key.
type Resolved struct {
	// Composite is the string that is hashed (spec 8).
	Composite string
	// Digest is the lowercase MD5 hex of Composite (spec 9): the cache key.
	Digest string
	// Tags are the distinct tags with versions, in canonical order, including
	// the epoch tag.
	Tags []ResolvedTag
}

// Vtags renders each tag as "name:instance@vVERSION" (spec 10.1).
func (r *Resolved) Vtags() []string {
	out := make([]string, len(r.Tags))
	for i, t := range r.Tags {
		out[i] = t.Tag.SurrogateKey() + "@v" + FormatVersion(t.Version)
	}
	return out
}

// SurrogateKeys renders each tag as "name:instance" (spec 10.2).
func (r *Resolved) SurrogateKeys() []string {
	out := make([]string, len(r.Tags))
	for i, t := range r.Tags {
		out[i] = t.Tag.SurrogateKey()
	}
	return out
}

// withEpoch adds the implicit epoch tag unless the key already carries one
// (spec 12.1). Version and prefix are read now, at resolution time (12.2).
func (k *Key) withEpoch() []*Tag {
	for _, t := range k.tags {
		if t.isEpoch() {
			return k.tags
		}
	}
	prefix := k.cfg.Prefix()
	if k.ringPrefix != nil {
		prefix = *k.ringPrefix
	}
	e := &Tag{cfg: k.cfg, name: EpochTagName, instance: EpochTagInstance, prefix: prefix, constant: true, version: k.cfg.Epoch()}
	return append(append(make([]*Tag, 0, len(k.tags)+1), k.tags...), e)
}

// canonical sorts by raw (name, instance, prefix) UTF-8 bytes and collapses
// identical triples (spec 6). Go string comparison is bytewise.
func canonical(tags []*Tag) ([]*Tag, error) {
	ts := append([]*Tag(nil), tags...)
	sort.SliceStable(ts, func(i, j int) bool {
		a, b := ts[i], ts[j]
		if a.name != b.name {
			return a.name < b.name
		}
		if a.instance != b.instance {
			return a.instance < b.instance
		}
		return a.prefix < b.prefix
	})
	out := ts[:0:0]
	for _, t := range ts {
		if n := len(out); n > 0 {
			p := out[n-1]
			if p.name == t.name && p.instance == t.instance && p.prefix == t.prefix {
				if p.constant != t.constant || (p.constant && p.version != t.version) {
					return nil, newErr(CodeConflict, "tag %q/%q is defined twice with different kind or version", t.name, t.instance)
				}
				continue
			}
		}
		out = append(out, t)
	}
	return out, nil
}

// Resolve derives the composite string and digest, resolving standard tag
// versions from storage with one GetMulti per handler group (spec 13.6).
func (k *Key) Resolve(ctx context.Context) (*Resolved, error) {
	if k.name == "" {
		return nil, newErr(CodeInvalidInput, "key name must not be empty")
	}
	if err := checkText(k.name, k.group); err != nil {
		return nil, err
	}
	tags, err := canonical(k.withEpoch())
	if err != nil {
		return nil, err
	}
	versions, err := resolveVersions(ctx, tags)
	if err != nil {
		return nil, err
	}

	var b strings.Builder
	b.WriteString("fk2:")
	b.WriteString(Encode(k.name))
	b.WriteByte('_')
	b.WriteString(Encode(k.group))
	rt := make([]ResolvedTag, len(tags))
	for i, t := range tags {
		b.WriteString(":t")
		b.WriteString(t.Rendered())
		b.WriteString(":v")
		b.WriteString(FormatVersion(versions[i]))
		rt[i] = ResolvedTag{Tag: t, Version: versions[i]}
	}
	comp := b.String()
	return &Resolved{Composite: comp, Digest: Digest(comp), Tags: rt}, nil
}

// resolveVersions fetches versions: constants directly, standard tags in one
// GetMulti per handler group, with absent or invalid ones resolved singly.
func resolveVersions(ctx context.Context, tags []*Tag) ([]int64, error) {
	versions := make([]int64, len(tags))
	have := make([]bool, len(tags))
	type group struct {
		h    Handler
		idx  []int
		keys []string
	}
	var order []string
	groups := map[string]*group{}
	for i, t := range tags {
		if t.constant {
			versions[i], have[i] = t.version, true
			continue
		}
		h, err := t.handlerOrDefault()
		if err != nil {
			return nil, err
		}
		g, ok := groups[h.GroupName()]
		if !ok {
			g = &group{h: h}
			groups[h.GroupName()] = g
			order = append(order, h.GroupName())
		}
		g.idx = append(g.idx, i)
		g.keys = append(g.keys, t.VersionKey())
	}
	for _, name := range order {
		g := groups[name]
		found, err := g.h.GetMulti(ctx, g.keys)
		if err != nil {
			return nil, backendErr(err)
		}
		for n, i := range g.idx {
			if raw, ok := found[g.keys[n]]; ok {
				if v, valid := parseVersion(raw); valid {
					versions[i], have[i] = v, true
				}
			}
		}
	}
	for i, t := range tags {
		if have[i] {
			continue
		}
		v, err := t.Version(ctx)
		if err != nil {
			return nil, err
		}
		versions[i] = v
	}
	return versions, nil
}

// Raw returns the composite string (the unhashed key), for debugging.
func (k *Key) Raw(ctx context.Context) (string, error) {
	r, err := k.Resolve(ctx)
	if err != nil {
		return "", err
	}
	return r.Composite, nil
}

// Digest resolves the key and returns the 32-hex digest, the cache key.
func (k *Key) Digest(ctx context.Context) (string, error) {
	r, err := k.Resolve(ctx)
	if err != nil {
		return "", err
	}
	return r.Digest, nil
}

// Vtags returns the vtags of the key's tags in canonical order (spec 10.3).
func (k *Key) Vtags(ctx context.Context) ([]string, error) {
	r, err := k.Resolve(ctx)
	if err != nil {
		return nil, err
	}
	return r.Vtags(), nil
}

// SurrogateKeys returns the surrogate keys in canonical order (spec 10.3).
func (k *Key) SurrogateKeys(ctx context.Context) ([]string, error) {
	r, err := k.Resolve(ctx)
	if err != nil {
		return nil, err
	}
	return r.SurrogateKeys(), nil
}

// Digest is the lowercase MD5 hex of a composite string (spec 9).
func Digest(composite string) string {
	sum := md5.Sum([]byte(composite)) //nolint:gosec // See package comment.
	return hex.EncodeToString(sum[:])
}
