#!/usr/bin/env bash
# Explicit, bounded profiles. No public servers, installed configuration or TUN.
set -euo pipefail
cd "$(dirname "$0")/.."
case "${1:-}" in
 warm|warm-direct|queued|crowd|saturated|saturated-retry|smoke|cycles) timeout=4m ;;
 idle|idle-direct) timeout=42m ;;
 busy) timeout=35m ;;
 online) timeout=65m ;;
 mixed) timeout=25h ;;
 *) echo "usage: $0 warm|warm-direct|queued|crowd|saturated|saturated-retry|smoke|cycles|idle|idle-direct|busy|online|mixed" >&2; exit 2 ;;
esac
export LINKX_TEST_CORE="${LINKX_TEST_CORE:-$PWD/target/031/core-macos}"
export LINKX_TEST_ET_LIBRARY="${LINKX_TEST_ET_LIBRARY:-$PWD/target/easytier/aarch64-apple-darwin/libeasytier_ffi.dylib}"
test -x "$LINKX_TEST_CORE"
test -s "$LINKX_TEST_ET_LIBRARY"
export LINKX_TEST_ET_SHA="$(shasum -a 256 "$LINKX_TEST_ET_LIBRARY" | cut -d' ' -f1)"
export LINKX_CAPACITY=1 LINKX_LOAD="$1"
cd apps/direct
go test -tags linkx_et_test -count=1 -timeout "$timeout" -run '^TestColdFanIn$' -v .
