#!/usr/bin/env bash
# Local, finite two-process check. Only an explicit, trusted baseline is built.
set -euo pipefail
cd "$(dirname "$0")/.."
ref="$(git rev-parse --verify "${1:?supply baseline commit}^{commit}")"
stage="$(mktemp -d "$PWD/target/version-pair.XXXXXXXX")"
trap 'rm -rf "$stage"' EXIT
git archive "$ref" apps/direct cloud | tar -x -C "$stage"
cp apps/direct/version_pair_test.go "$stage/apps/direct/"
export LINKX_TEST_ET_LIBRARY="${LINKX_TEST_ET_LIBRARY:-$PWD/target/easytier/aarch64-apple-darwin/libeasytier_ffi.dylib}"
export LINKX_TEST_ET_SHA="$(shasum -a 256 "$LINKX_TEST_ET_LIBRARY" | cut -d' ' -f1)"
export LINKX_VERSION_TEST_BINARY="$stage/baseline.test"
(cd "$stage/apps/direct" && go test -race -tags linkx_et_test -c -o "$LINKX_VERSION_TEST_BINARY" .)
(cd apps/direct && go test -race -tags linkx_et_test -count=1 -run '^TestVersionPair$' -timeout=100s -v .)
