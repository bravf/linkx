#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../../.."
: "${LINKX_TEST_ET_LIBRARY:?Set absolute library path}"
: "${LINKX_TEST_ET_SHA:?Set expected SHA256}"
overlay="$(mktemp)"
trap 'rm -f "$overlay"' EXIT
python3 - >"$overlay" <<'PY'
from pathlib import Path
import json
cwd = Path.cwd()
dst = cwd / "apps/direct/internal/easytier/clock_study_test.go"
src = cwd / "scripts/easytier/research/clock_test.go"
assert not dst.exists()
print(json.dumps({"Replace": {str(dst): str(src)}}))
PY
cd apps/direct
go test -overlay="$overlay" -count=1 -timeout=40s -v -run '^TestLinkXRetryClock$' ./internal/easytier
