"""Run bounded, independent B0 cases. A completed isolation failure returns 2."""
import argparse
import concurrent.futures
import itertools
import pathlib
import subprocess
import sys

MODES = ("direct", "relay", "mixed", "dual")
ORDERS = ("ab", "ba", "both")


def run_case(binary, out, mode, order):
    case = f"{mode}-{order}"
    try:
        result = subprocess.run(
            [binary, mode, order], stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT, timeout=80, text=True, check=False,
        )
        log = result.stdout
        code = result.returncode
    except subprocess.TimeoutExpired:
        log, code = "process timeout\n", 1
    (out / f"{case}.log").write_text(log, encoding="utf-8")
    if code not in (0, 2) or not log.endswith(f"network_checks={str(code == 0).lower()}\n"):
        print(f"{case} INCOMPLETE (exit {code})", flush=True)
        return 1
    brief = " | ".join(line for line in log.splitlines() if line.startswith(
        ("A-B ", "B-A ", "A_host_", "old_A_", "host_stable=", "two_rooms=")
    ))
    print(f"{case} {'BLOCKED' if code else 'OK'} {brief}", flush=True)
    return code


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=pathlib.Path)
    parser.add_argument("out", type=pathlib.Path)
    parser.add_argument("--jobs", type=int, default=1, choices=range(1, 5))
    control = parser.add_mutually_exclusive_group()
    control.add_argument("--rooms", action="store_true", help="one relay, two networks")
    control.add_argument("--split", action="store_true", help="only run the two-relay control")
    args = parser.parse_args()
    # Never combine observations from different runs in one directory.
    args.out.mkdir(parents=True, exist_ok=False)
    binary = args.binary.resolve(strict=True)
    modes = ("rooms",) if args.rooms else ("split",) if args.split else MODES
    with concurrent.futures.ThreadPoolExecutor(max_workers=args.jobs) as pool:
        cases = [pool.submit(run_case, binary, args.out, mode, order)
                 for mode, order in itertools.product(modes, ORDERS)]
        codes = [case.result() for case in cases]
    print(f"complete={len(codes)-codes.count(1)}/{len(codes)} blocked={codes.count(2)}")
    return 1 if 1 in codes else max(codes)


if __name__ == "__main__":
    sys.exit(main())
