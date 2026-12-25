#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
state=target/direct/current-state
[[ -f "$state" ]] || exit 0
values=()
while IFS= read -r value; do values+=("$value"); done < "$state"
[[ ${#values[@]} -eq 6 ]]
stage=${values[0]}
work=${values[1]}
ip=${values[2]}
peer=${values[4]}
source_ip=${values[5]}
[[ "$stage" =~ ^/usr/local/lib/linkx-lab\.[A-Za-z0-9]{10}$ ]]
[[ "$work" == "$PWD"/target/direct/run.* && -d "$work" ]]
[[ "$source_ip" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]
ssh=(ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=10 -o ForwardAgent=no -o ClearAllForwardings=yes root@"$ip")
"${ssh[@]}" "bash -se -- $stage" <<'REMOTE'
set -euo pipefail
d=$1
for role in peer discovery; do
  unit="linkx-$(basename "$d")-$role.service"
  if systemctl is-active --quiet "$unit"; then systemctl stop "$unit"; fi
  if systemctl is-active --quiet "$unit"; then exit 1; fi
done
for file in peer.key peer.crt mac.crt discovery.key discovery.crt lab; do
  if test -f "$d/$file"; then unlink "$d/$file"; fi
done
rmdir "$d"
echo 'Cloud test services stopped and temporary keys removed'
REMOTE
remote_rule="iptables -C INPUT -p tcp -s $source_ip/32 --dport $peer -m comment --comment LinkXDirectTest -j ACCEPT"
if "${ssh[@]}" "$remote_rule" >/dev/null 2>&1; then
  "${ssh[@]}" "iptables -D INPUT -p tcp -s $source_ip/32 --dport $peer -m comment --comment LinkXDirectTest -j ACCEPT"
fi
for file in mac.key mac.crt discovery.crt peer.crt lease.json lab lab-linux; do
  if [[ -f "$work/$file" ]]; then unlink "$work/$file"; fi
done
rmdir "$work"
unlink "$state"
