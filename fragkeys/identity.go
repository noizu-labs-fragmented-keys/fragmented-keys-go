package fragkeys

import (
	"context"
	"strings"

	"github.com/noizu-labs-fragmented-keys/fragmented-keys-go/pyfloat"
)

// Identified is implemented by the built-in tags. It exposes the parts that
// Name() joins together ("{tag}_{instance}{prefix}"), which cannot be split
// back reliably once joined.
type Identified interface {
	TagName() string
	Instance() string
	Prefix() string
}

// TagName returns the tag's base name, e.g. "User".
func (b *baseTag) TagName() string { return b.tag }

// Instance returns the tag's instance, e.g. "42".
func (b *baseTag) Instance() string { return b.instance }

// Prefix returns the tag's prefix (may be empty).
func (b *baseTag) Prefix() string { return b.prefix }

// Vtag renders t as a versioned tag "tag:instance@v<version>" for cache
// metadata and CDN purge headers (api-core / SPEC 13.2). The version uses the
// same CPython repr spelling as the composite key, so it may be a decimal
// such as "1748000000000.1". ok is false for tags that do not implement
// Identified.
func Vtag(ctx context.Context, t Tag) (vtag string, ok bool, err error) {
	id, ok := t.(Identified)
	if !ok {
		return "", false, nil
	}
	v, err := t.Version(ctx)
	if err != nil {
		return "", true, err
	}
	var b strings.Builder
	b.WriteString(id.TagName())
	b.WriteByte(':')
	b.WriteString(id.Instance())
	b.WriteString("@v")
	b.WriteString(pyfloat.Format(v))
	return b.String(), true, nil
}

// Vtags returns the versioned tags of every tag in k that implements
// Identified, in key order. Constant tags are included: they still identify
// the data, and their version never changes.
func (k *Key) Vtags(ctx context.Context) ([]string, error) {
	out := make([]string, 0, len(k.tags))
	for _, t := range k.tags {
		s, ok, err := Vtag(ctx, t)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, s)
		}
	}
	return out, nil
}
