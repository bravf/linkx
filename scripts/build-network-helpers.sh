#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../apps/direct"
out=../desktop/src-tauri/binaries
mkdir -p "$out"
if ! test -s "$out/wintun.dll"; then
  archive="$(mktemp -t linkx-wintun)"
  trap 'rm -f "$archive"' EXIT
  curl -fsSL --max-time 45 https://www.wintun.net/builds/wintun-0.14.1.zip -o "$archive"
  printf '07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51  %s\n' "$archive" | shasum -a 256 -c -
  unzip -p "$archive" wintun/bin/amd64/wintun.dll > "$out/wintun.dll"
  unzip -p "$archive" wintun/LICENSE.txt > "$out/Wintun-LICENSE.txt"
fi
printf 'e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce  %s\n' "$out/wintun.dll" | shasum -a 256 -c -
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags='-s -w -H=windowsgui' -o "$out/linkx-network-x86_64-pc-windows-gnu.exe" ./cmd/linkx-network
MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0" CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o "$out/linkx-network-aarch64-apple-darwin" ./cmd/linkx-network
codesign --force --sign - --timestamp=none "$out/linkx-network-aarch64-apple-darwin"
