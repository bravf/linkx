"""Repeat the existing local fan-in test, timing first data as well as batch completion."""
import csv
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

root = Path(__file__).resolve().parents[3]
client = root / "apps/direct"
source = client / "capacity_test.go"
libs, dest = (Path(p).resolve() for p in sys.argv[1:])
text = source.read_text()
# Only instrument the test fixture. Keep all its completion and identity checks.
changes = [
    ('"io"', '"io"\n\t"slices"'),
    ('var completed atomic.Int32', '''var completed atomic.Int32
    first := make(chan int64, active*streams)'''),
    ('go l.dial(ctx, s, netip.AddrPort{}, proxy)', '''began := time.Now()
                go l.dial(ctx, s, netip.AddrPort{}, proxy)'''),
    ('data, e := io.ReadAll(client)', '''var head [1]byte
                if _, err := io.ReadFull(client,head[:]); err != nil {return}
                first <- time.Since(began).Microseconds()
                rest, e := io.ReadAll(client)
                data := append(head[:], rest...)'''),
    ('wg.Wait()\n\thost.mu.Lock()', '''wg.Wait()
    batch := time.Since(start).Microseconds()
    close(first)
    var timings []int64
    for v := range first {timings = append(timings,v)}
    if len(timings) != active*streams {t.Fatal("incomplete first bytes")}
    slices.Sort(timings)
    t.Logf("LAB_US %d %d %d %d",batch,timings[(len(timings)-1)/2],timings[(len(timings)*95+99)/100-1],timings[len(timings)-1])
    host.mu.Lock()''')]
for old, new in changes:
    if text.count(old) != 1:
        raise SystemExit("unexpected fixture layout")
    text = text.replace(old, new)

env = dict(os.environ, LINKX_CAPACITY="1", LINKX_TEST_CORE=os.getenv(
    "LINKX_TEST_CORE", str(root / "target/031/core-macos")))
for k in ("LINKX_PRESSURE","LINKX_LOAD","LINKX_SEED_CHILD","LINKX_FAULTS"):
    env.pop(k,None)
with tempfile.TemporaryDirectory() as folder:
    d = Path(folder)
    patched = d / "timed_test.go"
    patched.write_text(text)
    overlay = d / "overlay.json"
    overlay.write_text(json.dumps({"Replace":{str(source): str(patched)}}))
    binary = d / "timed.test"
    subprocess.run(["go","test","-overlay",overlay,"-tags","linkx_et_test","-c","-o",binary,"."],
                   cwd=client, check=True)
    with dest.open("x") as out:
        w = csv.writer(out,lineterminator="\n")
        w.writerow(["order","variant","batch_us","first_p50_us","first_p95_us","first_max_us"])
        for order, name in enumerate(("shared","default","default","shared"),1):
            lib = libs / f"{name}.dylib"
            env.update(LINKX_TEST_ET_LIBRARY=str(lib),
                       LINKX_TEST_ET_SHA=hashlib.sha256(lib.read_bytes()).hexdigest())
            r = subprocess.run([binary,"-test.run=^TestColdFanIn$","-test.v","-test.timeout=100s"],
                               cwd=client, env=env, capture_output=True, text=True)
            data = re.search(r"LAB_US (\d+) (\d+) (\d+) (\d+)",r.stdout)
            if r.returncode or not data or "180/180 complete responses, 100 still online" not in r.stdout:
                raise RuntimeError("incomplete trial: "+name)
            w.writerow([order,name,*data.groups()])
            out.flush()
            print(order,name,data.groups(),flush=True)
