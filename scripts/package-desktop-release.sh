#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="0.34.3"
OUT="$ROOT/releases/linkx-v$VERSION"
APP="${LINKX_MAC_TARGET_DIR:-$ROOT/target/easytier/desktop-aarch64-apple-darwin/aarch64-apple-darwin}/release/bundle/macos/LinkX.app"
WIN="${LINKX_WINDOWS_TARGET_DIR:-$ROOT/target/easytier/desktop-x86_64-pc-windows-gnu/x86_64-pc-windows-gnu}/release/bundle/nsis/LinkX_${VERSION}_x64-setup.exe"
test -s "$WIN"
test "$(/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$APP/Contents/Info.plist")" = "$VERSION"
BIN="$ROOT/apps/desktop/src-tauri/binaries"
WINROOT="${LINKX_WINDOWS_TARGET_DIR:-$ROOT/target/easytier/desktop-x86_64-pc-windows-gnu/x86_64-pc-windows-gnu}/release"
cmp "$BIN/linkx-network-aarch64-apple-darwin" "$APP/Contents/MacOS/linkx-network"
digest="$(shasum -a 256 "$APP/Contents/MacOS/linkx-network" | awk '{print $1}')"
grep -aFq "$digest" "$APP/Contents/MacOS/linkx-desktop"
grep -F 'network.nsh"' "$WINROOT/nsis/x64/installer.nsi" >/dev/null
cmp "$BIN/linkx-network-x86_64-pc-windows-gnu.exe" "$WINROOT/linkx-network.exe"
cmp "$ROOT/apps/desktop/quic-go-LICENSE.txt" "$APP/Contents/Resources/quic-go-LICENSE.txt"
for file in quic-go-LICENSE.txt linkx-network.exe wintun.dll Wintun-LICENSE.txt WebView2Loader.dll easytier_ffi.dll EasyTier-LICENSE.txt LinkX-EasyTier.patch GPL-3.0.txt NOTICE.txt; do
  grep -F "/oname=$file" "$WINROOT/nsis/x64/installer.nsi" >/dev/null
done
test "$(/usr/libexec/PlistBuddy -c 'Print :LSMinimumSystemVersion' "$APP/Contents/Info.plist")" = "13.0"
cmp "$APP/Contents/Resources/libeasytier_ffi.dylib" "$ROOT/target/easytier/aarch64-apple-darwin/libeasytier_ffi.dylib"
mkdir -p "$OUT"
STAGE="$(mktemp -d "$ROOT/target/linkx-dmg-stage.XXXXXXXX")"
trap 'rm -rf "$STAGE"' EXIT
# The linker's implicit ad-hoc signature covers only the executable.
# Only re-seal a local ad-hoc build, never a distribution identity.
if ! codesign --verify --strict "$APP" 2>/dev/null; then
  codesign -dv "$APP" 2>&1 | grep -F 'Signature=adhoc' >/dev/null
  codesign --force --sign - --timestamp=none "$APP"
fi
codesign --verify --deep --strict --verbose=2 "$APP"
"$APP/Contents/MacOS/linkx-desktop" --verify-easytier
cp "$ROOT/target/easytier/LinkX-EasyTier-source.tar.gz" "$OUT/"
cp "$WIN" "$OUT/LinkX-Windows-x64-Setup.exe"
ditto "$APP" "$STAGE/LinkX.app"
ln -s /Applications "$STAGE/Applications"
cp "$ROOT/apps/desktop/README.txt" "$OUT/README.txt"
cp "$OUT/README.txt" "$STAGE/README.txt"
hdiutil create -quiet -ov -volname "LinkX $VERSION" -srcfolder "$STAGE" -format UDZO "$OUT/LinkX-macOS-arm64.dmg"
hdiutil verify -quiet "$OUT/LinkX-macOS-arm64.dmg"
ditto -c -k --keepParent "$APP" "$OUT/LinkX-macOS-arm64.zip"
cd "$OUT"
shasum -a 256 LinkX-macOS-arm64.dmg LinkX-macOS-arm64.zip LinkX-Windows-x64-Setup.exe LinkX-EasyTier-source.tar.gz > SHA256SUMS.txt
shasum -a 256 -c SHA256SUMS.txt
