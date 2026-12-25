"""Prepare a portable copy of the exact EasyTier library sources used by LinkX."""
from pathlib import Path
import os
import shutil
import sys
import subprocess
import tarfile
import tempfile

here = Path(__file__).resolve().parent
src = Path(sys.argv[1]).resolve()
out = Path(sys.argv[2]).resolve()
out.mkdir(parents=True, exist_ok=True)

def clean(info):
    info.uid = info.gid = 0
    info.uname = info.gname = ''
    return info

with tempfile.TemporaryDirectory() as work:
    base = Path(work) / 'LinkX-EasyTier'
    native = base / 'native'
    native.mkdir(parents=True)
    for name in ['Cargo.lock', 'Cargo.toml', 'README.md', 'LICENSE']:
        shutil.copy(src/name, native/name)
    for name in ['easytier', 'easytier-core', 'easytier-proto', 'easytier-contrib/easytier-ffi']:
        shutil.copytree(src/name, native/name, ignore=shutil.ignore_patterns('target', '.git', '.DS_Store'))
    deps = src.parent / 'deps'
    if str(deps) in (native/'Cargo.toml').read_text() or '../deps/' in (native/'Cargo.toml').read_text():
        shutil.copytree(deps, base/'deps', ignore=shutil.ignore_patterns('target', '.git', '.DS_Store'))
        for manifest in native.rglob('Cargo.toml'):
            manifest.write_text(manifest.read_text().replace(str(deps), os.path.relpath(base/'deps', manifest.parent)))
    elif 'easytier-gui' in (native/'Cargo.toml').read_text():
        # Use only upstream tracked files, including the patched working tree.
        tracked = subprocess.check_output(['git','-C',str(src),'ls-files','-z'])
        for item in tracked.split(b'\0'):
            if not item:
                continue
            rel = Path(os.fsdecode(item))
            target = native/rel
            if not target.exists() and (src/rel).is_file():
                target.parent.mkdir(parents=True,exist_ok=True)
                shutil.copy(src/rel,target,follow_symlinks=False)
    for name in ['NOTICE.txt','GPL-3.0.txt','configure.py','build.sh','diagnostics.patch','events.patch','source.py']:
        shutil.copy(here/name, base/name)
    shutil.copy(src/"LICENSE", base/"EasyTier-LICENSE.txt")
    (base/'BUILD.txt').write_text("""EasyTier v2.7.2 for LinkX
The LinkX modifications are already applied under native/. Git dependencies
are pinned by Cargo.lock or supplied as source snapshots in deps/.
Install Rust, the platform C toolchain and protoc. In native/ run
CARGO_PROFILE_RELEASE_PANIC=abort CARGO_PROFILE_RELEASE_LTO=off CARGO_PROFILE_RELEASE_STRIP=symbols CARGO_PROFILE_RELEASE_CODEGEN_UNITS=12 cargo build --release --locked -p easytier-ffi
Use the target platform's dynamic library. On macOS set the install name to
@rpath/libeasytier_ffi.dylib and sign before embedding the file digest.
""")
    with tarfile.open(out/'LinkX-EasyTier-source.tar.gz','w:gz') as archive:
        archive.add(base,arcname=base.name,filter=clean)
