#!/usr/bin/env bash
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$root"
target="${1:-aarch64-apple-darwin}"
case "$target" in
 aarch64-apple-darwin) file=libeasytier_ffi.dylib; bundle=app ;;
 x86_64-pc-windows-gnu) file=easytier_ffi.dll; bundle=nsis
   source target/win-tools/env.sh
   export DYLD_FALLBACK_LIBRARY_PATH="$PWD/target/win-tools/rust-gnu/lib" ;;
 *) exit 2;;
esac
dir="$root/target/easytier/$target"
for item in "$file" EasyTier-LICENSE.txt GPL-3.0.txt NOTICE.txt LinkX-EasyTier.patch;do test -s "$dir/$item";done
export LINKX_ET_SHA="$(shasum -a 256 "$dir/$file" | cut -d' ' -f1)"
export CARGO_TARGET_DIR="$root/target/easytier/desktop-$target"
# Tauri preserves the read-only mode of a bundled Go license. Allow
# replacement of the previous build's copy on incremental builds.
license="$CARGO_TARGET_DIR/$target/release/quic-go-LICENSE.txt"
if [[ -f "$license" && ! -L "$license" && ! -w "$license" ]]; then
  chmod u+w "$license"
fi
cd apps/desktop
config="$(python3 - "$dir" "$file" <<'PY'
import json,sys,pathlib
dir=pathlib.Path(sys.argv[1])
resources={str(dir/n):n for n in [sys.argv[2],"EasyTier-LICENSE.txt","GPL-3.0.txt","NOTICE.txt","LinkX-EasyTier.patch"]}
resources[str(pathlib.Path('quic-go-LICENSE.txt').resolve())] = 'quic-go-LICENSE.txt'
if sys.argv[2].endswith('.dll'):
 resources.update(json.load(open('src-tauri/tauri.windows.conf.json'))['bundle']['resources'])
print(json.dumps({'bundle':{'resources':resources}}))
PY
)"
npm run tauri build -- --target "$target" --bundles "$bundle" --config "$config"
out="$CARGO_TARGET_DIR/$target/release"
if [[ "$bundle" == app ]];then
 app="$out/bundle/macos/LinkX.app"
 cmp "$dir/$file" "$app/Contents/Resources/$file"
 grep -aFq "$LINKX_ET_SHA" "$app/Contents/MacOS/linkx-desktop"
 if ! codesign --verify --strict "$app" 2>/dev/null; then
   codesign -dv "$app" 2>&1 | grep -F 'Signature=adhoc' >/dev/null
   codesign --force --sign - --timestamp=none "$app"
 fi
 codesign --verify --deep --strict "$app"
 "$app/Contents/MacOS/linkx-desktop" --verify-easytier
else
 grep -F "/oname=$file" "$out/nsis/x64/installer.nsi" >/dev/null
 grep -aFq "$LINKX_ET_SHA" "$out/linkx-desktop.exe"
fi
