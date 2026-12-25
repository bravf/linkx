#!/usr/bin/env bash
# Update the web root only. No change to Nginx, TLS or the discovery service.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"
python3 scripts/prepare-desktop-site.py
SERVER="root@8.130.37.52"
SSH_OPTS=(-o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=12 -o ForwardAgent=no -o ClearAllForwardings=yes)
archive="$(mktemp -t linkx-site)"
trap 'rm -f "$archive"' EXIT
COPYFILE_DISABLE=1 tar -czf "$archive" -C site index.html site.css guide.html guide.css downloads/SHA256SUMS.txt downloads/README.txt downloads/LinkX-macOS-arm64.dmg downloads/LinkX-macOS-arm64.zip downloads/LinkX-Windows-x64-Setup.exe downloads/LinkX-EasyTier-source.tar.gz
sha="$(shasum -a 256 "$archive" | awk '{print $1}')"
remote="$(ssh -T "${SSH_OPTS[@]}" "$SERVER" 'set -eu; test -L /srv/linkx/current; test -d /srv/linkx/releases; mktemp /tmp/linkx-site.XXXXXXXXXX')"
[[ "$remote" =~ ^/tmp/linkx-site\.[a-zA-Z0-9]+$ ]]
scp -q "${SSH_OPTS[@]}" "$archive" "$SERVER:$remote"
ssh -T "${SSH_OPTS[@]}" "$SERVER" bash -s -- "$remote" "$sha" <<'REMOTE'
set -euo pipefail
archive=$1
trap 'rm -f "$archive"' EXIT
printf '%s  %s\n' "$2" "$archive" | sha256sum -c -
base=/srv/linkx
old="$(readlink -f "$base/current")"
case "$old" in /srv/linkx/releases/*/site) ;; *) echo 'Unexpected previous release'; exit 1;; esac
release="$(mktemp -d "$base/releases/$(date -u +%Y%m%d%H%M%S)-XXXXXXXX")"
chmod 755 "$release"
mkdir -m 755 "$release/site"
tar -xzf "$archive" -C "$release/site" --no-same-owner
cd "$release/site"
find . -type f -exec chmod 0644 {} +
chmod 755 downloads
(cd downloads && sha256sum -c SHA256SUMS.txt)
if grep -E '(__WIN_EXE_SHA__|__MAC_DMG_SHA__|LinkX-Direct-)' index.html; then exit 1; fi
probe() {
  curl --noproxy '*' -fsS --max-time 12 --resolve linkx.mushayu.com:443:127.0.0.1 "https://linkx.mushayu.com$1"
}
probe /api/v1/health | grep -F '"status":"ok"'
test "$(readlink -f "$base/current")" = "$old"
ln -s "$release/site" "$release/next"
mv -Tf "$release/next" "$base/current"
if ! probe / | cmp -s - index.html || ! probe /guide.html | cmp -s - guide.html || \
   ! probe /guide.css | cmp -s - guide.css || ! probe /downloads/README.txt | cmp -s - downloads/README.txt || ! probe /downloads/SHA256SUMS.txt | cmp -s - downloads/SHA256SUMS.txt || ! probe /api/v1/health | grep -F '"status":"ok"'; then
  if test "$(readlink -f "$base/current")" = "$release/site"; then
    ln -s "$old" "$release/previous"
    mv -Tf "$release/previous" "$base/current"
  fi
  echo 'Post-deploy checks failed' >&2
  exit 1
fi
printf 'Published %s (previous %s)\n' "$release/site" "$old"
REMOTE
