package fk2

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Meta is the sidecar metadata stored beside a cached value (spec 16).
type Meta struct {
	// StoredAt is the write time, truncated to whole seconds, UTC.
	StoredAt time.Time
	// OriginRequestID identifies the request that produced the value.
	OriginRequestID string
	// TTLSeconds is the value's TTL in seconds, nil if it has none.
	TTLSeconds *int64
}

// SidecarKey returns the sidecar key for a digest (spec 16.1).
func SidecarKey(digest string) string { return digest + ":meta" }

// MarshalMeta renders the compact JSON of spec 16.2: members in the order
// stored_at, origin_request_id, ttl_s; control characters as lowercase \u00xx;
// everything else raw UTF-8.
func MarshalMeta(m Meta) string {
	var b strings.Builder
	b.WriteString(`{"stored_at":`)
	writeJSONString(&b, m.StoredAt.UTC().Truncate(time.Second).Format("2006-01-02T15:04:05Z"))
	b.WriteString(`,"origin_request_id":`)
	writeJSONString(&b, m.OriginRequestID)
	b.WriteString(`,"ttl_s":`)
	if m.TTLSeconds == nil {
		b.WriteString("null")
	} else {
		b.WriteString(strconv.FormatInt(*m.TTLSeconds, 10))
	}
	b.WriteByte('}')
	return b.String()
}

func writeJSONString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r < 0x20:
			fmt.Fprintf(b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
}

// ParseMeta parses a sidecar value. It returns nil when the sidecar is not a
// valid JSON object with the three members (spec 16.5: metadata absent).
func ParseMeta(raw string) *Meta {
	var m struct {
		StoredAt *string         `json:"stored_at"`
		Origin   *string         `json:"origin_request_id"`
		TTL      json.RawMessage `json:"ttl_s"`
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	if dec.Decode(&m) != nil || m.StoredAt == nil || m.Origin == nil || m.TTL == nil {
		return nil
	}
	at, err := time.Parse(time.RFC3339, *m.StoredAt)
	if err != nil {
		return nil
	}
	out := &Meta{StoredAt: at.UTC(), OriginRequestID: *m.Origin}
	if !bytes.Equal(bytes.TrimSpace(m.TTL), []byte("null")) {
		n, err := strconv.ParseInt(strings.TrimSpace(string(m.TTL)), 10, 64)
		if err != nil {
			return nil
		}
		out.TTLSeconds = &n
	}
	return out
}

// Put resolves key, then writes value at its digest and the sidecar at
// digest+":meta", both with the same TTL, in one SetMulti round trip (spec
// 16.3). h is the handler holding cached values. It returns the digest.
func Put(ctx context.Context, h Handler, key *Key, value string, ttl TTL, originRequestID string) (string, error) {
	d, err := key.Digest(ctx)
	if err != nil {
		return "", err
	}
	m := Meta{StoredAt: key.cfg.Now(), OriginRequestID: originRequestID}
	if s, ok := ttl.Seconds(); ok {
		m.TTLSeconds = &s
	}
	if err := h.SetMulti(ctx, []Entry{{d, value, ttl}, {SidecarKey(d), MarshalMeta(m), ttl}}); err != nil {
		return "", backendErr(err)
	}
	return d, nil
}

// Cached is a value read with its optional sidecar.
type Cached struct {
	Found bool   // false: a miss (a sidecar without a value is ignored, 16.5)
	Value string // valid when Found
	Meta  *Meta  // nil when absent or unusable
}

// Get resolves each key and fetches all values and sidecars in one GetMulti
// (spec 16.4). The result has one element per key.
func Get(ctx context.Context, h Handler, keys ...*Key) ([]Cached, error) {
	digests := make([]string, len(keys))
	var all []string
	for i, k := range keys {
		d, err := k.Digest(ctx)
		if err != nil {
			return nil, err
		}
		digests[i] = d
		all = append(all, d, SidecarKey(d))
	}
	got, err := h.GetMulti(ctx, all)
	if err != nil {
		return nil, backendErr(err)
	}
	out := make([]Cached, len(keys))
	for i, d := range digests {
		v, ok := got[d]
		if !ok {
			continue
		}
		out[i] = Cached{Found: true, Value: v}
		if raw, ok := got[SidecarKey(d)]; ok {
			out[i].Meta = ParseMeta(raw)
		}
	}
	return out, nil
}
