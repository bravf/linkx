#!/usr/bin/env bash
# Build in a dedicated checkout. Keep the upstream version and source for distribution.
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
rev=2d5d1c9ee8538dbed4e3111f4f19e73a279a7d3c
src="$root/target/easytier/$rev"
target="${1:-aarch64-apple-darwin}"
case "$target" in
  aarch64-apple-darwin) file=libeasytier_ffi.dylib ;;
  x86_64-pc-windows-gnu|x86_64-pc-windows-msvc) file=easytier_ffi.dll ;;
  *) echo "unsupported target $target" >&2;exit 1;;
esac
if [[ ! -d "$src/.git" ]]; then
  git clone --depth 1 --branch v2.7.2 https://github.com/EasyTier/EasyTier.git "$src"
fi
test "$(git -C "$src" rev-parse HEAD)" = "$rev"
command -v protoc >/dev/null || test -x "${PROTOC:-}"
python3 "$root/scripts/easytier/configure.py" "$src"
export CARGO_TARGET_DIR="$root/target/easytier/out"
CARGO_PROFILE_RELEASE_LTO=off CARGO_PROFILE_RELEASE_CODEGEN_UNITS=12 \
  cargo build --manifest-path "$src/Cargo.toml" --locked -p easytier-ffi --release --target "$target"
out="$root/target/easytier/$target"
mkdir -p "$out"
cp "$CARGO_TARGET_DIR/$target/release/$file" "$out/"
if [[ "$target" = aarch64-apple-darwin ]]; then
 install_name_tool -id "@rpath/$file" "$out/$file"
 codesign --force -s - --timestamp=none "$out/$file"
fi
cp "$root"/scripts/easytier/{GPL-3.0.txt,NOTICE.txt} "$out/"
cp "$src/LICENSE" "$out/EasyTier-LICENSE.txt"
git -C "$src" diff > "$out/LinkX-EasyTier.patch"
# Include the new module without modifying the upstream index.
module=easytier-core/src/connectivity/stun/client/linkx.rs
git -C "$src" diff --no-index -- /dev/null "$module" >> "$out/LinkX-EasyTier.patch" || test "$?" -eq 1
python3 "$root/scripts/easytier/source.py" "$src" "$root/target/easytier"
shasum -a 256 "$out/$file"
