#!/usr/bin/env bash
# Publish one protocol generation, directory, isolated seed gateway and site together.
set -euo pipefail
cd "$(dirname "$0")/.."
server=root@8.130.37.52
opts=(-o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=12 -o ForwardAgent=no -o ClearAllForwardings=yes)
stage=$(mktemp -d "$PWD/target/fabric.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
(cd cloud && go vet ./... && go test ./... && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o "$stage/" ./cmd/linkx-discovery ./cmd/linkx-seed)
python3 scripts/prepare-desktop-site.py
version=$(python3 -c 'import json; print(json.load(open("apps/desktop/src-tauri/tauri.conf.json"))["version"])')
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
COPYFILE_DISABLE=1 tar -czf "$stage/site.tgz" -C site index.html site.css guide.html guide.css downloads/SHA256SUMS.txt downloads/README.txt downloads/LinkX-macOS-arm64.dmg downloads/LinkX-macOS-arm64.zip downloads/LinkX-Windows-x64-Setup.exe downloads/LinkX-EasyTier-source.tar.gz
(cd "$stage" && shasum -a256 linkx-discovery linkx-seed site.tgz > manifest)
tmp=$(ssh -T "${opts[@]}" "$server" 'mktemp -d /tmp/linkx-cloud.XXXXXXXX')
[[ "$tmp" =~ ^/tmp/linkx-cloud\.[a-zA-Z0-9]+$ ]]
scp -q "${opts[@]}" "$stage"/* "$server:$tmp/"
core=${LINKX_REMOTE_CORE:-/usr/local/bin/linkx-easytier-core}
[[ $core =~ ^/(tmp/linkx-[a-zA-Z0-9-]+/core-shared|usr/local/bin/linkx-easytier-core)$ ]]
ssh -T "${opts[@]}" "$server" bash -s -- "$tmp" "$core" "$version" <<'REMOTE'
set -Eeuo pipefail
upload=$1
trap 'rm -rf "$upload"' EXIT
(cd "$upload" && sha256sum -c manifest)
printf '%s  %s\n' 1341d7b307df3d27b969d685bed7622d013de56842f9d19c85c91fd5ecd5aba5 "$2" | sha256sum -c -
cfg=/usr/local/nginx/conf/vhost/linkx-mushayu.com.conf
nginx=/usr/local/nginx/sbin/nginx
base=/srv/linkx
old=$(readlink -f "$base/current")
[[ "$old" == /srv/linkx/releases/*/site ]]
grep -Fxq '# Managed by LinkX deployment script' "$cfg"
grep -q 'server_name linkx.mushayu.com;' "$cfg"
systemctl is-active --quiet linkx-discovery
test -s /var/lib/linkx-discovery/devices.json
backup=$(mktemp -d "$base/releases/fabric-$(date -u +%Y%m%d%H%M%S)-XXXXXXXX")
release=$(mktemp -d "$base/releases/$(date -u +%Y%m%d%H%M%S)-XXXXXXXX")
chmod 755 "$release"
mkdir -m755 "$release/site"
tar -xzf "$upload/site.tgz" -C "$release/site" --no-same-owner
find "$release/site" -type f -exec chmod 0644 {} +
chmod 755 "$release/site/downloads"
(cd "$release/site/downloads" && sha256sum -c SHA256SUMS.txt)
grep -Fq "LINKX · $3 测试版" "$release/site/index.html"
unit=/etc/systemd/system/linkx-seed.service
drop=/etc/systemd/system/linkx-discovery.service.d/31-fabric.conf
files=("$cfg" "$unit" "$drop" /usr/local/bin/linkx-{seed,discovery,easytier-core})
for f in "${files[@]}"; do if [[ -e $f ]]; then cp -p "$f" "$backup/$(basename "$f")"; fi; done
cp -p /var/lib/linkx-discovery/devices.json "$backup/devices.json"
printf '%s\n' "$old" >"$backup/previous-site"
echo "Rollback directory $backup"
python3 - "$cfg" "$backup/next.conf" <<'PY'
import sys,pathlib,re
s=pathlib.Path(sys.argv[1]).read_text()
loc='    location ^~ /api/v1/ {'
assert s.count(loc)==1
s=re.sub(r'(?ms)^    location = /api/v1/(?:relay|control|seed) \{.*?^    \}\n','',s)
assert '/api/v1/relay' not in s and '/api/v1/control' not in s and '/api/v1/seed' not in s
block="""    location = /api/v1/PATH {
        limit_req zone=linkx_api burst=128 nodelay;
        client_max_body_size 1k;
        proxy_pass http://127.0.0.1:PORT;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header X-Real-IP $remote_addr;
        proxy_connect_timeout 3s;
        proxy_read_timeout 90s;
        proxy_send_timeout 90s;
        proxy_buffering off;
        access_log off;
    }
"""
s=s.replace(loc, ''.join(block.replace('PATH',name).replace('PORT',str(port)) for name,port in [('control',38460),('seed',38461)])+loc)
pathlib.Path(sys.argv[2]).write_text(s)
PY
cat >"$backup/seed.unit" <<'UNIT'
[Unit]
Description=LinkX isolated EasyTier bootstrap gateway
After=network.target linkx-discovery.service
[Service]
DynamicUser=yes
ExecStart=/usr/local/bin/linkx-seed
Restart=on-failure
RestartSec=2
KillMode=control-group
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
IPAddressDeny=any
IPAddressAllow=127.0.0.0/8
MemoryMax=384M
MemorySwapMax=0
TasksMax=512
LimitNOFILE=2048
Environment=GOMEMLIMIT=64MiB
[Install]
WantedBy=multi-user.target
UNIT
printf '%s\n' '[Service]' 'MemoryMax=128M' 'TasksMax=64' 'LimitNOFILE=3072' 'Environment=GOMEMLIMIT=80MiB' > "$backup/control.drop"
rollback() {
 trap - ERR
 set +e
 systemctl stop linkx-seed
 if ! test -e "$backup/linkx-seed.service"; then systemctl disable linkx-seed; fi
 for f in "${files[@]}"; do
   src="$backup/$(basename "$f")"
   if test -e "$src"; then cp -p "$src" "$f.rollback"; mv -f "$f.rollback" "$f"; else rm -f "$f"; fi
 done
 ln -s "$old" "$release/previous"
 mv -Tf "$release/previous" "$base/current"
 systemctl daemon-reload
 systemctl restart linkx-discovery
 if test -e "$backup/linkx-seed.service"; then systemctl restart linkx-seed; fi
 "$nginx" -t && systemctl reload nginx
 echo 'Rolled back LinkX services and website' >&2
 exit 1
}
test "$(readlink -f "$base/current")" = "$old"
cmp "$backup/$(basename "$cfg")" "$cfg"
trap rollback ERR
install -m0644 "$backup/next.conf" "$cfg"
"$nginx" -t
install -m0644 "$backup/seed.unit" "$unit"
install -m0644 "$backup/control.drop" "$drop"
for bin in linkx-seed linkx-discovery linkx-easytier-core; do
 src="$upload/$bin"
 if test "$bin" = linkx-easytier-core; then src=$2; fi
 install -m0755 "$src" "/usr/local/bin/$bin.next"
 mv -f "/usr/local/bin/$bin.next" "/usr/local/bin/$bin"
