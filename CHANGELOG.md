# Changelog

## 2026-12-17
- v0.1.0: module path is now `github.com/noizu-labs-fragmented-keys/fragmented-keys-go` (the repo moved to the noizu-labs-fragmented-keys org; the old `github.com/noizu-labs/fragmented-keys-go` path never resolved). First tagged release.
- `fragkeys`: `Identified` (`TagName`, `Instance`, `Prefix`) on built-in tags, `Vtag(ctx, tag)` and `Key.Vtags(ctx)` render `tag:instance@v<version>` (CPython float spelling) for api-core cache metadata and CDN purge headers (SPEC 13.2).
