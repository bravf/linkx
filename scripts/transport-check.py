"""Verify comparable cohorts and report regressions without hiding incomplete runs."""
import argparse
import csv
from collections import defaultdict
from pathlib import Path
from statistics import median

parser = argparse.ArgumentParser()
parser.add_argument("profile", choices=["matrix", "healthy", "long"])
parser.add_argument("csv", type=Path)
parser.add_argument("--rounds", type=int, required=True)
args = parser.parse_args()
if args.rounds < 1:
    parser.error("expected a positive number of rounds")

cases = {("udp", 0, delay) for delay in (1, 24, 50)} | {("tcp", 0, 24)}
if args.profile != "long":
    cases.add(("relay", 0, 24))
if args.profile == "matrix":
    cases.update({("udp", n, 24) for n in (10, 30, 40, 50, 100, 999)})
    cases.update({("tcp", 800, 24), ("relay", 200, 24)})
policies = "AD" if args.profile == "healthy" else "ABD"
expected = {(case, policy, 11 + 31 * i) for case in cases
            for policy in policies for i in range(args.rounds)}
series = defaultdict(list)
issues = []
with args.csv.open(newline="") as stream:
    for row in csv.DictReader(stream):
        case = row["outer"], int(row["fault"]), int(row["delay"])
        policy = row["policy"]
        key = case, policy, int(row["seed"])
        if key not in expected:
            raise SystemExit(f"unexpected or duplicate case: {key}")
        expected.remove(key)
        if row["checked"] not in ("0", "1") or int(row["fail"]) != 0:
            raise SystemExit(f"invalid fixture or missing result: {key}")
        if case[1] and not int(row["injected"]):
            raise SystemExit(f"missing fault injection: {key}")
        if row["checked"] == "1":
            size = 16 << 20 if args.profile == "long" else 1 << 20
            if int(row["bytes"]) != size or row["bulk"] != "4" or row["small"] != "12":
                raise SystemExit(f"inconsistent completion: {key}")
        elif policy == "D" or case[1] == 0:
            issues.append(f"incomplete transfer: {key}")
        series[case, policy].append(row)
if expected:
    raise SystemExit(f"missing {len(expected)} cases")

def speed(group):
    return median(float(r["mbps"]) for r in group)

print("outer fault RTT(ms) policy checked small <=500ms bulk median_Mbps worst_small_p95_ms")
for case in sorted(cases):
    outer, fault, delay = case
    for policy in policies:
        group = series[case, policy]
        counts = [sum(int(r[k]) for r in group) for k in ("checked", "small", "under500", "bulk")]
        print(outer, fault, delay * 2, policy, *counts, f"{speed(group):.3f}",
              max(int(r["p95"]) for r in group))
    baseline, candidate = series[case, "A"], series[case, "D"]
    if not fault and args.profile != "matrix":
        if speed(candidate) < 0.95 * speed(baseline):
            issues.append(f"{case}: median throughput fell by more than 5%")
    if outer == "udp" and fault == 40:
        if any(int(r["under500"]) != 12 for r in candidate):
            issues.append("4% loss: not all small requests within 500 ms")
for issue in issues:
    print("REVIEW", issue)
raise SystemExit(int(bool(issues)))
