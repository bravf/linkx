#!/usr/bin/env bash
# First installation only. Does not touch nginx, existing units or firewall rules.
set -euo pipefail
cd "$(dirname "$0")/.."
server=root@8.130.37.52
opts=(-o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=12 -o ForwardAgent=no -o ClearAllForwardings=yes)
bin=$(mktemp "$PWD/target/stun.XXXXXXXX")
trap 'rm -f "$bin"' EXIT
(cd cloud && go test -race -count=1 ./cmd/linkx-stun && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o "$bin" ./cmd/linkx-stun)
sha=$(shasum -a 256 "$bin" | awk '{print $1}')
tmp=$(ssh -T "${opts[@]}" "$server" 'mktemp /tmp/linkx-stun.XXXXXXXX')
[[ "$tmp" =~ ^/tmp/linkx-stun\.[a-zA-Z0-9]+$ ]]
scp -q "${opts[@]}" "$bin" "$server:$tmp"
ssh -T "${opts[@]}" "$server" bash -s -- "$tmp" "$sha" <<'REMOTE'
set -euo pipefail
upload=$1
trap 'rm -f "$upload"' EXIT
printf '%s  %s\n' "$2" "$upload" | sha256sum -c -
unit=/etc/systemd/system/linkx-stun.service
bin=/usr/local/bin/linkx-stun
test "$(uname -m)" = x86_64
test "$(systemctl show linkx-stun -p LoadState --value)" = not-found
test ! -e "$unit" && test ! -L "$unit" || exit 1
test ! -e "$bin" && test ! -L "$bin" || exit 1
test -z "$(ss -H -lntu 'sport = :3478')"
systemctl is-active --quiet linkx-discovery
before=$(systemctl show -p InvocationID --value linkx-discovery)
rollback(){
 trap - ERR
 systemctl disable --now linkx-stun.service || true
 rm -f "$unit" "$bin"
 systemctl daemon-reload
 exit 1
}
trap rollback ERR
install -m 0755 "$upload" "$bin"
cat > "$unit" <<'UNIT'
[Unit]
Description=LinkX IPv4 STUN Binding
After=network.target

[Service]
ExecStart=/usr/local/bin/linkx-stun -listen 0.0.0.0:3478
DynamicUser=yes
NoNewPrivileges=yes
CapabilityBoundingSet=
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_UNIX
RestrictNamespaces=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
MemoryMax=64M
TasksMax=64
LimitNOFILE=256
Environment=GOMAXPROCS=2
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
UNIT
systemd-analyze verify "$unit"
systemctl daemon-reload
systemctl enable --now linkx-stun.service
sleep 1
systemctl is-active linkx-stun
python3 - <<'PY'
import os,socket,struct
for proto in (socket.SOCK_DGRAM,socket.SOCK_STREAM):
 with socket.socket(socket.AF_INET,proto) as sock:
  sock.settimeout(3)
  sock.connect(('127.0.0.1',3478))
  tid=os.urandom(12)
  cookie=0x2112a442
  sock.sendall(struct.pack('!HHI',1,0,cookie)+tid)
  data=sock.recv(32,socket.MSG_WAITALL if proto==socket.SOCK_STREAM else 0)
  assert data==struct.pack('!HHI12sHHHHI',257,12,cookie,tid,32,8,1,sock.getsockname()[1]^0x2112,0x7f000001^cookie)
  print(proto.name,'binding verified')
PY
test "$before" = "$(systemctl show -p InvocationID --value linkx-discovery)"
curl -fsS --noproxy '*' --max-time 8 --resolve linkx.mushayu.com:443:127.0.0.1 https://linkx.mushayu.com/api/v1/health | grep -F '"protocol":"device-v5"'
trap - ERR
REMOTE
(cd cloud && LINKX_PUBLIC_STUN=1 go test -count=1 -v -run '^TestPublicBinding$' ./cmd/linkx-stun)
