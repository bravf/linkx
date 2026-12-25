#!/usr/bin/env bash
# Upgrade the existing LinkX service only. No public backend listener.
set -euo pipefail
cd "$(dirname "$0")/.."
server=root@8.130.37.52
opts=(-o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=12 -o ForwardAgent=no -o ClearAllForwardings=yes)
bin=$(mktemp "$PWD/target/discovery.XXXXXXXX")
trap 'rm "$bin"' EXIT
(cd cloud && go test ./... && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o "$bin" ./cmd/linkx-discovery)
sha=$(shasum -a 256 "$bin" | awk '{print $1}')
tmp=$(ssh -T "${opts[@]}" "$server" 'mktemp /tmp/linkx-cloud.XXXXXXXX')
[[ "$tmp" =~ ^/tmp/linkx-cloud\.[a-zA-Z0-9]+$ ]]
scp -q "${opts[@]}" "$bin" "$server:$tmp"
ssh -T "${opts[@]}" "$server" bash -s -- "$tmp" "$sha" <<'REMOTE'
set -euo pipefail
upload=$1
trap 'rm "$upload"' EXIT
printf '%s  %s\n' "$2" "$upload" | sha256sum -c -
cfg=/usr/local/nginx/conf/vhost/linkx-mushayu.com.conf
nginx=/usr/local/nginx/sbin/nginx
bin=/usr/local/bin/linkx-discovery
grep -Fxq '# Managed by LinkX deployment script' "$cfg"
grep -q 'server_name linkx.mushayu.com;' "$cfg"
systemctl is-active --quiet linkx-discovery
backup=$(mktemp -d /srv/linkx/releases/relay-$(date -u +%Y%m%d%H%M%S)-XXXXXXXX)
cp -p "$cfg" "$backup/previous.conf"
cp -p "$bin" "$backup/previous"
dropin=/etc/systemd/system/linkx-discovery.service.d/20-linkx-directory.conf
if test -e "$dropin"; then cp -p "$dropin" "$backup/previous-directory.conf"; fi
echo "LinkX rollback directory $backup"
python3 - "$cfg" "$backup/next.conf" <<'PY'
import sys,pathlib
s=pathlib.Path(sys.argv[1]).read_text()
loc='    location ^~ /api/v1/ {'
assert s.count(loc)==1
block="""    location = /api/v1/relay {
        limit_req zone=linkx_api burst=30 nodelay;
        client_max_body_size 1k;
        proxy_pass http://127.0.0.1:38460;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header X-Real-IP $remote_addr;
        proxy_connect_timeout 3s;
        proxy_read_timeout 75s;
        proxy_send_timeout 75s;
        proxy_buffering off;
        access_log off;
    }
"""
if block not in s:
 assert '/api/v1/relay' not in s
 s=s.replace(loc,block+loc)
pathlib.Path(sys.argv[2]).write_text(s)
PY
rollback() {
 trap - ERR
 set +e
 cp -p "$backup/previous.conf" "$cfg"
 if test -f "$backup/previous-directory.conf"; then
   cp -p "$backup/previous-directory.conf" "$dropin"
 else
   rm -f "$dropin"
 fi
 systemctl daemon-reload
 install -m 0755 "$backup/previous" "$bin.rollback"
 mv -f "$bin.rollback" "$bin"
 systemctl restart linkx-discovery
 "$nginx" -t && systemctl reload nginx
 echo "Rolled back LinkX service" >&2
 exit 1
}
trap rollback ERR
install -d -m 0755 "$(dirname "$dropin")"
printf '%s\n' '[Service]' 'StateDirectory=linkx-discovery' 'StateDirectoryMode=0700' > "$backup/directory.conf"
install -m 0644 "$backup/directory.conf" "$dropin"
systemctl daemon-reload
cmp "$backup/previous.conf" "$cfg"
install -m 0644 "$backup/next.conf" "$cfg"
"$nginx" -t
install -m 0755 "$upload" "$bin.next"
mv -f "$bin.next" "$bin"
systemctl restart linkx-discovery
systemctl reload nginx
probe() {
 curl -sS --noproxy '*' --connect-timeout 3 --max-time 7 --resolve linkx.mushayu.com:443:127.0.0.1 "https://linkx.mushayu.com/api/v1/$1" "${@:2}"
}
for i in 1 2 3 4 5; do
 if probe health -f | grep -q '"relay":"wss-v1"'; then break; fi
 sleep 1
done
probe health -f | grep -F '"relay":"wss-v1"'
test "$(probe devices -o /dev/null -w '%{http_code}')" = 405
test -s /var/lib/linkx-discovery/devices.json
test "$(probe relay -o /dev/null -w '%{http_code}')" = 403
systemctl is-active linkx-discovery
trap - ERR
REMOTE
