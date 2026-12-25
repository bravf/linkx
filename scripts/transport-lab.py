"""Finite loopback A/B/D comparison. No installed credentials, TUN or discovery."""
import argparse
import csv
import hashlib
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
DEFAULT_LIB = ROOT / "target/easytier/aarch64-apple-darwin/libeasytier_ffi.dylib"
KEYS = "policy outer fault seed idle bulk bytes mbps small quick p95 injected eligible fail".split()
EXTRA = ["delay", "under500", "overlap", "prep_ms", "checked"]
GET = re.compile(r"^GET i=(\d+) start=(\d+) first=\d+ ms=(\d+) bytes=\d+ err=<nil>$", re.M)


def scenarios(args):
    # UDP loss in per mille, 999 = burst. TCP and relay stalls are in ms.
    if args.healthy or args.long_bulk:
        cases = [("udp", 0, 24), ("tcp", 0, 24), ("udp", 0, 1), ("udp", 0, 50)]
        if args.healthy:
            cases.append(("relay", 0, 24))
        return cases
    cases = [("udp", 0, 24), ("udp", 40, 24), ("tcp", 800, 24), ("relay", 0, 24)]
    if args.full:
        cases += [("udp", 0, 1), ("udp", 0, 50), ("tcp", 0, 24), ("relay", 200, 24)]
        cases += [("udp", n, 24) for n in (10, 30, 50, 100, 999)]
    return cases


def run(binary, common, policy, outer, fault, delay, seed):
    path = binary.parent / f"{outer}-{fault}-{delay}-{seed}-{policy}.log"
    env = dict(common, POLICY=policy, OUTER=outer, LOSS=str(fault), DELAY=str(delay), SEED=str(seed))
    with path.open("w") as log:
        proc = subprocess.run(
            [binary, "-test.run=^TestLocal$", "-test.timeout=45s", "-test.v"],
            env=env, stdout=log, stderr=subprocess.STDOUT,
        )
    data = path.read_text()
    result = re.search("^RESULT (.+)$", data, re.M)
    prep = re.search(r"^PREP (\d+)$", data, re.M)
    if proc.returncode or not result or not prep:
        print(path.name, data[-600:], flush=True)
        return [policy, outer, fault, seed] + [""] * 10 + [delay, 0, 0, "", "ERROR"]
    fields = dict(s.split("=") for s in result[1].split())
    gets = [tuple(map(int, m)) for m in GET.findall(data)]
    bulk_end = max((t + d for n, t, d in gets if n < 4), default=0)
    if fields["bulk"] != "4":
        bulk_end = 18000
    complete = sorted(n for n, _, _ in gets) == list(range(16)) and fields["fail"] == "0"
    row = [fields[k] for k in KEYS] + [
        delay, sum(n >= 4 and d <= 500 for n, _, d in gets),
        sum(n >= 4 and t < bulk_end for n, t, _ in gets), prep[1], int(complete),
    ]
    print(path.name, *row, flush=True)
    return row


def main():
    parser = argparse.ArgumentParser()
    profiles = parser.add_mutually_exclusive_group()
    profiles.add_argument("--full", action="store_true")
    profiles.add_argument("--healthy", action="store_true")
    profiles.add_argument("--long-bulk", action="store_true", help="16 MiB healthy transfers")
    parser.add_argument("--rounds", type=int, default=1)
    parser.add_argument("--policies", default="ABD", choices=["ABD", "AD", "D"])
    args = parser.parse_args()
    if args.rounds < 1:
        parser.error("positive --rounds required")
    lib = Path(os.environ.get("LINKX_TEST_ET_LIBRARY", DEFAULT_LIB)).resolve()
    sha = hashlib.sha256(lib.read_bytes()).hexdigest()
    out = Path(tempfile.mkdtemp(prefix="transport-", dir=ROOT / "target"))
    print(out, sha, flush=True)
    binary = out / ("compare.test.exe" if os.name == "nt" else "compare.test")
    subprocess.run(
        ["go", "test", "-tags", "linkx_et_test", "-c", "-o", binary, "./internal/transportlab"],
        cwd=ROOT / "apps/direct", check=True,
    )
    common = dict(os.environ, LONG_BULK=str(int(args.long_bulk)),
                  LINKX_TEST_ET_LIBRARY=str(lib), LINKX_TEST_ET_SHA=sha)
    bad = 0
    with (out / "results.csv").open("w", newline="") as f:
        writer = csv.writer(f, lineterminator="\n")
        writer.writerow(KEYS + EXTRA)
        for i in range(args.rounds):
            seed = 11 + i * 31
            for outer, fault, delay in scenarios(args):
                for policy in (args.policies if i % 2 == 0 else args.policies[::-1]):
                    row = run(binary, common, policy, outer, fault, delay, seed)
                    writer.writerow(row)
                    f.flush()
                    bad += row[-1] != 1
    print("Incomplete cases:", bad)
    return int(bad > 0)


if __name__ == "__main__":
    sys.exit(main())
