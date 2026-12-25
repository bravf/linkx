#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="0.1.0"
RELEASE="$ROOT/releases/linkx-direct-v$VERSION"
SITE="$ROOT/site"
SERVER="${SERVER_USER:-root}@${SERVER_HOST:-8.130.37.52}"
REMOTE_ARCHIVE="/tmp/linkx-deploy-$(date +%Y%m%d%H%M%S)-$$.tar.gz"
RELEASE_ID="$(date -u +%Y%m%d%H%M%S)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/linkx-deploy.XXXXXXXX")"
trap 'rm -rf "$TMP"' EXIT

if [[ ! -f "$RELEASE/LinkX-Direct-macOS-arm64.dmg" || ! -f "$RELEASE/LinkX-Direct-Windows-x64.exe" ]]; then
  "$ROOT/scripts/build-direct-release.sh"
fi

mkdir -p "$SITE/downloads"
cp "$RELEASE/LinkX-Direct-macOS-arm64.dmg" "$SITE/downloads/"
cp "$RELEASE/LinkX-Direct-Windows-x64.exe" "$SITE/downloads/"
cp "$RELEASE/LinkX-Direct-Windows-x64.zip" "$SITE/downloads/"
cp "$RELEASE/SHA256SUMS.txt" "$SITE/downloads/"

MAC_SHA="$(shasum -a 256 "$SITE/downloads/LinkX-Direct-macOS-arm64.dmg" | awk '{print $1}')"
WIN_SHA="$(shasum -a 256 "$SITE/downloads/LinkX-Direct-Windows-x64.exe" | awk '{print $1}')"

(
  cd "$ROOT/cloud"
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o "$TMP/linkx-discovery" ./cmd/linkx-discovery
)
mkdir -p "$TMP/package/site/downloads" "$TMP/package/bin"
cp "$SITE/index.html" "$SITE/site.css" "$TMP/package/site/"
cp -R "$SITE/downloads/." "$TMP/package/site/downloads/"
sed -i '' "s/__MAC_DMG_SHA__/$MAC_SHA/g; s/__WIN_EXE_SHA__/$WIN_SHA/g" "$TMP/package/site/index.html"
install -m 0755 "$TMP/linkx-discovery" "$TMP/package/bin/linkx-discovery"
tar -czf "$TMP/deploy.tar.gz" -C "$TMP/package" .
ARCHIVE_SHA="$(shasum -a 256 "$TMP/deploy.tar.gz" | awk '{print $1}')"

scp -q "$TMP/deploy.tar.gz" "$SERVER:$REMOTE_ARCHIVE"
ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=10 -o ForwardAgent=no -o ClearAllForwardings=yes \
  "$SERVER" bash -s -- "$RELEASE_ID" "$REMOTE_ARCHIVE" "$ARCHIVE_SHA" <<'REMOTE'
set -euo pipefail
release_id=$1
archive=$2
expected_sha=$3
base=/srv/linkx
release="$base/releases/$release_id"
config=/usr/local/nginx/conf/vhost/linkx-mushayu.com.conf
nginx=/usr/local/nginx/sbin/nginx
nginx_conf=/usr/local/nginx/conf/nginx.conf
unit=/etc/systemd/system/linkx-discovery.service
inactive_config=/etc/nginx/conf.d/linkx-mushayu.conf

case "$release_id" in (*[!0-9]*|'') echo 'invalid release id' >&2; exit 1;; esac
case "$archive" in (/tmp/linkx-deploy-*.tar.gz) ;; (*) echo 'invalid archive path' >&2; exit 1;; esac
printf '%s  %s\n' "$expected_sha" "$archive" | sha256sum -c - >/dev/null
if test -e "$release"; then echo 'release already exists' >&2; exit 1; fi
if test -e "$config" && ! grep -Fxq '# Managed by LinkX deployment script' "$config"; then
  echo 'refusing to replace an unmanaged active Nginx virtual host' >&2
  exit 1
fi
if ! test -e "$config" && grep -RqsE 'server_name[[:space:]].*linkx\.mushayu\.com' /usr/local/nginx/conf/vhost; then
  echo 'an existing active Nginx server block already owns linkx.mushayu.com' >&2
  exit 1
fi
if test -f "$inactive_config" && grep -Fxq '# Managed by LinkX deployment script' "$inactive_config"; then
  unlink "$inactive_config"
fi

