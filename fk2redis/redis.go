// Package fk2redis is the Redis fk2.Handler.
//
// Atomic operations, and why:
//
//   - SetNX is a single "SET key value NX [PX ms]".
//   - Incr is a server-side Lua script. A "MULTI; INCR; PEXPIRE" transaction is
//     not enough: when INCR fails at EXEC time (a non-integer value, or int64
//     overflow) Redis still runs the PEXPIRE, so a failed increment would have
//     changed the TTL. The script runs INCR first and only touches the TTL if
//     it succeeded, and it maps Redis' "not an integer / would overflow"
//     replies to fk2.ErrNotInteger. It is still one atomic step (spec 13.1).
//   - GetMulti is MGET; SetMulti is a MULTI/EXEC of SETs (one round trip).
package fk2redis

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/noizu-labs-fragmented-keys/fragmented-keys-go/fk2"
)

const incrScript = `
local r = redis.pcall('INCR', KEYS[1])
if type(r) == 'table' then
  local m = r['err'] or ''
  if string.find(m, 'not an integer', 1, true) or string.find(m, 'overflow', 1, true) then
    return redis.error_reply('FKNOTINT')
  end
  return r
end
if ARGV[1] == 'p' then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
elseif ARGV[1] == 'n' then
  redis.call('PERSIST', KEYS[1])
end
return r
`

// Handler is a Redis-backed fk2.Handler.
type Handler struct {
	client redis.Cmdable
	group  string
	incr   *redis.Script
}

// New returns a handler over client (a *redis.Client, a cluster client, ...).
// group is the handler-group name used to batch bulk fetches.
func New(client redis.Cmdable, group string) *Handler {
	if group == "" {
		group = "redis"
	}
	return &Handler{client: client, group: group, incr: redis.NewScript(incrScript)}
}

// GroupName implements fk2.Handler.
func (h *Handler) GroupName() string { return h.group }

func ms(t fk2.TTL) time.Duration {
	d, ok := t.Duration()
	if !ok {
		return 0
	}
	if d < time.Millisecond {
		d = time.Millisecond
	}
	return d.Truncate(time.Millisecond)
}

// Get implements fk2.Handler.
func (h *Handler) Get(ctx context.Context, key string) (string, bool, error) {
	v, err := h.client.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	return v, err == nil, err
}

// Set implements fk2.Handler. SET replaces any TTL.
func (h *Handler) Set(ctx context.Context, key, value string, ttl fk2.TTL) error {
	return h.client.Set(ctx, key, value, ms(ttl)).Err()
}

// GetMulti implements fk2.Handler with one MGET.
func (h *Handler) GetMulti(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	vals, err := h.client.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	for i, v := range vals {
		if s, ok := v.(string); ok {
			out[keys[i]] = s
		}
	}
	return out, nil
}

// SetNX implements fk2.Handler with SET NX PX.
func (h *Handler) SetNX(ctx context.Context, key, value string, ttl fk2.TTL) (bool, error) {
	return h.client.SetNX(ctx, key, value, ms(ttl)).Result()
}

// Incr implements fk2.Handler (see the package comment).
func (h *Handler) Incr(ctx context.Context, key string, ttl fk2.TTL) (int64, error) {
	mode, arg := "k", int64(0)
	switch {
	case ttl.IsNone():
		mode = "n"
	case !ttl.IsKeep():
		mode, arg = "p", ms(ttl).Milliseconds()
	}
	v, err := h.incr.Run(ctx, h.client, []string{key}, mode, arg).Int64()
	if err != nil {
		if strings.Contains(err.Error(), "FKNOTINT") {
			return 0, &fk2.Error{Code: fk2.CodeNotInteger, Message: "value is not an incrementable int64"}
		}
		return 0, err
	}
	return v, nil
}

// SetMulti implements fk2.Handler: all SETs in one MULTI/EXEC round trip.
func (h *Handler) SetMulti(ctx context.Context, entries []fk2.Entry) error {
	_, err := h.client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		for _, e := range entries {
			p.Set(ctx, e.Key, e.Value, ms(e.TTL))
		}
		return nil
	})
	return err
}

// RawGet implements fk2.Inspector.
func (h *Handler) RawGet(ctx context.Context, key string) (string, bool, error) {
	return h.Get(ctx, key)
}

// RawSet implements fk2.Inspector.
func (h *Handler) RawSet(ctx context.Context, key, value string) error {
	return h.client.Set(ctx, key, value, 0).Err()
}

// RawTTL implements fk2.Inspector with PTTL (the server's clock).
func (h *Handler) RawTTL(ctx context.Context, key string) (time.Duration, bool, error) {
	d, err := h.client.PTTL(ctx, key).Result()
	if err != nil {
		return 0, false, err
	}
	if d < 0 { // -2 absent, -1 no TTL
		return 0, false, nil
	}
	return d, true, nil
}

var (
	_ fk2.Handler   = (*Handler)(nil)
	_ fk2.Inspector = (*Handler)(nil)
)
