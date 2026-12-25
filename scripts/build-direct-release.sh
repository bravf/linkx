#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APP="$ROOT/apps/direct"
VERSION="0.1.0"
OUT="$ROOT/releases/linkx-direct-v$VERSION"
WIN="$OUT/LinkX-Direct-Windows-x64"
MAC="$OUT/LinkX-Direct-macOS-arm64"
DMG_STAGE="$OUT/.dmg-stage"

rm -rf "$OUT"
mkdir -p "$WIN/licenses" "$MAC/licenses"

(
  cd "$APP"
  go test ./...
  go test -race ./...
  go vet ./...
  node --check web/app.js
  GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$WIN/LinkX-Direct.exe" .
  GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$MAC/LinkX-Direct" .
)

cp "$APP/README.md" "$WIN/README.txt"
cp "$APP/README.md" "$MAC/README.txt"
cp "$WIN/LinkX-Direct.exe" "$OUT/LinkX-Direct-Windows-x64.exe"

cat > "$MAC/启动 LinkX.command" <<'EOF'
#!/bin/bash
set -e
cd -- "$(dirname "$0")"
exec "./LinkX-Direct"
EOF
chmod 755 "$MAC/启动 LinkX.command"

GOROOT="$(go env GOROOT)"
GOLICENSE="$(cd "$GOROOT/.." && pwd)/LICENSE"
cp "$GOLICENSE" "$WIN/licenses/Go-BSD-3-Clause.txt"
cp "$GOLICENSE" "$MAC/licenses/Go-BSD-3-Clause.txt"

(
  cd "$APP"
  go list -m -f '{{.Path}}|{{.Dir}}' all
) | while IFS='|' read -r module dir; do
  [[ -z "$module" || -z "$dir" || ! -d "$dir" ]] && continue
  license=""
  for candidate in "$dir/LICENSE" "$dir/LICENSE.txt" "$dir/COPYING"; do
    if [[ -f "$candidate" ]]; then license="$candidate"; break; fi
  done
  [[ -z "$license" ]] && continue
  name="$(printf '%s' "$module" | tr '/ ' '__')"
  cp "$license" "$WIN/licenses/$name.txt"
  cp "$license" "$MAC/licenses/$name.txt"
done

(
  cd "$OUT"
  zip -qr LinkX-Direct-Windows-x64.zip LinkX-Direct-Windows-x64
  zip -qr LinkX-Direct-macOS-arm64.zip LinkX-Direct-macOS-arm64
  mkdir -p "$DMG_STAGE"
  cp -R "$MAC/LinkX-Direct" "$MAC/README.txt" "$MAC/licenses" "$MAC/启动 LinkX.command" "$DMG_STAGE/"
  hdiutil create -quiet -volname "LinkX Direct v$VERSION" -srcfolder "$DMG_STAGE" \
    -ov -format UDZO "$OUT/LinkX-Direct-macOS-arm64.dmg"
  rm -rf "$DMG_STAGE"
  shasum -a 256 LinkX-Direct-Windows-x64.zip LinkX-Direct-macOS-arm64.zip \
    LinkX-Direct-macOS-arm64.dmg \
    LinkX-Direct-Windows-x64.exe \
    LinkX-Direct-Windows-x64/LinkX-Direct.exe \
    LinkX-Direct-macOS-arm64/LinkX-Direct > SHA256SUMS.txt
)

printf 'Release created at %s\n' "$OUT"
cat "$OUT/SHA256SUMS.txt"
