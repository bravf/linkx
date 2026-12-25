#!/usr/bin/env bash
# Compare only the startup scheduler. No STUN, LAN or live client traffic.
set -eu
cd "$(dirname "$0")/../../.."
for release in 0.21.0 0.24.1; do
  echo "Scheduler sample $release"
  python3 scripts/easytier/research/run.py "releases/linkx-v$release/LinkX-EasyTier-source.tar.gz"
done
python3 scripts/easytier/research/recheck.py releases/linkx-v0.24.1/LinkX-EasyTier-source.tar.gz
