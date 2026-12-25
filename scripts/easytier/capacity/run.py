"""Finite macOS loopback tests. Only the host process enters the resource totals."""
import argparse
import contextlib
import csv
import ctypes as C
import hashlib
import json
import os
from pathlib import Path
import secrets
import socket
import statistics
import subprocess
import time

LAB = Path(__file__).resolve().parent
ROOT = LAB.parents[2]
CLIENT = ROOT / "apps/direct"
RELEASE = ROOT / "target/032/mac/LinkX.app/Contents/Resources/libeasytier_ffi.dylib"
PROC = C.CDLL("/usr/lib/libproc.dylib", use_errno=True)
PROC.proc_pidinfo.argtypes = [C.c_int, C.c_int, C.c_uint64, C.c_void_p, C.c_int]


def snapshot(pid):
    # Darwin sys/proc_info.h: proc_taskinfo, proc_fdinfo, PROX_FDTYPE_SOCKET.
    class Task(C.Structure):
        _fields_ = [("sizes", C.c_uint64 * 6), ("stats", C.c_int32 * 12)]
    task = Task()
    fds = (C.c_uint32 * (4096 * 2))()
    sz = PROC.proc_pidinfo(pid, 4, 0, C.byref(task), C.sizeof(task))
    end = PROC.proc_pidinfo(pid, 1, 0, fds, C.sizeof(fds))
    if sz != C.sizeof(task) or not 0 < end < C.sizeof(fds) or end % 8:
        raise RuntimeError(f"process measurement failed: {sz}, {end}")
    return task.sizes[1] / 2**20, task.stats[9], end // 8, fds[1:end//4:2].count(2)


def driver_count(pid):
    # PROC_PIDLISTTHREADS, PROC_PIDTHREADINFO. Retain only the aggregate.
    ids = (C.c_uint64 * 1024)()
    size = PROC.proc_pidinfo(pid, 6, 0, ids, C.sizeof(ids))
    if not 0 < size < C.sizeof(ids):
        raise RuntimeError("cannot enumerate threads")
    count = 0
    for tid in ids[:size//8]:
        info = C.create_string_buffer(112)
        if PROC.proc_pidinfo(pid, 5, tid, info, 112) == 112:
            count += info.raw[48:].split(b"\0")[0] == b"easytier-instance"
    return count


def send(proc, data):
    proc.stdin.write(json.dumps(data) + "\n")
    proc.stdin.flush()


def read(proc, tag):
    for line in proc.stdout:
        if line.startswith("LAB " + tag + " "):
            return list(map(int, line.split()[2:]))
        if line.startswith("LAB "):
            raise RuntimeError("unexpected test phase")
        if "capacity_test.go:" in line or "panic:" in line:
            print(line.strip(), flush=True)
    raise RuntimeError(f"test terminated before {tag}")


def build(folder):
    stub = CLIENT / "internal/easytier/capacity_lab_test.go"
    if stub.exists():
        raise RuntimeError("refusing to shadow existing test")
    overlay = folder / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(stub): str(LAB / "capacity_test.go")}}))
    binary = folder / "capacity.test"
    subprocess.run(["go", "test", "-overlay", overlay, "-tags", "linkx_et_test",
                    "-c", "-o", binary, "./internal/easytier"], cwd=CLIENT, check=True)
    return binary


def launch(stack, binary, lib):
    env = dict(os.environ, LINKX_TEST_ET_LIBRARY=str(lib),
               LINKX_TEST_ET_SHA=hashlib.sha256(lib.read_bytes()).hexdigest())
    proc = stack.enter_context(subprocess.Popen(
        [binary, "-test.run=^TestCapacityLab$", "-test.timeout=75s", "-test.v"],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
        env=env, text=True))
    stack.callback(proc.stdin.close)
    return proc


def trial(stack, binary, lib, peer_lib, n, relay, seconds):
    host = launch(stack, binary, lib)
    guest = launch(stack, binary, peer_lib)
    leader, other = (guest, host) if relay else (host, guest)
    pairs = []
    with contextlib.ExitStack() as ports:
        for _ in range(n):
            s = ports.enter_context(socket.socket())
            s.bind(("127.0.0.1", 0))
            pairs.append(dict(Name=secrets.token_urlsafe(24), Key=secrets.token_urlsafe(24),
                              Port=s.getsockname()[1]))
    def configure(proc):
        send(proc, dict(Host=proc is host, Relay=relay, Pairs=pairs))
        read(proc, "base")
        before = snapshot(proc.pid)
        send(proc, "start")
        return before
    initial = configure(leader)
    if relay:
        for pair in pairs:
            pair["Port"], = read(guest, "seed")
    read(leader, "prepared")
    second = configure(other)
    base = second if relay else initial
    read(other, "prepared")
    def both(command, phase):
        for p in (host, guest):
            send(p, command)
        return read(host, phase), read(guest, phase)
    both("connect", "ready")
    time.sleep(2)
    drivers = driver_count(host.pid)
    start, peer_start = both("sample", "sample")
    begin = time.monotonic()
    samples = []
    for tick in range(seconds):
        time.sleep(max(0, begin + tick + 1 - time.monotonic()))
        samples.append(snapshot(host.pid))
    end, peer_end = both("end", "end")
    elapsed = time.monotonic() - begin
    read(host, "verified")
    read(guest, "verified")
    if sum(x[3] for x in (start, peer_start)) != n or sum(x[3] for x in (end, peer_end)) != n:
        raise RuntimeError("connection count changed")
    both("close", "closed")
    time.sleep(1)
    post = snapshot(host.pid)
    for p in (host, guest):
        send(p, "exit")
    for p in (host, guest):
        if p.wait(timeout=10):
            raise RuntimeError("worker test failed")
    rss, threads, fds, sockets = map(statistics.median_low, zip(*samples))
    return dict(mode="relay" if relay else "direct", pairs=n, seconds=round(elapsed, 3),
                cpu_pct=round((end[0]-start[0])/elapsed/1e7, 3),
                rss_mib=round(rss, 2), base_mib=round(base[0], 2),
                threads=threads, base_threads=base[1], fds=fds, sockets=sockets, base_sockets=base[3],
                idle_Bps=round((end[1]+peer_end[1]-start[1]-peer_start[1])/elapsed, 1),
                go_routines=end[2], post_mib=round(post[0], 2), post_threads=post[1],
                post_sockets=post[3], instance_drivers=drivers)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("out", type=Path)
    parser.add_argument("--release", type=Path, default=RELEASE)
    parser.add_argument("--compare", type=Path)
    parser.add_argument("--sizes", type=int, nargs="+", default=[1,5,10,30], choices=range(1,31))
    parser.add_argument("--seconds", type=int, default=12, choices=range(2,31))
    args = parser.parse_args()
    folder = args.out.resolve()
    folder.mkdir(parents=True, exist_ok=False)
    binary = build(folder)
    release = args.release.resolve(strict=True)
    libs = {"release": release} if not args.compare else {
        name:(args.compare / f"{name}.dylib").resolve(strict=True) for name in ("default","shared")}
    with (folder / "results.csv").open("x") as out:
        writer = None
        for n in args.sizes:
            for relay in (False, True):
                for variant, lib in libs.items():
                    with contextlib.ExitStack() as stack:
                        result = trial(stack, binary, lib, release, n, relay, args.seconds)
                    row = dict(variant=variant, **result)
                    if not writer:
                        writer = csv.DictWriter(out, fieldnames=list(row), lineterminator="\n")
                        writer.writeheader()
                    writer.writerow(row)
                    out.flush()
                    print(row, flush=True)


if __name__ == "__main__":
    main()
