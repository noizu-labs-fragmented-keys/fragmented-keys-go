# Changelog

## 2026-12-18
- `cmd/fk-shim`: `store.use` honours the optional `flush` flag (default true) so two shims can share one Redis db; verified Go and Python interoperate via `fk-tck interop`.
- `fk2`, `fk2redis`, `cmd/fk-shim`: FK-SPEC 2.0 profile FK/2 (int64 seeded versions, atomic `SetNX`/`Incr` handlers with memory and Redis implementations, canonical sort/dedupe, percent-encoding, `fk2:` marker, implicit epoch tag, 21-day version TTL policy with per-kind table and `OverrideTTL` on `Increment`/`Reset`, vtags, sidecar metadata) plus the TCK conformance shim and `scripts/tck.sh`; `fragkeys.NewTextTag` replays FK/1 version text verbatim. FK/1 behaviour and the v0.1.0 API are unchanged; FK/2 is opt-in by importing `fk2`.

## 2026-12-17
- v0.1.0: module path is now `github.com/noizu-labs-fragmented-keys/fragmented-keys-go` (the repo moved to the noizu-labs-fragmented-keys org; the old `github.com/noizu-labs/fragmented-keys-go` path never resolved). First tagged release.
- `fragkeys`: `Identified` (`TagName`, `Instance`, `Prefix`) on built-in tags, `Vtag(ctx, tag)` and `Key.Vtags(ctx)` render `tag:instance@v<version>` (CPython float spelling) for api-core cache metadata and CDN purge headers (SPEC 13.2).