install -d -m 0755 "$release" "$base/acme"
tar -xzf "$archive" -C "$release"
rm -f "$archive"
chown -R root:root "$release"
find "$release" -type d -exec chmod 0755 {} +
find "$release" -type f -exec chmod 0644 {} +
chmod 0755 "$release/bin/linkx-discovery"
ln -s "$release/site" "$base/current-$release_id"
mv -Tf "$base/current-$release_id" "$base/current"

install -m 0755 "$release/bin/linkx-discovery" /usr/local/bin/linkx-discovery
cat > "$unit" <<'UNIT'
[Unit]
Description=LinkX short-lived discovery service
After=network.target

[Service]
Type=simple
DynamicUser=yes
StateDirectory=linkx-discovery
StateDirectoryMode=0700
ExecStart=/usr/local/bin/linkx-discovery -addr 127.0.0.1:38460
Restart=on-failure
RestartSec=2
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
IPAddressDeny=any
IPAddressAllow=127.0.0.0/8
MemoryMax=96M
TasksMax=32
LimitNOFILE=256

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable --now linkx-discovery.service

cat > "$config" <<'NGINX_HTTP'
# Managed by LinkX deployment script
limit_req_zone $binary_remote_addr zone=linkx_api:10m rate=10r/s;
server {
    listen 80;
    listen [::]:80;
    server_name linkx.mushayu.com;
    location ^~ /.well-known/acme-challenge/ {
        root /srv/linkx/acme;
        default_type text/plain;
    }
    location / { return 301 https://$host$request_uri; }
}
NGINX_HTTP
"$nginx" -t -c "$nginx_conf"
systemctl reload nginx

if ! test -s /etc/letsencrypt/live/linkx.mushayu.com/fullchain.pem; then
  cert_args=(certonly --webroot -w /srv/linkx/acme -d linkx.mushayu.com --cert-name linkx.mushayu.com --non-interactive --agree-tos)
  if test -n "${CERTBOT_EMAIL:-}"; then
    certbot "${cert_args[@]}" --email "$CERTBOT_EMAIL"
  else
    certbot "${cert_args[@]}" --register-unsafely-without-email
  fi
fi

cat > "$config" <<'NGINX_TLS'
# Managed by LinkX deployment script
limit_req_zone $binary_remote_addr zone=linkx_api:10m rate=10r/s;
server {
    listen 80;
    listen [::]:80;
    server_name linkx.mushayu.com;
    location ^~ /.well-known/acme-challenge/ {
        root /srv/linkx/acme;
        default_type text/plain;
    }
    location / { return 301 https://$host$request_uri; }
}
server {
    listen 443 ssl;
    listen [::]:443 ssl;
    server_name linkx.mushayu.com;
    root /srv/linkx/current;
    index index.html;

    ssl_certificate /etc/letsencrypt/live/linkx.mushayu.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/linkx.mushayu.com/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_session_cache shared:LinkXSSL:10m;
    ssl_session_timeout 10m;

    add_header X-Content-Type-Options nosniff always;
    add_header Referrer-Policy strict-origin-when-cross-origin always;
    add_header X-Frame-Options DENY always;
    add_header Strict-Transport-Security "max-age=15552000" always;
    add_header Content-Security-Policy "default-src 'self'; style-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'" always;

    location ^~ /.well-known/acme-challenge/ {
        root /srv/linkx/acme;
        default_type text/plain;
    }
    location ^~ /api/v1/ {
        limit_req zone=linkx_api burst=30 nodelay;
        client_max_body_size 40k;
        proxy_pass http://127.0.0.1:38460;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_connect_timeout 3s;
        proxy_read_timeout 6s;
        access_log off;
    }
    location ~ /\. { deny all; }
    location / { try_files $uri $uri/ =404; }
}
NGINX_TLS
"$nginx" -t -c "$nginx_conf"
systemctl reload nginx
curl -fsS --max-time 5 http://127.0.0.1:38460/api/v1/health >/dev/null
curl --proxy '' --noproxy '*' -fsS --max-time 8 --resolve linkx.mushayu.com:443:127.0.0.1 https://linkx.mushayu.com/api/v1/health >/dev/null
curl --proxy '' --noproxy '*' -fsS --max-time 8 --resolve linkx.mushayu.com:443:127.0.0.1 https://linkx.mushayu.com/ >/dev/null
echo "LinkX site and discovery deployed at https://linkx.mushayu.com (release $release_id)"
REMOTE

echo "Deployed LinkX website and discovery API to $SERVER"