done
systemctl daemon-reload
systemctl enable linkx-seed
systemctl restart linkx-discovery linkx-seed
ln -s "$release/site" "$release/next"
mv -Tf "$release/next" "$base/current"
systemctl reload nginx
probe() {
 curl -sS --noproxy '*' --connect-timeout 3 --max-time 8 --resolve linkx.mushayu.com:443:127.0.0.1 "https://linkx.mushayu.com$1" "${@:2}"
}
for i in 1 2 3 4 5; do
 if probe /api/v1/health -f | grep -q '"protocol":"device-v5"' && probe / -f | cmp -s - "$release/site/index.html"; then break; fi
 sleep 1
done
probe /api/v1/health -f | grep -F '"protocol":"device-v5"'
for name in index.html guide.html downloads/README.txt downloads/SHA256SUMS.txt; do probe "/$name" -f | cmp - "$release/site/$name"; done
test "$(probe /api/v1/devices -o /dev/null -w '%{http_code}')" = 405
test "$(probe /api/v1/relay -o /dev/null -w '%{http_code}')" = 404
test "$(probe /api/v1/pairs -o /dev/null -w '%{http_code}')" = 404
test "$(curl --noproxy '*' -sS -o /dev/null -w '%{http_code}' http://127.0.0.1:38462/verify)" = 400
python3 - <<'PY'
import base64,os,socket,ssl,json
host="linkx.mushayu.com"
for path in ("control","seed"):
 with ssl.create_default_context().wrap_socket(socket.create_connection(("127.0.0.1",443),5),server_hostname=host) as sock:
  key=base64.b64encode(os.urandom(16)).decode()
  sock.sendall(f"GET /api/v1/{path} HTTP/1.1\r\nHost: {host}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n\r\n".encode())
  fp=sock.makefile("rb")
  assert b" 101 " in fp.readline(),path
  while (line:=fp.readline())!=b"\r\n": assert line
  frame=fp.read(2)
  assert frame[0]==130 and len(json.loads(fp.read(frame[1])))==43
  print(path,"authenticated WebSocket challenge OK")
PY
test -s /var/lib/linkx-discovery/devices.json
systemctl is-active linkx-discovery linkx-seed
trap - ERR
echo "Published $release/site"
REMOTE
