package fragkeys

import (
	"context"
	"testing"
)

func TestTextTagUsesVersionTextVerbatim(t *testing.T) {
	Config.Reset()
	defer Config.Reset()
	a := NewTextTag("a", "1", "1", WithPrefix(""))
	b := NewTextTag("b", "1", "1e+16", WithPrefix(""))
	raw, err := NewKey("k", a, b).Raw(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := "k_:ta_1:v1:tb_1:v1e+16"; raw != want {
		t.Fatalf("raw = %q, want %q", raw, want)
	}
}
