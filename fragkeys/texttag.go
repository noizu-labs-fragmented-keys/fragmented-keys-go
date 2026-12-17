package fragkeys

import (
	"context"
	"fmt"

	"github.com/noizu-labs-fragmented-keys/fragmented-keys-go/pyfloat"
)

// VersionTexter is implemented by tags that carry their version's spelling
// verbatim. Key.Raw uses it instead of formatting the float, so the exact text
// reaches the composite string. It exists for conformance tooling and for
// replaying keys captured from another runtime (FK-SPEC 2.0 Appendix B.2).
type VersionTexter interface {
	VersionText(ctx context.Context) (string, error)
}

// TextTag is an immutable tag whose version text is fixed at construction and
// never touches the cache. It behaves like a ConstantTag except that the text
// is used verbatim in the key.
type TextTag struct {
	*ConstantTag
	text string
}

// NewTextTag creates a tag with an explicit version spelling. If the text is a
// valid float it is also the tag's numeric Version; otherwise Version fails.
func NewTextTag(tag, instance, versionText string, opts ...TagOption) *TextTag {
	t := &TextTag{ConstantTag: NewConstantTag(tag, instance, opts...), text: versionText}
	if v, err := pyfloat.Parse(versionText); err == nil {
		t.version = &v
	}
	return t
}

// VersionText implements VersionTexter.
func (t *TextTag) VersionText(context.Context) (string, error) { return t.text, nil }

// Version implements Tag; it fails if the text is not a parseable float.
func (t *TextTag) Version(ctx context.Context) (float64, error) {
	v, err := pyfloat.Parse(t.text)
	if err != nil {
		return 0, fmt.Errorf("fragkeys: version text %q is not a float: %w", t.text, err)
	}
	return v, nil
}
