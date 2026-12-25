#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
ip=${1:?Usage: scripts/prepare-direct-test.sh ECS_IPv4}
discovery=38461
peer=38462
[[ "$ip" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]
[[ ! -e target/direct/current-state ]]
umask 077
ssh=(ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=10 -o ForwardAgent=no -o ClearAllForwardings=yes -o ServerAliveInterval=10 -o ServerAliveCountMax=2 root@"$ip")
remote() { "${ssh[@]}" "$@"; }
mkdir -p target/direct
work=$(mktemp -d "$PWD/target/direct/run.XXXXXXXX")
stage=
keep=0
cleanup() {
  if [[ "$keep" = 1 ]]; then return; fi
  if [[ "$stage" =~ ^/usr/local/lib/linkx-lab\.[A-Za-z0-9]{10}$ ]]; then
    remote "bash -se -- $stage" <<'REMOTE' || :
d=$1
for role in peer discovery; do
  unit="linkx-$(basename "$d")-$role.service"
  if systemctl is-active --quiet "$unit"; then systemctl stop "$unit"; fi
done
for file in peer.key peer.crt mac.crt discovery.key discovery.crt lab; do
  if test -f "$d/$file"; then unlink "$d/$file"; fi
done
rmdir "$d"
REMOTE
  fi
  if [[ -d "$work" ]]; then
    for file in mac.key mac.crt discovery.crt peer.crt lease.json lab lab-linux; do
      if [[ -f "$work/$file" ]]; then unlink "$work/$file"; fi
    done
    rmdir "$work"
  fi
}
trap cleanup EXIT
(
  cd cloud
  go build -trimpath -o "$work/lab" ./cmd/linkx-lab
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o "$work/lab-linux" ./cmd/linkx-lab
)
lab() { "$work/lab" -dir "$work" -ip "$ip" -discovery "$discovery" -peer "$peer" "$@"; }
lab -mode keygen -role mac
stage=$(remote 'set -eu; test "$(uname -m)" = x86_64; mktemp -d /usr/local/lib/linkx-lab.XXXXXXXXXX')
[[ "$stage" =~ ^/usr/local/lib/linkx-lab\.[A-Za-z0-9]{10}$ ]]
source_ip=$(remote 'printf "%s\\n" "${SSH_CONNECTION%% *}"')
[[ "$source_ip" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]
echo "Starting isolated test nodes in $stage"
remote "umask 077; cat > '$stage/lab'" < "$work/lab-linux"
digest=$(shasum -a 256 "$work/lab-linux" | awk '{print $1}')
remote "cd '$stage' && echo '$digest  lab' | sha256sum -c - && chmod 755 lab && cat > mac.crt" < "$work/mac.crt"
remote "bash -se -- $stage $ip $discovery $peer $source_ip" <<'REMOTE'
set -euo pipefail
d=$1
ip=$2
discovery=$3
peer=$4
source_ip=$5
cd "$d"
for role in discovery peer; do ./lab -dir "$d" -mode keygen -role "$role"; done
chmod 644 ./*.crt
chmod 711 "$d"
for role in discovery peer; do
  unit="linkx-$(basename "$d")-$role.service"
  port=$discovery
  if [[ "$role" = peer ]]; then port=$peer; fi
  network=()
  if [[ "$role" = discovery ]]; then
    network+=( -p IPAddressDeny=any -p 'IPAddressAllow=127.0.0.0/8 ::1/128' )
  fi
  stop_cleanup=()
  if [[ "$role" = peer ]]; then
    stop_cleanup+=( -p "ExecStopPost=-/usr/sbin/iptables -D INPUT -p tcp -s $source_ip/32 --dport $peer -m comment --comment LinkXDirectTest -j ACCEPT" )
  fi
  systemd-run --quiet --collect --unit="$unit" -p DynamicUser=yes -p RuntimeMaxSec=180 \
    -p "LoadCredential=$role.key:$d/$role.key" -p ProtectSystem=strict -p ProtectHome=yes \
    -p NoNewPrivileges=yes -p PrivateDevices=yes -p CapabilityBoundingSet= \
    -p MemoryMax=96M -p TasksMax=32 -p LimitNOFILE=128 "${network[@]}" \
    -p 'RestrictAddressFamilies=AF_INET AF_UNIX' -p Environment=GOMAXPROCS=2 "${stop_cleanup[@]}" \
    "$d/lab" -mode "$role" -dir "$d" -ip "$ip" -discovery "$discovery" -peer "$peer" \
    -control "127.0.0.1:$discovery"
  for attempt in {1..30}; do
    if ! systemctl is-active --quiet "$unit"; then journalctl -q -u "$unit" -n 5 --no-pager; exit 1; fi
    pid=$(systemctl show -p MainPID --value "$unit")
    if ss -H -ltnp "sport = :$port" | grep -Fq "pid=$pid,"; then break; fi
    sleep 0.1
  done
  ss -H -ltnp "sport = :$port" | grep -Fq "pid=$pid," || exit 1
  echo "Ready $role PID $pid TCP $port"
done
REMOTE
remote "iptables -I INPUT 1 -p tcp -s $source_ip/32 --dport $peer -m comment --comment LinkXDirectTest -j ACCEPT && iptables -C INPUT -p tcp -s $source_ip/32 --dport $peer -m comment --comment LinkXDirectTest -j ACCEPT"
echo "PASS temporary TCP/$peer firewall access restricted to the Mac SSH source address"
for role in discovery peer; do remote "cat '$stage/$role.crt'" > "$work/$role.crt"; done
printf '%s\n%s\n%s\n%s\n%s\n%s\n' "$stage" "$work" "$ip" "$discovery" "$peer" "$source_ip" > target/direct/current-state
chmod 600 target/direct/current-state
keep=1
echo 'Local Mac private key created; only public test certificates were copied from the cloud.'
echo 'Cloud nodes expire automatically after 180 seconds.'
