#!/usr/bin/env bash
# Build the FK TCK runner and the Go shim, then run the TCK against the shim.
#
#   FK_SPEC_DIR   checkout of the fragmented-keys spec repo (contains spec/tck); required
#   FK_REDIS_ADDR optional host:port of a throwaway Redis; the TCK FLUSHES its db 15
#
# Memory only:  FK_SPEC_DIR=../fragmented-keys scripts/tck.sh
# With Redis:   FK_REDIS_ADDR=127.0.0.1:6401 FK_SPEC_DIR=... scripts/tck.sh
set -euo pipefail
: "${FK_SPEC_DIR:?set FK_SPEC_DIR to the fragmented-keys checkout that holds spec/tck}"
root="$(cd "$(dirname "$0")/.." && pwd)"
out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT
(cd "$FK_SPEC_DIR/spec/tck/runner" && go build -o "$out/fk-tck" .)
(cd "$root" && go build -o "$out/fk-shim" ./cmd/fk-shim)
args=(run --shim "$out/fk-shim" --cases "$FK_SPEC_DIR/spec/tck/cases" --level metadata --profile all)
[ -n "${FK_REDIS_ADDR:-}" ] && args+=(--redis "$FK_REDIS_ADDR")
"$out/fk-tck" "${args[@]}"
