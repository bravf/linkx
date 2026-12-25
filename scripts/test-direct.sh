#!/usr/bin/env bash
# Two-host smoke test. Only the public certificates are exchanged over SSH.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
ip=${1:?Usage: scripts/test-direct.sh ECS_IPv4 [discovery_port] [peer_port]}
discovery=${2:-38461}
peer=${3:-38462}
[[ "$ip" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || exit 2
for port in "$discovery" "$peer"; do
  [[ $port =~ ^[1-9][0-9]{3,4}$ ]] && ((port>=1024 && port<=65535)) || exit 2
done
[[ "$discovery" != "$peer" ]] || exit 2
client=(ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=10
    -o ForwardAgent=no -o ClearAllForwardings=yes -o ServerAliveInterval=10 -o ServerAliveCountMax=2 "root@$ip")
remote() { "${client[@]}" "$@"; }
mkdir -p target/direct
work=$(mktemp -d "$PWD/target/direct/run.XXXXXXXX")
stage=
cleanup() {
  rc=$?
  if [[ $rc -ne 0 && "$stage" =~ ^/usr/local/lib/linkx-lab\.[A-Za-z0-9]{10}$ ]]; then
    remote "for role in discovery peer; do systemctl status --no-pager linkx-\${stage##*.}-\\$role.service 2>&1 | tail -n 12; done; journalctl -q -n 20 --no-pager _COMM=lab | tail -n 14; ss -H -ltnp '( sport = :38461 or sport = :38462 )'" || :
  fi
  if [[ "$stage" =~ ^/usr/local/lib/linkx-lab\.[A-Za-z0-9]{10}$ ]]; then
    remote "bash -se -- $stage" <<'CLEAN'
d=$1
for role in peer discovery; do
  unit="linkx-${d##*.}-$role.service"
  if systemctl is-active --quiet "$unit"; then systemctl stop "$unit"; fi
  if systemctl is-active --quiet "$unit"; then exit 1; fi
done
for file in peer.key peer.crt mac.crt discovery.key discovery.crt lab; do
  if test -f "$d/$file"; then unlink "$d/$file"; fi
done
rmdir "$d"
echo "Cloud lab stopped and removed"
CLEAN
  fi
  for file in mac.key mac.crt discovery.crt peer.crt lease.json lab lab-linux; do
    if [[ -f "$work/$file" ]]; then unlink "$work/$file"; fi
  done
  rmdir "$work"
}
trap cleanup EXIT
(
  cd cloud
  go build -trimpath -o "$work/lab" ./cmd/linkx-lab
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o "$work/lab-linux" ./cmd/linkx-lab
)
local_lab() { "$work/lab" -dir "$work" -ip "$ip" -discovery "$discovery" -peer "$peer" "$@"; }
local_lab -mode keygen -role mac
stage=$(remote 'set -e; test "$(uname -m)" = x86_64; mktemp -d /usr/local/lib/linkx-lab.XXXXXXXXXX')
[[ "$stage" =~ ^/usr/local/lib/linkx-lab\.[A-Za-z0-9]{10}$ ]] || exit 1
echo "Staging isolated test processes in $stage"
remote "umask 077; cat > '$stage/lab'" < "$work/lab-linux"
digest=$(shasum -a 256 "$work/lab-linux" | awk '{print $1}')
remote "cd '$stage' && echo '$digest  lab' | sha256sum -c - && chmod 755 lab && cat > mac.crt" < "$work/mac.crt"
remote "bash -se -- $stage $ip $discovery $peer" <<'START'
d=$1
ip=$2
discovery=$3
peer=$4
source_ip=${SSH_CONNECTION%% *}
[[ "$source_ip" =~ ^[0-9.]+$ ]]
cd "$d"
for role in discovery peer; do
  ./lab -dir "$d" -mode keygen -role "$role"
done
chmod 644 ./*.crt
chmod 711 "$d"
for role in discovery peer; do
  unit="linkx-${d##*.}-$role.service"
  port=$discovery
  if [[ $role == peer ]]; then port=$peer; fi
  systemd-run --quiet --collect --unit="$unit" -p DynamicUser=yes -p RuntimeMaxSec=180 \
    -p "LoadCredential=$role.key:$d/$role.key" -p ProtectSystem=strict -p ProtectHome=yes \
    -p NoNewPrivileges=yes -p PrivateDevices=yes -p CapabilityBoundingSet= \
    -p MemoryMax=96M -p TasksMax=32 -p LimitNOFILE=128 -p IPAddressDeny=any \
    -p "IPAddressAllow=127.0.0.0/8 ::1/128 $source_ip" -p "RestrictAddressFamilies=AF_INET AF_UNIX" \
    -p Environment=GOMAXPROCS=2 "$d/lab" -mode "$role" -dir "$d" -ip "$ip" -discovery "$discovery" -peer "$peer"
  for attempt in {1..30}; do
    if ! systemctl is-active --quiet "$unit"; then
      journalctl -q -u "$unit" -n 5 --no-pager; exit 1
    fi
    pid=$(systemctl show -p MainPID --value "$unit")
    if ss -H -ltnp "sport = :$port" | grep -Fq "pid=$pid,"; then break; fi
    sleep 0.1
  done
  ss -H -ltnp "sport = :$port" | grep -Fq "pid=$pid," || exit 1
  echo "Ready: $role PID $pid TCP $port"
done
START
for role in discovery peer; do remote "cat '$stage/$role.crt'" > "$work/$role.crt"; done
local_lab -mode lookup > "$work/lease.json"
echo 'PASS peer registration, Mac write denial and authenticated lookup'
remote "systemctl stop linkx-${stage##*.}-discovery.service && ! systemctl is-active --quiet linkx-${stage##*.}-discovery.service && systemctl is-active --quiet linkx-${stage##*.}-peer.service && ! ss -H -lnt 'sport = :$discovery' | grep -q ."
echo 'PASS discovery stopped, peer still running'
local_lab -mode probe < "$work/lease.json"
