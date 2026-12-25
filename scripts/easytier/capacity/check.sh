#!/usr/bin/env bash
# Bounded integration checks against the local, isolated native test fixtures.
set -euo pipefail
cd "$(dirname "$0")/../../.."
export LINKX_TEST_CORE="${LINKX_TEST_CORE:-$PWD/target/031/core-macos}"
test -x "$LINKX_TEST_CORE"
libs="${1:-target/capacity}"
libs="$(cd "$libs" && pwd)"
unset LINKX_FAULTS LINKX_PRESSURE LINKX_LOAD LINKX_SEED_CHILD
export LINKX_CAPACITY=1 LINKX_SHORT_LOAD=1
cd apps/direct
for variant in default shared; do
  export LINKX_TEST_ET_LIBRARY="$libs/$variant.dylib"
  LINKX_TEST_ET_SHA="$(shasum -a 256 "$LINKX_TEST_ET_LIBRARY" | cut -d' ' -f1)"
  export LINKX_TEST_ET_SHA
  echo "Testing $variant"
  go test -tags linkx_et_test -timeout 75s -count=1 -v -run '^Test(IndependentSeed|NativeStream|PairDatagrams)$' ./internal/easytier
  go test -tags linkx_et_test -timeout 150s -count=1 -v -run '^Test(ColdFanIn|DemandDesktop)$' .
  LINKX_LOAD=busy go test -tags linkx_et_test -timeout 100s -count=1 -v -run '^TestColdFanIn$' .
done
