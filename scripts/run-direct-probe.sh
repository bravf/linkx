#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
values=()
while IFS= read -r value; do values+=("$value"); done < target/direct/current-state
[[ ${#values[@]} -eq 6 ]]
stage=${values[0]}
work=${values[1]}
ip=${values[2]}
discovery=${values[3]}
peer=${values[4]}
source_ip=${values[5]}
[[ "$stage" =~ ^/usr/local/lib/linkx-lab\.[A-Za-z0-9]{10}$ ]]
[[ "$source_ip" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]
[[ "$work" == "$PWD"/target/direct/run.* && -d "$work" ]]
ssh=(ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=10 -o ForwardAgent=no -o ClearAllForwardings=yes root@"$ip")
remote() { "${ssh[@]}" "$@"; }
lab() { "$work/lab" -dir "$work" -ip "$ip" -discovery "$discovery" -peer "$peer" "$@"; }
lab -control 127.0.0.1:38463 -mode lookup > "$work/lease.json"
echo 'PASS cloud discovery lookup and Mac write-denial check over the SSH control channel'
remote "systemctl stop linkx-$(basename "$stage")-discovery.service && ! systemctl is-active --quiet linkx-$(basename "$stage")-discovery.service && systemctl is-active --quiet linkx-$(basename "$stage")-peer.service && ! ss -H -lnt 'sport = :$discovery' | grep -q ."
echo 'PASS discovery is offline and the cloud peer remains active'
lab -mode probe < "$work/lease.json"
echo 'PASS test data travelled directly to the advertised peer endpoint'
